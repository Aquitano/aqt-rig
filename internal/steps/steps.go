// Package steps runs steps: a typed check, and a command that runs only when the check fails.
package steps

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"syscall"
	"time"

	"github.com/Aquitano/aqt-rig/internal/command"
	"github.com/Aquitano/aqt-rig/internal/config"
	"github.com/Aquitano/aqt-rig/internal/links"
)

// Outcome is what happened to one step.
type Outcome int

const (
	// Present means the check passed, so the step did not run.
	Present Outcome = iota
	Installed
	Failed
	// WouldRun is a dry run's answer for a step whose check fails.
	WouldRun
	// Unchecked is a step whose check would start a program in a repo the user did not choose.
	Unchecked
	// WaitsForTerminal is an interactive step whose check fails in a run without a terminal, so
	// its command did not start.
	WaitsForTerminal
)

// Step is a step of the plan with every value of the machine filled in.
type Step struct {
	Name  string
	Check Action
	Run   Action
	// Unchanged is the hash an unchanged() check compares with: the one saved when the step last
	// succeeded, or empty.
	Unchanged string
	// Interactive is a step whose command needs a person at the terminal.
	Interactive bool
}

// Action is a check or a command. Arg is the path, command name or URL, or the text of a shell
// or pwsh command. Env is what the step's env names, which a command gets in its environment.
type Action struct {
	Kind config.ActionKind
	Arg  string
	File *config.DownloadSpec
	Env  map[string]string
}

type Result struct {
	Step    Step
	Outcome Outcome
	Err     error
	// Why says in words why the check failed, so the step runs.
	Why string
	// Hash is what an unchanged() check found, which apply saves once the step succeeded.
	Hash string
	// Started says the step's command started, which a failed step's Err does not tell: an
	// interrupt during the check fails the step before its command starts.
	Started bool
	// Took is how long the step's command ran.
	Took time.Duration
}

// Runner runs steps with sh, the extended tool path and DOTFILES set to the repo.
type Runner struct {
	Home   string
	Repo   string
	Getenv func(string) string
	// Environ is the environment the steps start from, usually os.Environ().
	Environ []string
	Stdout  io.Writer
	Stderr  io.Writer
	Limits  Limits
	// Download fetches an installer; nil downloads it over HTTPS.
	Download func(ctx context.Context, url string) ([]byte, error)
	HTTP     *http.Client
	// NotChosen is set for a repo the user did not choose, whose steps run no command.
	NotChosen bool
	// Terminal is the standard input of a run at a terminal, which an interactive step's command
	// reads; nil when there is none, and such a step waits.
	Terminal io.Reader
	// attached is Terminal while an interactive step's command runs.
	attached io.Reader
}

// Limits are how long a check and a step may run; zero is no limit.
type Limits struct {
	Check time.Duration
	Step  time.Duration
}

// interactiveGrace is how long an interactive command has to clean up once the run is stopped.
const interactiveGrace = 5 * time.Second

// Unattended are the limits of a run nobody watches, who could stop a step that hangs.
var Unattended = Limits{Check: 2 * time.Minute, Step: 30 * time.Minute}

// Run runs the step when its check fails.
func (r Runner) Run(ctx context.Context, step Step, dryRun bool) Result {
	if r.NotChosen && startsCommand(step.Check.Kind) {
		return Result{Step: step, Outcome: Unchecked}
	}
	passed, why, hash, err := r.check(ctx, step)
	switch {
	case err != nil:
		return Result{Step: step, Outcome: Failed, Err: fmt.Errorf("check: %w", err)}
	case passed:
		return Result{Step: step, Outcome: Present}
	case dryRun:
		return Result{Step: step, Outcome: WouldRun, Why: why, Hash: hash}
	case step.Interactive && r.Terminal == nil:
		return Result{Step: step, Outcome: WaitsForTerminal, Why: why}
	}
	start := time.Now()
	run, limit := r, r.Limits.Step
	if step.Interactive {
		run.attached, limit = r.Terminal, 0
	}
	started, err := run.command(ctx, limit, step.Run, r.Stdout, r.Stderr)
	if err != nil {
		return Result{Step: step, Outcome: Failed, Why: why, Err: err, Started: started, Took: time.Since(start)}
	}
	return Result{Step: step, Outcome: Installed, Why: why, Hash: hash, Started: true, Took: time.Since(start)}
}

// startsCommand says whether a check of kind runs a command the repo wrote. An on-path check
// asks the shell for a name and runs nothing of the repo.
func startsCommand(kind config.ActionKind) bool {
	switch kind {
	case config.Shell, config.Pwsh, config.Script, config.Installer:
		return true
	case config.IsLink, config.Exists, config.OnPath, config.Unchanged, config.Download:
	}
	return false
}

// Undo runs the undo of a step, and says whether it started and how long it ran.
func (r Runner) Undo(ctx context.Context, undo Action) (started bool, took time.Duration, err error) {
	start := time.Now()
	started, err = r.command(ctx, r.Limits.Step, undo, r.Stdout, r.Stderr)
	return started, time.Since(start), err
}

// Check says whether a check passes. It says no only when the check ran to its end and said
// no: a path that does not exist, or a command that exited with a code. A command that could not
// start or was stopped, a path it may not read, and an unchanged() or script() check, which read
// the repo, are errors.
func (r Runner) Check(ctx context.Context, check Action) (bool, error) {
	switch check.Kind {
	case config.IsLink, config.Exists:
		info, err := os.Lstat(config.ExpandHome(check.Arg, r.Home))
		switch {
		case errors.Is(err, fs.ErrNotExist):
			return false, nil
		case err != nil:
			return false, err
		}
		return check.Kind == config.Exists || links.IsLink(info), nil
	case config.OnPath:
		check = Action{Kind: config.Shell, Arg: "command -v " + quote(check.Arg)}
	case config.Shell, config.Pwsh:
	case config.Unchanged, config.Script, config.Installer, config.Download:
		return false, fmt.Errorf("a %s check cannot tell whether what a step installed is gone", check.Kind)
	}
	started, err := r.command(ctx, r.Limits.Check, check, io.Discard, io.Discard)
	var exit *exec.ExitError
	switch {
	case err == nil:
		return true, nil
	case started && errors.As(err, &exit) && exit.ExitCode() > 0 && ctx.Err() == nil:
		return false, nil
	}
	return false, fmt.Errorf("the check did not run to its end: %w", err)
}

// check says whether the step's check passes, and in words why not. An error is a check that
// could not run to its end, such as one stopped at its limit.
func (r Runner) check(ctx context.Context, step Step) (passed bool, why, hash string, err error) {
	c := step.Check
	switch c.Kind {
	case config.IsLink:
		info, err := os.Lstat(config.ExpandHome(c.Arg, r.Home))
		return err == nil && links.IsLink(info), c.Arg + " is not a link", "", nil
	case config.Exists:
		_, err := os.Lstat(config.ExpandHome(c.Arg, r.Home))
		return err == nil, c.Arg + " does not exist", "", nil
	case config.OnPath:
		_, err := r.command(ctx, r.Limits.Check, Action{Kind: config.Shell, Arg: "command -v " + quote(c.Arg)}, io.Discard, io.Discard)
		if errors.Is(err, context.DeadlineExceeded) {
			return false, "", "", err
		}
		return err == nil, c.Arg + " is not on the tool path", "", nil
	case config.Unchanged:
		hash, err := Hash(filepath.Join(r.Repo, filepath.FromSlash(c.Arg)))
		if err != nil {
			return false, "", "", err
		}
		why := c.Arg + " changed since the step last succeeded"
		if step.Unchanged == "" {
			why = "the step has not succeeded here yet"
		}
		return hash == step.Unchanged, why, hash, nil
	case config.Download:
		ok, err := r.matches(c.File)
		return ok, c.File.Target + " is missing", "", err
	case config.Shell, config.Pwsh, config.Script, config.Installer:
	}
	_, err = r.command(ctx, r.Limits.Check, c, io.Discard, io.Discard)
	var exit *exec.ExitError
	switch {
	case err == nil:
		return true, "", "", nil
	case errors.As(err, &exit):
		return false, fmt.Sprintf("the check exited %d", exit.ExitCode()), "", nil
	case errors.Is(err, context.DeadlineExceeded):
		return false, "", "", err
	}
	return false, "the check failed: " + err.Error(), "", nil
}

// command runs a command, in the repo's root folder.
func (r Runner) command(ctx context.Context, limit time.Duration, a Action, stdout, stderr io.Writer) (started bool, err error) {
	switch a.Kind {
	case config.Shell:
		return r.shell(ctx, limit, a.Env, stdout, stderr, "-c", a.Arg)
	case config.Script:
		return r.shell(ctx, limit, a.Env, stdout, stderr, filepath.Join(r.Repo, filepath.FromSlash(a.Arg)))
	case config.Download:
		return true, r.download(ctx, a.File)
	case config.Installer:
		file, err := r.fetch(ctx, a.Arg)
		if err != nil {
			return false, err
		}
		defer func() { _ = os.Remove(file) }()
		return r.shell(ctx, limit, a.Env, stdout, stderr, file)
	case config.Pwsh:
		path := command.ToolPath(r.Home, r.Getenv)
		shell, found := command.Find("pwsh", path, r.Getenv)
		if !found {
			shell, found = command.Find("powershell", path, r.Getenv)
		}
		if !found {
			return false, errors.New("PowerShell is required to run pwsh commands")
		}
		args := []string{"-NoProfile", "-NonInteractive", "-Command", a.Arg}
		if r.attached != nil {
			args = []string{"-NoProfile", "-Command", a.Arg}
		}
		return r.start(ctx, limit, a.Env, stdout, stderr, shell, args...)
	case config.IsLink, config.Exists, config.OnPath, config.Unchanged:
	}
	return false, fmt.Errorf("%s is a check, not a command", a.Kind)
}

// fetch downloads an installer into a temporary file.
func (r Runner) fetch(ctx context.Context, url string) (string, error) {
	download := r.Download
	if download == nil {
		download = httpsGet
	}
	data, err := download(ctx, url)
	if err != nil {
		return "", fmt.Errorf("download %s: %w", url, err)
	}
	file, err := os.CreateTemp("", "aqt-rig-installer-*.sh")
	if err != nil {
		return "", err
	}
	_, err = file.Write(data)
	if err = errors.Join(err, file.Close()); err != nil {
		return "", errors.Join(err, os.Remove(file.Name()))
	}
	return file.Name(), nil
}

func httpsGet(ctx context.Context, url string) ([]byte, error) {
	if !strings.HasPrefix(url, "https://") {
		return nil, errors.New("an installer comes over https")
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	client := http.Client{CheckRedirect: func(req *http.Request, _ []*http.Request) error {
		if req.URL.Scheme != "https" {
			return errors.New("a redirect away from https")
		}
		return nil
	}}
	response, err := client.Do(request)
	if err != nil {
		return nil, err
	}
	defer func() { _ = response.Body.Close() }()
	if response.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("the server answered %s", response.Status)
	}
	return io.ReadAll(response.Body)
}

// Hash is the content of a file or folder: each path below it with its content, or the target of
// a link, so any change to it changes the hash.
func Hash(path string) (string, error) {
	sum := sha256.New()
	err := filepath.WalkDir(path, func(file string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(path, file)
		if err != nil {
			return err
		}
		fmt.Fprintf(sum, "%s\x00%s\x00", filepath.ToSlash(rel), d.Type())
		switch {
		case d.Type()&fs.ModeSymlink != 0:
			target, err := os.Readlink(file)
			if err != nil {
				return err
			}
			sum.Write([]byte(target))
		case d.Type().IsRegular():
			data, err := os.ReadFile(file) //nolint:gosec // WalkDir follows no link, and the path is a file of the repo that the step names.
			if err != nil {
				return err
			}
			sum.Write(bytes.ReplaceAll(data, []byte("\r\n"), []byte("\n")))
		}
		sum.Write([]byte{0})
		return nil
	})
	if err != nil {
		return "", err
	}
	return hex.EncodeToString(sum.Sum(nil)), nil
}

var errNoBash = errors.New("bash is required to run install steps")

func (r Runner) shell(ctx context.Context, limit time.Duration, env map[string]string, stdout, stderr io.Writer, args ...string) (started bool, err error) {
	bash, err := Bash()
	if err != nil {
		return false, errNoBash
	}
	return r.start(ctx, limit, env, stdout, stderr, bash, args...)
}

func (r Runner) start(ctx context.Context, limit time.Duration, env map[string]string, stdout, stderr io.Writer, program string, args ...string) (started bool, err error) {
	if limit > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, limit)
		defer cancel()
	}
	cmd := exec.CommandContext(ctx, program, args...)
	cmd.Dir = r.Repo
	cmd.Stdout, cmd.Stderr = stdout, stderr
	vars := maps.Clone(env)
	if vars == nil {
		vars = map[string]string{}
	}
	maps.Copy(vars, map[string]string{"PATH": command.ToolPath(r.Home, r.Getenv), "DOTFILES": r.Repo, "HOME": r.Home})
	cmd.Env = command.WithEnv(r.Environ, vars)
	if r.attached != nil {
		// In a process group of its own, as Exec may start it, a command that reads the terminal
		// is stopped by SIGTTIN.
		cmd.Stdin = r.attached
		// Ctrl-C reaches the whole group, so the shell gets time to run its EXIT trap.
		cmd.Cancel = func() error { _ = cmd.Process.Signal(syscall.SIGTERM); return nil }
		cmd.WaitDelay = interactiveGrace
		err = cmd.Run()
	} else {
		err = command.Exec(ctx, cmd)
	}
	started = cmd.Process != nil
	if err != nil && limit > 0 && errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return started, fmt.Errorf("stopped after %s: %w", limit, ctx.Err())
	}
	return started, err
}

// Bash finds the shell steps run in. On Windows it is Git for Windows' bash beside git, because
// outside Git Bash the first bash on PATH is usually the WSL launcher in System32.
func Bash() (string, error) {
	if runtime.GOOS == "windows" {
		if git, err := exec.LookPath("git"); err == nil {
			// git.exe sits in Git\cmd, Git\bin or Git\mingw64\bin.
			for i, dir := 0, filepath.Dir(git); i < 3; i, dir = i+1, filepath.Dir(dir) {
				candidate := filepath.Join(dir, "bin", "bash.exe")
				if info, err := os.Stat(candidate); err == nil && info.Mode().IsRegular() {
					return candidate, nil
				}
			}
		}
	}
	return exec.LookPath("bash")
}

var safe = regexp.MustCompile(`^[\w@%+=:,./-]+$`)

// quote quotes a word for the shell as Python's shlex.quote does.
func quote(word string) string {
	if word == "" {
		return "''"
	}
	if safe.MatchString(word) {
		return word
	}
	return "'" + strings.ReplaceAll(word, "'", `'"'"'`) + "'"
}
