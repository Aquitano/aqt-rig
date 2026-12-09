package cli_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"

	"github.com/Aquitano/aqt-rig/internal/command"
	"github.com/Aquitano/aqt-rig/internal/extensions"
	"github.com/Aquitano/aqt-rig/internal/lock"
	"github.com/Aquitano/aqt-rig/internal/state"
)

// recorder appends the event, and the sync state and reason it reads, to events.log in the home
// folder.
const recorder = `import { appendFileSync } from "node:fs";
import { readEvent } from "../../.rig/aqt-rig.ts";

const { event, status } = await readEvent();
appendFileSync(process.env.HOME + "/events.log", [event, status.sync.state, status.sync.reason?.code].join(" ").trim() + "\n");
`

var (
	pathNodeExec = sync.OnceValues(func() (string, error) {
		out, err := exec.Command("node", "-p", "process.execPath").Output()
		if err != nil {
			return "", err
		}
		return strings.TrimSpace(string(out)), nil
	})
	nodeRunsTS sync.Map // string -> bool
)

func canNodeRunTS(ctx context.Context, program string) bool {
	if cached, ok := nodeRunsTS.Load(program); ok {
		return cached.(bool)
	}
	ok := exec.CommandContext(ctx, program, "-e", "process.exit(process.features.typescript ? 0 : 1)").Run() == nil
	nodeRunsTS.Store(program, ok)
	return ok
}

const extensionRigYAML = `rig: "1.2.3"
sync:
  branch: main
upgrade:
  every: weekly
  managers: [mise, brew-formulae]
`

const extensionRigTS = `import { profile, rig } from "aqt-rig";

export default rig({
  profiles: {
    linux: profile("linux", () => {}),
    mac: profile("mac", () => {}),
    windows: profile("windows", () => {}),
  },
  default: { linux: "linux", mac: "mac", windows: "windows" },
});
`

// tsRepo is a committed repo with the extensions given by name and source, pushed to a bare
// remote. It needs Node 22.18 or later on PATH, so the test runs only with AQT_RIG_TEST_NODE=1.
func tsRepo(t *testing.T, extensions ...string) (*fixture, string) {
	t.Helper()
	if os.Getenv("AQT_RIG_TEST_NODE") != "1" {
		t.Skip("set AQT_RIG_TEST_NODE=1 to run extensions with the Node on PATH")
	}
	f := setup(t)
	for _, name := range []string{"SYSTEMROOT", "LOCALAPPDATA", "USERPROFILE", "HOME"} {
		f.env[name] = os.Getenv(name)
	}
	linkNode(t, f.home)
	// The installers' folders come before PATH on the tool path, so a Node in one of them, such as
	// Homebrew's, runs the extensions instead of the one linked above.
	getenv := func(name string) string { return f.env[name] }
	first, _ := command.Find("node", command.ToolPath(f.home, getenv), getenv)
	if !canNodeRunTS(t.Context(), first) {
		t.Skipf("the tool path finds %s before the Node of PATH, and it does not run .ts files; remove it or update it", first)
	}
	dir := filepath.Join(f.home, "config")
	f.write(dir, "rig.yaml", extensionRigYAML)
	f.write(dir, ".gitignore", ".rig/\n")
	f.write(dir, "rig.ts", extensionRigTS)
	for i := 0; i+1 < len(extensions); i += 2 {
		f.write(dir, "extensions/"+extensions[i]+"/index.ts", extensions[i+1])
	}
	f.git(dir, "init", "-q", "-b", "main")
	f.git(dir, "add", "-A")
	f.git(dir, "commit", "-qm", "feat: config with extensions")
	remote := filepath.Join(t.TempDir(), "remote.git")
	f.git(dir, "init", "-q", "--bare", "-b", "main", remote)
	f.git(dir, "remote", "add", "origin", remote)
	f.git(dir, "push", "-q", "-u", "origin", "main")
	f.write(f.home, ".config/aqt-rig/machine.yaml", "repo: "+filepath.ToSlash(dir)+"\n")
	return f, dir
}

// linkNode puts the Node of PATH into ~/.local/bin, which the tool path searches before
// /usr/local/bin, where a CI runner keeps an older Node of its own.
func linkNode(t *testing.T, home string) {
	t.Helper()
	target, err := pathNodeExec()
	if err != nil {
		t.Fatalf("find the Node on PATH: %v", err)
	}
	bin := filepath.Join(home, ".local", "bin")
	if err := os.MkdirAll(bin, 0o750); err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS == "windows" {
		dst := filepath.Join(bin, "node.exe")
		// Prefer a symlink (works across drives on CI runners), then hard link, then copy.
		if err = os.Symlink(target, dst); err != nil {
			if err = os.Link(target, dst); err != nil {
				var program []byte
				if program, err = os.ReadFile(target); err == nil {
					err = os.WriteFile(dst, program, 0o700)
				}
			}
		}
	} else {
		err = os.Symlink(target, filepath.Join(bin, "node"))
	}
	if err != nil {
		t.Fatal(err)
	}
}

func (f *fixture) events() string {
	f.t.Helper()
	data, err := os.ReadFile(filepath.Join(f.home, "events.log"))
	if err != nil && !os.IsNotExist(err) {
		f.t.Fatal(err)
	}
	return string(data)
}

type extensionsJSON struct {
	Extensions struct {
		Commit string `json:"commit"`
		Failed []struct {
			Name  string `json:"name"`
			Event string `json:"event"`
			Error string `json:"error"`
		} `json:"failed"`
		Off bool `json:"off"`
	} `json:"extensions"`
}

// failures are the failed extensions as lines of name, event and reason.
func (s extensionsJSON) failures() string {
	var lines []string
	for _, f := range s.Extensions.Failed {
		lines = append(lines, f.Name+" "+f.Event+": "+f.Error)
	}
	return strings.Join(lines, "\n")
}

func (f *fixture) extensionsStatus(repo string) extensionsJSON {
	f.t.Helper()
	var s extensionsJSON
	if err := json.Unmarshal([]byte(f.expect(0, "--repo", repo, "status", "--json")), &s); err != nil {
		f.t.Fatal(err)
	}
	return s
}

// An extension runs after a sync that ends ok, one that stops blocked, and one whose config does
// not load, and reads the status each ended with.
func TestExtensionsRunAfterEverySyncWhateverStateItEndsIn(t *testing.T) {
	t.Parallel()
	f, dir := tsRepo(t, "record", recorder)
	f.expect(0, "--repo", dir, "sync")
	f.git(dir, "checkout", "-q", "-b", "wip")
	f.expect(3, "--repo", dir, "sync")
	f.git(dir, "checkout", "-q", "main")
	f.write(dir, "rig.ts", strings.Replace(mustRead(t, filepath.Join(dir, "rig.ts")), `profile("linux"`, `profile("bsd"`, 1))
	f.git(dir, "commit", "-qam", "break the config")
	f.expect(1, "--repo", dir, "sync")
	if got, want := f.events(), "sync ok\nsync blocked not-on-branch\nsync error config-invalid\n"; got != want {
		t.Errorf("events.log = %q, want %q", got, want)
	}
}

// A command on another repo neither installs nor runs its extensions, since this machine has one
// install, of the checkout machine.yaml remembers.
func TestACommandOnAnotherRepoRunsNoExtensions(t *testing.T) {
	t.Parallel()
	f, dir := tsRepo(t, "record", recorder)
	f.write(f.home, ".config/aqt-rig/machine.yaml", "repo: "+filepath.ToSlash(filepath.Join(f.home, "elsewhere"))+"\n")
	f.expect(0, "--repo", dir, "sync")
	if got := f.events(); got != "" {
		t.Errorf("extensions of another repo ran: %q", got)
	}
	if entries, _ := os.ReadDir(filepath.Join(f.home, ".local", "state", "aqt-rig", "extensions")); len(entries) != 0 {
		t.Errorf("extensions of another repo were installed: %v", entries)
	}
}

func TestAMachineThePinHoldsBackRunsNoExtensions(t *testing.T) {
	t.Parallel()
	f, dir := tsRepo(t, "record", recorder)
	store := state.Open(f.home)
	heldFor := func(release string) {
		t.Helper()
		last := state.SyncResult{State: state.SyncBlocked, Reason: &state.Reason{Code: state.ReasonRigVersion}, WantedRelease: release}
		if err := store.Update(func(st *state.State) { st.Sync = &state.SyncRecord{Last: last} }); err != nil {
			t.Fatal(err)
		}
	}
	heldFor("1.3.0")
	f.version = "1.3.0"
	f.expect(3, "--repo", dir, "apply")
	if entries, _ := os.ReadDir(filepath.Join(f.home, ".local", "state", "aqt-rig", "extensions")); f.events() != "" || len(entries) != 0 {
		t.Errorf("an apply refused for the checkout's pin, on the release sync held for, ran extensions %q, or installed %v", f.events(), entries)
	}
	heldFor("")
	f.version = ""
	f.expect(0, "--repo", dir, "apply")
	if f.events() == "" {
		t.Error("the pinned release ran no extensions")
	}
}

// A failing extension changes no exit code, shows in status until it runs without failing, and an
// aqt-rig an extension starts runs no extensions. The reason is the error's message, also when
// Node prints the error's properties after its stack, or the extension logged an error before.
func TestAFailingExtensionChangesNoExitCodeAndShowsInStatus(t *testing.T) {
	t.Parallel()
	f, dir := tsRepo(t, "fail", "console.warn(new Error(\"setup warning\"));\nthrow Object.assign(new Error(\"boom\"), { code: \"E_BOOM\" });\n", "record", recorder)
	out := f.expect(0, "--repo", dir, "apply")
	if !strings.Contains(out, "extension fail failed after apply: exit status 1: Error: boom") {
		t.Errorf("apply with a failing extension:\n%s", out)
	}
	if out := f.expect(0, "--repo", dir, "status"); !strings.Contains(out, "extension fail failed after apply, just now: exit status 1: Error: boom") {
		t.Errorf("status after a failing extension:\n%s", out)
	}
	if s := f.extensionsStatus(dir); len(s.Extensions.Failed) != 1 || s.Extensions.Failed[0].Name != "fail" || s.Extensions.Failed[0].Event != "apply" {
		t.Errorf("status --json after a failing extension: %+v", s.Extensions)
	}

	f.env["AQT_RIG_EVENT"] = "apply"
	f.expect(0, "--repo", dir, "apply")
	delete(f.env, "AQT_RIG_EVENT")
	if got := f.events(); got != "apply never\n" {
		t.Errorf("events.log after a nested apply = %q, want only the first apply", got)
	}

	f.write(dir, "extensions/fail/index.ts", "console.log(\"fixed\");\n")
	f.git(dir, "commit", "-qam", "fix the extension")
	f.expect(0, "--repo", dir, "apply")
	if out := f.expect(0, "--repo", dir, "status"); strings.Contains(out, "extension") {
		t.Errorf("status after the extension ran without failing:\n%s", out)
	}

	for source, want := range map[string]string{
		"console.warn(new Error(\"setup warning\"));\nconsole.error(\"API token missing\");\nprocess.exit(2);\n": "exit status 2: API token missing",
		"console.error(Object.assign(new Error(\"caught\"), { code: \"E_CAUGHT\" }));\nprocess.exit(1);\n":       "exit status 1: Error: caught",
	} {
		f.write(dir, "extensions/fail/index.ts", source)
		f.git(dir, "commit", "-qam", "exit with a message")
		if out := f.expect(0, "--repo", dir, "apply"); !strings.Contains(out, "extension fail failed after apply: "+want) {
			t.Errorf("apply with an extension that exits after printing why:\n%s", out)
		}
	}
}

// A sync the timer started that also upgraded runs the extensions for sync, then for upgrade.
func TestATimerSyncThatUpgradedRunsTheExtensionsForSyncAndUpgrade(t *testing.T) {
	t.Parallel()
	f, dir := tsRepo(t, "record", recorder)
	rig, err := os.ReadFile(filepath.Join(dir, "rig.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	f.write(dir, "rig.yaml", strings.Replace(string(rig), "managers: [mise, brew-formulae]", "managers: []", 1))
	f.git(dir, "commit", "-qam", "upgrade no package manager")
	f.machine = newFakeMachine()
	f.expect(0, "--repo", dir, "sync", "--scheduled")
	if got, want := f.events(), "sync ok\nupgrade ok\n"; got != want {
		t.Errorf("events.log = %q, want %q", got, want)
	}
}

// The report goes out after the extensions, so it carries the failures of the run it follows.
func TestTheReportCarriesTheExtensionsOfTheRunItFollows(t *testing.T) {
	t.Parallel()
	f, dir := tsRepo(t, "fail", "process.exit(2);\n")
	h := newHub(t)
	f.write(f.home, ".config/aqt-rig/machine.yaml", "repo: "+filepath.ToSlash(dir)+"\nreport: {url: '"+h.endpoint+"'}\n")
	f.expect(0, "--repo", dir, "apply")
	var body extensionsJSON
	if err := json.Unmarshal(h.last(t, 1).body, &body); err != nil {
		t.Fatal(err)
	}
	if len(body.Extensions.Failed) != 1 || body.Extensions.Failed[0].Name != "fail" {
		t.Errorf("the report after a failing extension: %+v", body.Extensions)
	}
}

// extensions: off in machine.yaml installs and runs none, and status says so.
func TestExtensionsOffInMachineYAMLInstallAndRunNone(t *testing.T) {
	t.Parallel()
	f, dir := tsRepo(t, "record", recorder)
	f.write(f.home, ".config/aqt-rig/machine.yaml", "repo: "+filepath.ToSlash(dir)+"\nextensions: off\n")
	f.expect(0, "--repo", dir, "apply")
	if got := f.events(); got != "" {
		t.Errorf("an extension ran while machine.yaml turns them off: %q", got)
	}
	if s := f.extensionsStatus(dir); !s.Extensions.Off || s.Extensions.Commit != "" {
		t.Errorf("status --json with extensions off: %+v", s.Extensions)
	}
	if out := f.expect(0, "--repo", dir, "status"); !strings.Contains(out, "extension off in machine.yaml") {
		t.Errorf("status with extensions off:\n%s", out)
	}
}

// While another run installs or runs the extensions, a run skips them, so it never removes an
// install an extension is running from.
func TestARunSkipsTheExtensionsWhileAnotherRunsThem(t *testing.T) {
	t.Parallel()
	f, dir := tsRepo(t, "record", recorder)
	held, err := lock.Take(extensions.LockFile(state.Open(f.home)))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = held.Release() }()
	if out := f.expect(0, "--repo", dir, "apply"); !strings.Contains(out, "this run skips them") {
		t.Errorf("apply while another run holds the extensions:\n%s", out)
	}
	if got := f.events(); got != "" {
		t.Errorf("an extension ran while another run holds them: %q", got)
	}
	if s := f.extensionsStatus(dir); s.Extensions.Commit != "" {
		t.Errorf("extensions were installed while another run holds them: %+v", s.Extensions)
	}
}

// At a terminal an interrupt stops the extension that runs and the next one never starts. The
// report still goes out, and it and status say which extension was stopped and which never ran.
func TestAnInterruptAtATerminalStopsTheExtensions(t *testing.T) {
	t.Parallel()
	ctx, interrupt := context.WithCancel(t.Context())
	started := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { interrupt() }))
	defer started.Close()
	f, dir := tsRepo(t, "hang", "await fetch(\""+started.URL+"\");\nsetInterval(() => {}, 60_000);\n", "record", recorder)
	h := newHub(t)
	f.write(f.home, ".config/aqt-rig/machine.yaml", "repo: "+filepath.ToSlash(dir)+"\nreport: {url: '"+h.endpoint+"'}\n")
	f.terminal, f.ctx = true, ctx
	f.expect(0, "--repo", dir, "sync")
	f.ctx = nil

	want := "hang sync: stopped by an interrupt\nrecord sync: interrupted before it started"
	var body extensionsJSON
	if err := json.Unmarshal(h.last(t, 1).body, &body); err != nil {
		t.Fatal(err)
	}
	if got := body.failures(); got != want {
		t.Errorf("the report's failed extensions:\n%s\nwant:\n%s", got, want)
	}
	if got := f.extensionsStatus(dir).failures(); got != want {
		t.Errorf("status --json's failed extensions:\n%s\nwant:\n%s", got, want)
	}
	if got := f.events(); got != "" {
		t.Errorf("an extension ran after the interrupt: %q", got)
	}
}

// Without a terminal an interrupt does not reach the extensions: those of an interrupted run run
// as always and see that it did not finish.
func TestWithoutATerminalTheExtensionsOfAnInterruptedRunStillRun(t *testing.T) {
	t.Parallel()
	f, dir := tsRepo(t, "record", recorder)
	ctx, interrupt := context.WithCancel(t.Context())
	interrupt()
	f.ctx = ctx
	f.expect(1, "--repo", dir, "sync")
	if got, want := f.events(), "sync error unfinished\n"; got != want {
		t.Errorf("events.log = %q, want %q", got, want)
	}
}
