// Package steps runs install steps: a check, and a command that runs only when the check fails.
package steps

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"

	"github.com/Aquitano/aqt-rig/internal/command"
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
	// Started says the step's command started, which a failed step's Err does not tell: an
	// interrupt during the check fails the step before its command starts.
	Started bool
	// Took is how long the step's command ran.
	Took time.Duration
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
	Limits  Limits
}

// Limits are how long a check and a step may run; zero is no limit.
type Limits struct {
	Check time.Duration
	Step  time.Duration
}

// Unattended are the limits of a run nobody watches, who could stop a step that hangs.
var Unattended = Limits{Check: 2 * time.Minute, Step: 30 * time.Minute}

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
	_, err := r.shell(ctx, r.Limits.Check, check, step.Dir, io.Discard, io.Discard)
	switch {
	case err == nil:
		return Result{Step: step, Outcome: Present}
	case errors.Is(err, context.DeadlineExceeded):
		return Result{Step: step, Outcome: Failed, Err: fmt.Errorf("check: %w", err)}
	case dryRun:
		return Result{Step: step, Outcome: WouldRun}
	}
	start := time.Now()
	started, err := r.shell(ctx, r.Limits.Step, step.Run, step.Dir, r.Stdout, r.Stderr)
	if err != nil {
		return Result{Step: step, Outcome: Failed, Err: err, Started: started, Took: time.Since(start)}
	}
	return Result{Step: step, Outcome: Installed, Started: true, Took: time.Since(start)}
}

var errNoBash = errors.New("bash is required to run install steps")

func (r Runner) shell(ctx context.Context, limit time.Duration, script, dir string, stdout, stderr io.Writer) (started bool, err error) {
	bash, err := Bash()
	if err != nil {
		return false, errNoBash
	}
	if limit > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, limit)
		defer cancel()
	}
	cmd := exec.CommandContext(ctx, bash, "-c", script)
	cmd.Dir = dir
	cmd.Stdout, cmd.Stderr = stdout, stderr
	cmd.Env = command.WithEnv(r.Environ, map[string]string{
		"PATH":     command.ToolPath(r.Home, r.Getenv),
		"DOTFILES": r.Repo,
		"HOME":     r.Home,
	})
	err = command.Exec(ctx, cmd)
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
