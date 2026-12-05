package steps_test

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/Aquitano/aqt-rig/internal/command"
	"github.com/Aquitano/aqt-rig/internal/config"
	"github.com/Aquitano/aqt-rig/internal/steps"
)

func runner(t *testing.T) (steps.Runner, string) {
	t.Helper()
	home, repo := t.TempDir(), t.TempDir()
	return steps.Runner{Home: home, Repo: repo, Getenv: os.Getenv, Environ: os.Environ(), Stdout: io.Discard, Stderr: io.Discard}, repo
}

func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

func TestRunsOnlyStepsWhoseCheckFailsAndKeepsGoingAfterAFailure(t *testing.T) {
	r, dir := runner(t)
	list := []config.Step{
		{Name: "present", Check: "true", Run: "touch present", Dir: dir},
		{Name: "broken", Check: "false", Run: "exit 3", Dir: dir},
		{Name: "no-such-tool-aqt-rig", Run: "touch absent", Dir: dir},
		{Name: "bash", Run: "touch bash-ran", Dir: dir},
	}
	results := r.Run(context.Background(), list, false)
	want := []steps.Outcome{steps.Present, steps.Failed, steps.Installed, steps.Present}
	for i, result := range results {
		if result.Outcome != want[i] {
			t.Errorf("%s: outcome %v, want %v (%v)", result.Step.Name, result.Outcome, want[i], result.Err)
		}
	}
	if exists(filepath.Join(dir, "present")) || exists(filepath.Join(dir, "bash-ran")) {
		t.Error("a step whose check passed ran")
	}
	if !exists(filepath.Join(dir, "absent")) {
		t.Error("the step after a failed one did not run in its folder")
	}
}

func TestDryRunOnlyChecks(t *testing.T) {
	r, dir := runner(t)
	results := r.Run(context.Background(), []config.Step{{Name: "x", Check: "false", Run: "touch ran", Dir: dir}}, true)
	if results[0].Outcome != steps.WouldRun || exists(filepath.Join(dir, "ran")) {
		t.Errorf("dry run: %v, ran=%v", results[0].Outcome, exists(filepath.Join(dir, "ran")))
	}
}

func TestAStepWhoseCheckAnInterruptStoppedFailsWithoutStarting(t *testing.T) {
	r, dir := runner(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	result := r.Run(ctx, []config.Step{{Name: "x", Check: "false", Run: "touch ran", Dir: dir}}, false)[0]
	if result.Outcome != steps.Failed || result.Started || exists(filepath.Join(dir, "ran")) {
		t.Errorf("outcome %v, started %v, ran %v", result.Outcome, result.Started, exists(filepath.Join(dir, "ran")))
	}
}

func TestAStepOrCheckThatHangsFailsAtItsDeadline(t *testing.T) {
	r, dir := runner(t)
	r.Limits = steps.Limits{Check: 200 * time.Millisecond, Step: 200 * time.Millisecond}
	list := []config.Step{
		{Name: "check-hangs", Check: "sleep 10", Run: "touch ran", Dir: dir},
		{Name: "step-hangs", Check: "false", Run: "sleep 10", Dir: dir},
	}
	for _, result := range r.Run(context.Background(), list, false) {
		if result.Outcome != steps.Failed || result.Err == nil || !strings.Contains(result.Err.Error(), "stopped after 200ms") {
			t.Errorf("%s: outcome %v, %v", result.Step.Name, result.Outcome, result.Err)
		}
	}
	if exists(filepath.Join(dir, "ran")) {
		t.Error("a step ran although its check never finished")
	}
}

func TestAStepStoppedAtItsDeadlineTakesItsChildrenWithIt(t *testing.T) {
	r, dir := runner(t)
	r.Limits = steps.Limits{Step: 500 * time.Millisecond}
	step := config.Step{Name: "child-writes-late", Check: "false", Run: "(sleep 2; echo late > late) </dev/null >/dev/null 2>&1 & wait", Dir: dir}
	if result := r.Run(context.Background(), []config.Step{step}, false)[0]; result.Outcome != steps.Failed {
		t.Fatalf("outcome %v, %v", result.Outcome, result.Err)
	}
	time.Sleep(3 * time.Second)
	if exists(filepath.Join(dir, "late")) {
		t.Error("a child of the stopped step kept running and wrote its file")
	}
}

func TestStepsRunInGitBashEvenWhenWSLComesFirst(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("only Windows has two kinds of bash")
	}
	t.Setenv("PATH", `C:\Windows\System32;`+os.Getenv("PATH"))
	r, dir := runner(t)
	r.Environ = os.Environ()
	results := r.Run(context.Background(), []config.Step{{Name: "uname", Check: "false", Run: "uname -s > system", Dir: dir}}, false)
	got, _ := os.ReadFile(filepath.Join(dir, "system"))
	if results[0].Outcome != steps.Installed || !strings.HasPrefix(string(got), "MINGW") && !strings.HasPrefix(string(got), "MSYS") {
		t.Errorf("outcome %v, uname %q; want Git for Windows' bash", results[0].Outcome, got)
	}
}

func TestStepsSeeTheRepoAndTheToolPath(t *testing.T) {
	r, dir := runner(t)
	bin := filepath.Join(r.Home, ".local", "bin")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	name := "aqt-rig-test-tool"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	if err := os.WriteFile(filepath.Join(bin, name), []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	list := []config.Step{{Name: "env", Check: "false", Run: `echo "$DOTFILES" > dotfiles; command -v aqt-rig-test-tool > tool`, Dir: dir}}
	if results := r.Run(context.Background(), list, false); results[0].Outcome != steps.Installed {
		t.Fatalf("step failed: %v", results[0].Err)
	}
	got, _ := os.ReadFile(filepath.Join(dir, "dotfiles"))
	if strings.TrimSpace(string(got)) != r.Repo {
		t.Errorf("DOTFILES = %q, want %q", got, r.Repo)
	}
	if tool, _ := os.ReadFile(filepath.Join(dir, "tool")); len(tool) == 0 {
		t.Error("a tool in ~/.local/bin is not on the steps' path")
	}
	if _, found := command.Find("aqt-rig-test-tool", command.ToolPath(r.Home, os.Getenv), os.Getenv); !found {
		t.Error("Find does not search the tool path")
	}
	if _, found := command.Find("aqt-rig-test-tool", os.Getenv("PATH"), os.Getenv); found {
		t.Error("the tool was found without the tool path")
	}
}
