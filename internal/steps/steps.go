// Package steps runs install steps: a check, and a command that runs only when the check fails.
package steps

import (
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"

	"github.com/Aquitano/aqt-rig/internal/config"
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
)

type Result struct {
	Step    config.Step
	Outcome Outcome
	Err     error
}

// Runner runs steps with bash, the extended tool path and DOTFILES set to the repo.
type Runner struct {
	Home   string
	Repo   string
	Getenv func(string) string
	// Environ is the environment the steps start from, usually os.Environ().
	Environ []string
	Stdout  io.Writer
	Stderr  io.Writer
}

// Run runs each step whose check fails. A failed step does not stop the ones after it.
func (r Runner) Run(ctx context.Context, steps []config.Step, dryRun bool) []Result {
	results := make([]Result, 0, len(steps))
	for _, step := range steps {
		results = append(results, r.run(ctx, step, dryRun))
	}
	return results
}

func (r Runner) run(ctx context.Context, step config.Step, dryRun bool) Result {
	check := step.Check
	if check == "" {
		check = "command -v " + quote(step.Name)
	}
	if err := r.shell(ctx, check, step.Dir, io.Discard, io.Discard); err == nil {
		return Result{Step: step, Outcome: Present}
	}
	if dryRun {
		return Result{Step: step, Outcome: WouldRun}
	}
	if err := r.shell(ctx, step.Run, step.Dir, r.Stdout, r.Stderr); err != nil {
		return Result{Step: step, Outcome: Failed, Err: err}
	}
	return Result{Step: step, Outcome: Installed}
}

var errNoBash = errors.New("bash is required to run install steps")

func (r Runner) shell(ctx context.Context, command, dir string, stdout, stderr io.Writer) error {
	bash, err := Bash()
	if err != nil {
		return errNoBash
	}
	cmd := exec.CommandContext(ctx, bash, "-c", command)
	cmd.Dir = dir
	cmd.Stdout, cmd.Stderr = stdout, stderr
	cmd.Env = WithEnv(r.Environ, map[string]string{
		"PATH":     ToolPath(r.Home, r.Getenv),
		"DOTFILES": r.Repo,
		"HOME":     r.Home,
	})
	return cmd.Run()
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

// ToolPath is PATH with the bin folders installers add to shell profiles in front, so a tool
// installed by an earlier step is found the same way from a terminal and from a timer.
func ToolPath(home string, getenv func(string) string) string {
	local := getenv("LOCALAPPDATA")
	if local == "" {
		local = home
	}
	candidates := []string{
		"/opt/homebrew/bin",
		filepath.Join(home, ".local", "bin"),
		filepath.Join(home, ".local", "share", "mise", "shims"),
		filepath.Join(local, "mise", "shims"),
		filepath.Join(local, "Microsoft", "WinGet", "Links"),
		"C:/Program Files/PowerShell/7",
		"/usr/local/bin",
		"/home/linuxbrew/.linuxbrew/bin",
	}
	var found []string
	for _, dir := range candidates {
		if info, err := os.Stat(dir); err == nil && info.IsDir() {
			found = append(found, filepath.FromSlash(dir))
		}
	}
	return strings.Join(append(found, getenv("PATH")), string(os.PathListSeparator))
}

// LookPath finds a command on a PATH-style list, honouring PATHEXT on Windows.
func LookPath(command, path string, getenv func(string) string) bool {
	_, found := Find(command, path, getenv)
	return found
}

// Find is LookPath that also says where the command is.
func Find(command, path string, getenv func(string) string) (string, bool) {
	extensions := []string{""}
	if runtime.GOOS == "windows" {
		extensions = append(extensions, strings.Split(strings.ToLower(getenv("PATHEXT")), ";")...)
	}
	for _, dir := range filepath.SplitList(path) {
		if dir == "" {
			continue
		}
		for _, ext := range extensions {
			candidate := filepath.Join(dir, command+ext)
			info, err := os.Stat(candidate)
			if err == nil && info.Mode().IsRegular() && (runtime.GOOS == "windows" || info.Mode().Perm()&0o111 != 0) {
				return candidate, true
			}
		}
	}
	return "", false
}

// WithEnv replaces or adds variables; names compare without case on Windows.
func WithEnv(environ []string, set map[string]string) []string {
	same := func(a, b string) bool {
		if runtime.GOOS == "windows" {
			return strings.EqualFold(a, b)
		}
		return a == b
	}
	out := make([]string, 0, len(environ)+len(set))
	for _, entry := range environ {
		name, _, _ := strings.Cut(entry, "=")
		replaced := false
		for key := range set {
			replaced = replaced || same(name, key)
		}
		if !replaced {
			out = append(out, entry)
		}
	}
	for key, value := range set {
		out = append(out, key+"="+value)
	}
	return out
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
