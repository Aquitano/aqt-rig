package command_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/Aquitano/aqt-rig/internal/command"
	"github.com/Aquitano/aqt-rig/internal/steps"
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

// A program that is still open for writing, as one just written is while another goroutine forks,
// starts once it is closed.
func TestTheRealRunnerStartsAProgramOnceNothingHoldsItOpenForWriting(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("only Linux refuses to start a program that is open for writing")
	}
	program := filepath.Join(t.TempDir(), "program")
	file, err := os.OpenFile(program, os.O_CREATE|os.O_WRONLY, 0o700)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := file.WriteString("#!/bin/sh\necho started\n"); err != nil {
		t.Fatal(err)
	}
	time.AfterFunc(30*time.Millisecond, func() { _ = file.Close() })
	out, err := command.Real(t.TempDir(), os.Getenv, os.Environ())(context.Background(), program)
	if err != nil || string(out) != "started\n" {
		t.Errorf("got %q, %v", out, err)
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
	run := command.Real(t.TempDir(), os.Getenv, os.Environ())
	if _, err := run(context.Background(), bash(t), "-c", "sleep 6 & exit 0"); err != nil {
		t.Errorf("a program that started a service and exited 0: %v", err)
	}
}

func TestAProgramStoppedAtItsDeadlineTakesItsChildrenWithIt(t *testing.T) {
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
	run := command.Real(t.TempDir(), os.Getenv, os.Environ())
	ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()
	if _, err := run(ctx, bash(t), "-c", "sleep 3 & exit 7"); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("a failed program whose child held its output past the deadline: %v", err)
	}
}

// A step or a tool runs in another folder than aqt-rig, so a program found through a relative
// folder of PATH is named by its absolute path.
func TestFindNamesAProgramByItsAbsolutePath(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	name := "aqt-rig-test-tool"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	if err := os.MkdirAll(filepath.Join(dir, "bin"), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "bin", name), nil, 0o700); err != nil {
		t.Fatal(err)
	}
	pathext := func(name string) string {
		if name == "PATHEXT" {
			return ".EXE"
		}
		return ""
	}
	if got, ok := command.Find("aqt-rig-test-tool", "bin", pathext); !ok || !filepath.IsAbs(got) {
		t.Errorf("Find = %q, %v; want an absolute path", got, ok)
	}
	// A file nothing can run, without an extension on Windows and without the executable bit
	// elsewhere, in an earlier folder.
	if err := os.MkdirAll(filepath.Join(dir, "first"), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "first", "aqt-rig-test-tool"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	noPathext := func(string) string { return "" }
	path := "first" + string(os.PathListSeparator) + "bin"
	if got, ok := command.Find("aqt-rig-test-tool", path, noPathext); !ok || filepath.Base(filepath.Dir(got)) != "bin" {
		t.Errorf("without PATHEXT, Find = %q, %v; want the program in bin", got, ok)
	}
}
