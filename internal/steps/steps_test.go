package steps_test

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Aquitano/aqt-rig/internal/command"
	"github.com/Aquitano/aqt-rig/internal/config"
	"github.com/Aquitano/aqt-rig/internal/steps"
)

func TestDownloadVerifiesBeforePublishing(t *testing.T) {
	t.Parallel()
	r, _ := runner(t)
	var requests atomic.Int32
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requests.Add(1)
		_, _ = io.WriteString(w, "worker")
	}))
	defer server.Close()
	r.HTTP = server.Client()
	file := &config.DownloadSpec{URL: server.URL, SHA256: strings.Repeat("0", 64), Target: "~/.local/bin/tool", Executable: true}
	action := steps.Action{Kind: config.Download, File: file}
	step := steps.Step{Name: "tool", Check: action, Run: action}
	target := filepath.Join(r.Home, ".local", "bin", "tool")
	if got := run(r, step, true); got.Outcome != steps.WouldRun || requests.Load() != 0 {
		t.Fatal(got)
	}
	if got := run(r, step, false); got.Outcome != steps.Failed || !strings.Contains(got.Err.Error(), "SHA-256") || exists(target) {
		t.Fatal(got)
	}
	file.SHA256 = fmt.Sprintf("%x", sha256.Sum256([]byte("worker")))
	if got := run(r, step, false); got.Outcome != steps.Installed {
		t.Fatal(got)
	}
	if got := run(r, step, false); got.Outcome != steps.Present || requests.Load() != 2 {
		t.Fatal(got)
	}
	file.SHA256 = strings.Repeat("0", 64)
	if got := run(r, step, false); got.Outcome != steps.Failed || requests.Load() != 2 {
		t.Fatal(got)
	}
	if data, err := os.ReadFile(target); err != nil || string(data) != "worker" {
		t.Fatalf("installed %q: %v", data, err)
	}
}

func runner(t *testing.T) (steps.Runner, string) {
	t.Helper()
	home, repo := t.TempDir(), t.TempDir()
	return steps.Runner{Home: home, Repo: repo, Getenv: os.Getenv, Environ: os.Environ(), Stdout: io.Discard, Stderr: io.Discard}, repo
}

func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

func sh(text string) steps.Action { return steps.Action{Kind: config.Shell, Arg: text} }

func run(r steps.Runner, step steps.Step, dryRun bool) steps.Result {
	return r.Run(context.Background(), step, dryRun)
}

func TestAStepRunsOnlyWhenItsCheckFails(t *testing.T) {
	r, dir := runner(t)
	cases := []struct {
		step    steps.Step
		outcome steps.Outcome
		why     string
	}{
		{steps.Step{Name: "present", Check: sh("true"), Run: sh("touch present")}, steps.Present, ""},
		{steps.Step{Name: "broken", Check: sh("exit 3"), Run: sh("exit 4")}, steps.Failed, "the check exited 3"},
		{steps.Step{Name: "absent", Check: steps.Action{Kind: config.OnPath, Arg: "no-such-tool-aqt-rig"}, Run: sh("touch absent")}, steps.Installed, "no-such-tool-aqt-rig is not on the tool path"},
		{steps.Step{Name: "linked", Check: steps.Action{Kind: config.IsLink, Arg: "~/.x"}, Run: sh("touch linked")}, steps.Installed, "~/.x is not a link"},
		{steps.Step{Name: "there", Check: steps.Action{Kind: config.Exists, Arg: "~/.y"}, Run: steps.Action{Kind: config.Script, Arg: "make-y.sh"}}, steps.Installed, "~/.y does not exist"},
	}
	if err := os.WriteFile(filepath.Join(dir, "make-y.sh"), []byte("touch \"$HOME/.y\"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, c := range cases {
		result := run(r, c.step, false)
		if result.Outcome != c.outcome || result.Why != c.why {
			t.Errorf("%s: outcome %v, why %q, want %v, %q (%v)", c.step.Name, result.Outcome, result.Why, c.outcome, c.why, result.Err)
		}
	}
	if exists(filepath.Join(dir, "present")) || !exists(filepath.Join(dir, "absent")) || !exists(filepath.Join(r.Home, ".y")) {
		t.Error("a step ran although its check passed, or did not run in the repo although it failed")
	}
	if result := run(r, cases[4].step, false); result.Outcome != steps.Present {
		t.Errorf("exists() after the script made the file: %v", result.Outcome)
	}
}

// unchanged() passes while the file or folder hashes as it did when the step last succeeded.
// Check says no only for a check that ran to its end and said no, so a failed undo is never taken
// for a thing already gone because its check could not start.
func TestCheckSaysNoOnlyForACheckThatRanToItsEnd(t *testing.T) {
	r, _ := runner(t)
	ctx := context.Background()
	for _, check := range []steps.Action{sh("exit 1"), {Kind: config.Exists, Arg: "~/.missing"}, {Kind: config.OnPath, Arg: "no-such-tool-aqt-rig"}} {
		if passed, err := r.Check(ctx, check); passed || err != nil {
			t.Errorf("%s %s: passed %v, %v; want a plain no", check.Kind, check.Arg, passed, err)
		}
	}
	r.Repo = filepath.Join(r.Repo, "gone")
	if passed, err := r.Check(ctx, sh("exit 1")); passed || err == nil {
		t.Errorf("a check that could not start: passed %v, %v; want an error", passed, err)
	}
}

// A folder link on Windows is a junction, which Go reports as an irregular file.
func TestALinkCheckPassesForAJunction(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("junctions exist only on Windows")
	}
	r, dir := runner(t)
	path := filepath.Join(r.Home, "j")
	if out, err := exec.Command("cmd", "/c", "mklink", "/J", path, dir).CombinedOutput(); err != nil {
		t.Fatalf("mklink: %v %s", err, out)
	}
	check := steps.Action{Kind: config.IsLink, Arg: "~/j"}
	if passed, err := r.Check(context.Background(), check); !passed || err != nil {
		t.Errorf("Check: passed %v, %v; want a junction to count as a link", passed, err)
	}
	if result := run(r, steps.Step{Name: "linked", Check: check, Run: sh("exit 1")}, false); result.Outcome != steps.Present {
		t.Errorf("outcome %v, why %q; want Present for a junction", result.Outcome, result.Why)
	}
}

func TestUnchangedComparesWithTheHashOfTheLastSuccess(t *testing.T) {
	r, dir := runner(t)
	if err := os.WriteFile(filepath.Join(dir, "install.sh"), []byte("true\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	step := steps.Step{Name: "tools", Check: steps.Action{Kind: config.Unchanged, Arg: "install.sh"}, Run: steps.Action{Kind: config.Script, Arg: "install.sh"}}
	first := run(r, step, false)
	if first.Outcome != steps.Installed || first.Why != "the step has not succeeded here yet" || first.Hash == "" {
		t.Fatalf("first run: %+v", first)
	}
	step.Unchanged = first.Hash
	if again := run(r, step, false); again.Outcome != steps.Present {
		t.Errorf("an unchanged file ran the step again: %+v", again)
	}
	if err := os.WriteFile(filepath.Join(dir, "install.sh"), []byte("true\ntrue\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if changed := run(r, step, true); changed.Outcome != steps.WouldRun || changed.Why != "install.sh changed since the step last succeeded" {
		t.Errorf("a changed file: %+v", changed)
	}
}

func TestAnInstallerIsDownloadedAndRunWithBash(t *testing.T) {
	r, dir := runner(t)
	var asked string
	r.Download = func(_ context.Context, url string) ([]byte, error) {
		asked = url
		return []byte("touch \"$DOTFILES/installed\"\n"), nil
	}
	step := steps.Step{Name: "tool", Check: sh("false"), Run: steps.Action{Kind: config.Installer, Arg: "https://example.test/install.sh"}}
	if result := run(r, step, false); result.Outcome != steps.Installed || asked != "https://example.test/install.sh" || !exists(filepath.Join(dir, "installed")) {
		t.Errorf("outcome %v, asked %q, %v", result.Outcome, asked, result.Err)
	}
}

// A value in the step's env reaches its check and its command as exactly its text, so a quote or
// a $(...) in it runs nothing, and the command's text is passed as it was written.
func TestAValueInEnvReachesTheCommandAsItsText(t *testing.T) {
	const value = `a b it's "q" $(echo x)`
	env := map[string]string{"VALUE": value}
	shapes := []steps.Action{
		{Kind: config.Shell, Arg: `printf '%s' "$VALUE" > out`, Env: env},
	}
	if _, err := exec.LookPath("pwsh"); err == nil {
		shapes = append(shapes, steps.Action{Kind: config.Pwsh, Arg: "Set-Content -NoNewline -Path out -Value $env:VALUE", Env: env})
	}
	for _, run := range shapes {
		r, dir := runner(t)
		// The check fails, so the command runs, only when it got the value as it is.
		check := steps.Action{Kind: config.Shell, Arg: `test "$VALUE" != 'a b it'"'"'s "q" $(echo x)' || test -e out`, Env: env}
		result := r.Run(context.Background(), steps.Step{Name: "value", Check: check, Run: run}, false)
		if got, err := os.ReadFile(filepath.Join(dir, "out")); result.Outcome != steps.Installed || err != nil || string(got) != value {
			t.Errorf("%s: wrote %q (%v, %v, %s)", run.Kind, got, result.Err, err, result.Why)
		}
	}
}

func TestAStepNeverSeesTheOnePasswordServiceToken(t *testing.T) {
	const token = "ops_sentinel_token"
	r, dir := runner(t)
	r.Environ = append(r.Environ, "OP_SERVICE_ACCOUNT_TOKEN="+token, "op_token="+token)
	step := steps.Step{Name: "token", Check: sh("false"), Run: sh("env > seen")}
	if result := run(r, step, false); result.Outcome != steps.Installed {
		t.Fatalf("step failed: %v", result.Err)
	}
	if seen, err := os.ReadFile(filepath.Join(dir, "seen")); err != nil || strings.Contains(string(seen), token) {
		t.Errorf("the step saw the service token (%v):\n%s", err, seen)
	}
}

func TestAStepWhoseCheckAnInterruptStoppedFailsWithoutStarting(t *testing.T) {
	r, dir := runner(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	result := r.Run(ctx, steps.Step{Name: "x", Check: sh("false"), Run: sh("touch ran")}, false)
	if result.Outcome != steps.Failed || result.Started || exists(filepath.Join(dir, "ran")) {
		t.Errorf("outcome %v, started %v, ran %v", result.Outcome, result.Started, exists(filepath.Join(dir, "ran")))
	}
}

func TestAStepOrCheckThatHangsFailsAtItsDeadline(t *testing.T) {
	r, dir := runner(t)
	r.Limits = steps.Limits{Check: 200 * time.Millisecond, Step: 200 * time.Millisecond}
	for _, step := range []steps.Step{
		{Name: "check-hangs", Check: sh("sleep 10"), Run: sh("touch ran")},
		{Name: "step-hangs", Check: sh("false"), Run: sh("sleep 10")},
	} {
		if result := run(r, step, false); result.Outcome != steps.Failed || result.Err == nil || !strings.Contains(result.Err.Error(), "stopped after 200ms") {
			t.Errorf("%s: outcome %v, %v", step.Name, result.Outcome, result.Err)
		}
	}
	if exists(filepath.Join(dir, "ran")) {
		t.Error("a step ran although its check never finished")
	}
}

func TestAStepStoppedAtItsDeadlineTakesItsChildrenWithIt(t *testing.T) {
	r, dir := runner(t)
	r.Limits = steps.Limits{Step: 500 * time.Millisecond}
	step := steps.Step{Name: "child-writes-late", Check: sh("false"), Run: sh("(sleep 2; echo late > late) </dev/null >/dev/null 2>&1 & wait")}
	if result := run(r, step, false); result.Outcome != steps.Failed {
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
	result := run(r, steps.Step{Name: "uname", Check: sh("false"), Run: sh("uname -s > system")}, false)
	got, _ := os.ReadFile(filepath.Join(dir, "system"))
	if result.Outcome != steps.Installed || !strings.HasPrefix(string(got), "MINGW") && !strings.HasPrefix(string(got), "MSYS") {
		t.Errorf("outcome %v, uname %q; want Git for Windows' bash", result.Outcome, got)
	}
}

// PowerShell 7 that an earlier step installed is on the tool path, not on the PATH aqt-rig started with.
func TestPwshStepsRunThePowerShellOnTheToolPath(t *testing.T) {
	r, dir := runner(t)
	bin := filepath.Join(r.Home, ".local", "bin")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	name, script := "pwsh", "#!/bin/sh\necho \"$@\" > ran\n"
	if runtime.GOOS == "windows" {
		name, script = "pwsh.cmd", "@echo %* > ran\r\n"
	}
	if err := os.WriteFile(filepath.Join(bin, name), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	step := steps.Step{Name: "module", Check: sh("false"), Run: steps.Action{Kind: config.Pwsh, Arg: "Install-PSResource"}}
	result := run(r, step, false)
	got, _ := os.ReadFile(filepath.Join(dir, "ran"))
	if result.Outcome != steps.Installed || !strings.Contains(string(got), "Install-PSResource") {
		t.Errorf("outcome %v (%v), the PowerShell in ~/.local/bin got %q", result.Outcome, result.Err, got)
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
	step := steps.Step{Name: "env", Check: sh("false"), Run: sh(`echo "$DOTFILES" > dotfiles; command -v aqt-rig-test-tool > tool`)}
	if result := run(r, step, false); result.Outcome != steps.Installed {
		t.Fatalf("step failed: %v", result.Err)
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

// A check a signal ended said nothing, so the step does not run on it.
func TestACheckThatASignalEndsIsNoNo(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows has no signals")
	}
	r, dir := runner(t)
	if got := run(r, steps.Step{Name: "tool", Check: sh("kill -9 $$"), Run: sh("touch ran")}, false); got.Outcome != steps.Failed || exists(filepath.Join(dir, "ran")) {
		t.Errorf("outcome %v, %v; the step ran: %v", got.Outcome, got.Err, exists(filepath.Join(dir, "ran")))
	}
}

func TestAnInstallerThatIsNeverSentFailsAtTheDeadline(t *testing.T) {
	r, _ := runner(t)
	r.Limits = steps.Limits{Step: 200 * time.Millisecond}
	r.Download = func(ctx context.Context, _ string) ([]byte, error) {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(10 * time.Second):
			return nil, errors.New("the download had no deadline")
		}
	}
	step := steps.Step{Name: "tool", Check: sh("false"), Run: steps.Action{Kind: config.Installer, Arg: "https://example.test/install.sh"}}
	if got := run(r, step, false); got.Outcome != steps.Failed || !errors.Is(got.Err, context.DeadlineExceeded) {
		t.Errorf("outcome %v, %v", got.Outcome, got.Err)
	}
}
