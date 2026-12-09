package command_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/Aquitano/aqt-rig/internal/command"
	"github.com/Aquitano/aqt-rig/internal/steps"
)

func TestTheRealRunnerTellsAMissingProgramFromAFailedOne(t *testing.T) {
	t.Parallel()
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

func bash(t *testing.T) string {
	t.Helper()
	path, err := steps.Bash()
	if err != nil {
		t.Fatal(err)
	}
	return path
}

func TestAProgramWithoutADeadlineMayLeaveAChildHoldingItsOutput(t *testing.T) {
	t.Parallel()
	run := command.Real(t.TempDir(), os.Getenv, os.Environ())
	if _, err := run(context.Background(), bash(t), "-c", "sleep 6 & exit 0"); err != nil {
		t.Errorf("a program that started a service and exited 0: %v", err)
	}
}

func TestAProgramStoppedAtItsDeadlineTakesItsChildrenWithIt(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	run := command.Real(home, os.Getenv, os.Environ())
	ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()
	if _, err := run(ctx, bash(t), "-c", "(sleep 2; echo late > late) </dev/null >/dev/null 2>&1 & wait"); err == nil {
		t.Fatal("a program stopped at its deadline succeeded")
	}
	time.Sleep(3 * time.Second)
	if _, err := os.Stat(filepath.Join(home, "late")); err == nil {
		t.Error("a child of the stopped program kept running and wrote its file")
	}
}

func TestADeadlineStillEndsAChildThatHoldsTheOutputAfterItsProgramExited(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	run := command.Real(home, os.Getenv, os.Environ())
	ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()
	if _, err := run(ctx, bash(t), "-c", "(sleep 2; echo late > late) & exit 0"); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("a program whose child held its output past the deadline: %v", err)
	}
	time.Sleep(3 * time.Second)
	if _, err := os.Stat(filepath.Join(home, "late")); err == nil {
		t.Error("the child kept running past the deadline and wrote its file")
	}
}

func TestADeadlineThatEndsAChildIsTheErrorEvenWhenItsProgramFailed(t *testing.T) {
	t.Parallel()
	run := command.Real(t.TempDir(), os.Getenv, os.Environ())
	ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()
	if _, err := run(ctx, bash(t), "-c", "sleep 3 & exit 7"); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("a failed program whose child held its output past the deadline: %v", err)
	}
}
