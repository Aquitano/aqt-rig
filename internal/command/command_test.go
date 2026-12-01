package command_test

import (
	"context"
	"errors"
	"os"
	"testing"

	"github.com/Aquitano/aqt-rig/internal/command"
)

func TestTheRealRunnerTellsAMissingProgramFromAFailedOne(t *testing.T) {
	run := command.Real(t.TempDir(), os.Getenv, os.Environ())
	_, err := run(context.Background(), "aqt-rig-no-such-program")
	if !errors.Is(err, command.ErrNotFound) || command.Exited(err) {
		t.Errorf("a missing program: %v", err)
	}
	_, err = run(context.Background(), "git", "--no-such-option")
	if errors.Is(err, command.ErrNotFound) || !command.Exited(err) {
		t.Errorf("a program that failed: %v", err)
	}
	if out, err := run(context.Background(), "git", "--version"); err != nil || len(out) == 0 {
		t.Errorf("git --version: %q, %v", out, err)
	}
}
