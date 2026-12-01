// Package command runs the programs aqt-rig hands work to: the scheduler and the package
// managers. Everything that runs them takes a Runner, so tests see the exact commands.
package command

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/Aquitano/aqt-rig/internal/steps"
)

// Runner runs a program and returns what it wrote to standard output.
type Runner func(ctx context.Context, name string, args ...string) ([]byte, error)

// ErrNotFound is a program that is not on the tool path.
var ErrNotFound = exec.ErrNotFound

// Error is a program that ran and did not succeed, or did not start. Code is its exit code, or
// -1 when it did not start.
type Error struct {
	Name   string
	Args   []string
	Code   int
	Stderr string
	Err    error
}

func (e *Error) Error() string {
	text := fmt.Sprintf("%s %s: %v", e.Name, strings.Join(e.Args, " "), e.Err)
	if e.Stderr != "" {
		text += ": " + e.Stderr
	}
	return text
}

func (e *Error) Unwrap() error { return e.Err }

// Exited says whether err is a program that ran and exited with a code other than 0.
func Exited(err error) bool {
	var failed *Error
	return errors.As(err, &failed) && failed.Code > 0
}

// Real runs programs from the home folder, found on the extended tool path, so a timer finds
// mise and Homebrew where a terminal does.
func Real(home string, getenv func(string) string, environ []string) Runner {
	path := steps.ToolPath(home, getenv)
	return func(ctx context.Context, name string, args ...string) ([]byte, error) {
		program, err := find(name, path, getenv)
		if err != nil {
			return nil, &Error{Name: name, Args: args, Code: -1, Err: err}
		}
		cmd := exec.CommandContext(ctx, program, args...)
		cmd.Dir = home
		cmd.Env = steps.WithEnv(environ, map[string]string{"PATH": path})
		var stdout, stderr bytes.Buffer
		cmd.Stdout, cmd.Stderr = &stdout, &stderr
		err = steps.Exec(ctx, cmd)
		out := stdout.Bytes()
		if err == nil {
			return out, nil
		}
		code := -1
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			code = exit.ExitCode()
		}
		return out, &Error{Name: name, Args: args, Code: code, Stderr: strings.TrimSpace(stderr.String()), Err: err}
	}
}

// find looks a program up on path. A program given with its folder is used as it is.
func find(name, path string, getenv func(string) string) (string, error) {
	if filepath.IsAbs(name) {
		return name, nil
	}
	if found, ok := steps.Find(name, path, getenv); ok {
		return found, nil
	}
	return "", fmt.Errorf("%s is not on the tool path: %w", name, ErrNotFound)
}
