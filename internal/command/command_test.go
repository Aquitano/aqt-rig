package command_test

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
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

// A program that starts a service and exits has done its work, with a deadline or without, and
// nothing waits for the service.
func TestAProgramMayLeaveAChildHoldingItsOutput(t *testing.T) {
	t.Parallel()
	bound, cancel := context.WithTimeout(t.Context(), time.Minute)
	t.Cleanup(cancel)
	for name, ctx := range map[string]context.Context{"without a deadline": t.Context(), "with one": bound} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			began := time.Now()
			run := command.Real(t.TempDir(), os.Getenv, os.Environ())
			if out, err := run(ctx, bash(t), "-c", "echo done; cd /; sleep 20 & exit 0"); err != nil || string(out) != "done\n" {
				t.Errorf("a program that started a service and exited 0: %q, %v", out, err)
			}
			if took := time.Since(began); took > 3*command.OutputWait {
				t.Errorf("waited %v for the service", took)
			}
		})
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

func TestAContainedProgramTakesItsChildrenWithItWhenItExits(t *testing.T) {
	dir := t.TempDir()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, bash(t), "-c", "(sleep 1; echo late > late) </dev/null >/dev/null 2>&1 & exit 0")
	cmd.Dir = dir
	if err := command.ExecContained(ctx, cmd); err != nil {
		t.Fatalf("a program that exited 0: %v", err)
	}
	time.Sleep(2 * time.Second)
	if _, err := os.Stat(filepath.Join(dir, "late")); err == nil {
		t.Error("a child of the program kept running after it exited and wrote its file")
	}
}

func TestAContainedProgramWhoseChildHoldsItsOutputEndsWithItsOwnExitCode(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	var out strings.Builder
	cmd := exec.CommandContext(ctx, bash(t), "-c", "sleep 30 & echo done; exit 3")
	cmd.Stdout, cmd.Stderr = &out, &out
	began := time.Now()
	err := command.ExecContained(ctx, cmd)
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.ExitCode() != 3 || out.String() != "done\n" {
		t.Errorf("got %v and output %q; want exit code 3 and done", err, out.String())
	}
	if took := time.Since(began); took >= command.OutputWait {
		t.Errorf("waited %v for the child that held the output", took)
	}
}

func TestFindPassesOverARelativeFolder(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	name := "aqt-rig-test-tool"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	for _, folder := range []string{"bin", "first"} {
		if err := os.MkdirAll(filepath.Join(dir, folder), 0o750); err != nil {
			t.Fatal(err)
		}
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
	if got, ok := command.Find("aqt-rig-test-tool", "bin", pathext); ok {
		t.Errorf("Find through a relative folder = %q; want nothing", got)
	}
	// A file nothing can run, without an extension on Windows and without the executable bit
	// elsewhere, in an earlier folder.
	if err := os.WriteFile(filepath.Join(dir, "first", "aqt-rig-test-tool"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	noPathext := func(string) string { return "" }
	path := filepath.Join(dir, "first") + string(os.PathListSeparator) + filepath.Join(dir, "bin")
	if got, ok := command.Find("aqt-rig-test-tool", path, noPathext); !ok || got != filepath.Join(dir, "bin", name) {
		t.Errorf("without PATHEXT, Find = %q, %v; want the program in bin", got, ok)
	}
}

func TestToolDirsOfferAFolderOnlyOnItsSystemAndOnlyWhenAbsolute(t *testing.T) {
	home := t.TempDir()
	t.Chdir(home)
	local := filepath.Join(home, "AppData", "Local")
	winget := filepath.Join(local, "Microsoft", "WinGet", "Links")
	folders := []string{filepath.Join(home, ".local", "bin"), winget}
	if runtime.GOOS != "windows" {
		// Under the working directory, where a relative C:/Program Files/PowerShell/7 would lead.
		folders = append(folders, filepath.Join(home, "C:", "Program Files", "PowerShell", "7"))
	}
	for _, folder := range folders {
		if err := os.MkdirAll(folder, 0o750); err != nil {
			t.Fatal(err)
		}
	}
	getenv := func(name string) string {
		if name == "LOCALAPPDATA" {
			return local
		}
		return ""
	}
	for _, goos := range []string{"windows", "darwin", "linux"} {
		dirs := command.ToolDirsOn(goos, home, getenv)
		if !slices.Contains(dirs, filepath.Join(home, ".local", "bin")) {
			t.Errorf("%s: %q lacks ~/.local/bin", goos, dirs)
		}
		if slices.Contains(dirs, winget) != (goos == "windows") {
			t.Errorf("%s: %q, want WinGet's links on Windows alone", goos, dirs)
		}
		for _, dir := range dirs {
			if !filepath.IsAbs(dir) {
				t.Errorf("%s: %q holds the relative folder %q", goos, dirs, dir)
			}
		}
	}
}

func TestAnErrorHoldsNoLoginOfAURL(t *testing.T) {
	err := command.NewError("git", []string{"remote", "add", "origin", "https://s3cret@h.example/x.git"},
		"fatal: could not read Password for 'https://s3cret@h.example': no\nssh://me:s3cret@h.example/x", errors.New("exit status 128")).Error()
	if strings.Contains(err, "s3cret") || !strings.Contains(err, "'https://h.example'") || !strings.Contains(err, "ssh://me@h.example/x") {
		t.Error(err)
	}
	const plain = "git@h.example:me/x.git https://h.example/@me/x mail me@h.example"
	if got := command.WithoutLogins(plain); got != plain {
		t.Errorf("%q became %q", plain, got)
	}
}
