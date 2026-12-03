package cli_test

import (
	"context"
	"errors"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"runtime/debug"
	"slices"
	"strings"
	"testing"
	"unicode/utf16"

	"github.com/Aquitano/aqt-rig/internal/cli"
	"github.com/Aquitano/aqt-rig/internal/command"
	"github.com/Aquitano/aqt-rig/internal/config"
	"github.com/Aquitano/aqt-rig/internal/lock"
	"github.com/Aquitano/aqt-rig/internal/state"
	"github.com/Aquitano/aqt-rig/internal/sync"
)

const binary = "/opt/aqt-rig/aqt-rig"

// fakeMachine stands in for systemctl, launchctl or schtasks, whichever this OS uses, and for
// mise. It remembers which jobs are loaded. Homebrew is not installed.
type fakeMachine struct {
	ran    []string
	loaded map[string]bool
	// tools are the answers to `mise ls`, one per call; the last one repeats.
	tools []string
	// home is the folder the programs run from.
	home string
}

func newFakeMachine() *fakeMachine {
	return &fakeMachine{loaded: map[string]bool{}, tools: []string{"{}"}}
}

var jobName = regexp.MustCompile(`[A-Za-z0-9_-]+-sync`)

// mutating are the words of the scheduler commands that load and unload a job.
var loads, unloads = []string{"enable", "bootstrap", "/Create"}, []string{"disable", "bootout", "/Delete"}

func (m *fakeMachine) run(_ context.Context, name string, args ...string) ([]byte, error) {
	m.ran = append(m.ran, strings.Join(append([]string{name}, args...), " "))
	job := jobName.FindString(strings.Join(args, " "))
	switch {
	case name == "mise" && args[0] == "ls":
		answer := m.tools[0]
		if len(m.tools) > 1 {
			m.tools = m.tools[1:]
		}
		return []byte(answer), nil
	case name == "mise":
		return nil, nil
	case name == "brew":
		return nil, &command.Error{Name: name, Args: args, Code: -1, Err: command.ErrNotFound}
	case containsAny(args, loads):
		m.loaded[job] = true
	case containsAny(args, unloads):
		m.loaded[job] = false
	case containsAny(args, []string{"is-active", "print", "/Query"}) && !m.loaded[job]:
		code := map[string]int{"systemctl": 3, "launchctl": 113, "schtasks": 1}[name]
		return nil, &command.Error{Name: name, Args: args, Code: code, Err: errors.New("exit status")}
	}
	return nil, nil
}

func containsAny(args, words []string) bool {
	return slices.ContainsFunc(args, func(arg string) bool { return slices.Contains(words, arg) })
}

// snapshot lists every file and link under root with its content or target, decoding the
// UTF-16 of Task Scheduler definitions. State is left out, since each run records its time.
func snapshot(t *testing.T, root string) map[string]string {
	t.Helper()
	found := map[string]string{}
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || d.Name() == "state.json" {
			return err
		}
		rel, _ := filepath.Rel(root, path)
		if target, err := os.Readlink(path); err == nil {
			found[rel] = "-> " + target
			return nil
		}
		data, err := os.ReadFile(path)
		found[rel] = decode(data)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return found
}

func decode(data []byte) string {
	if len(data) < 2 || data[0] != 0xff || data[1] != 0xfe {
		return string(data)
	}
	units := make([]uint16, 0, len(data)/2)
	for i := 2; i+1 < len(data); i += 2 {
		units = append(units, uint16(data[i])|uint16(data[i+1])<<8)
	}
	return string(utf16.Decode(units))
}

func (f *fixture) expect(want int, args ...string) string {
	f.t.Helper()
	if code := f.run(args...); code != want {
		f.t.Errorf("aqt-rig %s: exit %d, want %d\n%s%s", strings.Join(args, " "), code, want, f.out.String(), f.err.String())
	}
	return f.out.String()
}

func TestInitClonesAppliesAndSchedulesAndASecondInitChangesNothing(t *testing.T) {
	f := setup(t)
	remote := f.withRemote()
	f.machine = newFakeMachine()
	checkout := filepath.Join(f.home, ".dotfiles")

	out := f.expect(0, "init", remote)
	for _, want := range []string{"clone    " + remote + " into " + checkout, "timer    aqt-rig-sync scheduled, every 1h"} {
		if !strings.Contains(out, want) {
			t.Errorf("no %q in:\n%s", want, out)
		}
	}
	if !maps.Equal(f.machine.loaded, map[string]bool{"aqt-rig-sync": true}) {
		t.Errorf("jobs loaded: %v", f.machine.loaded)
	}
	if got, err := config.LoadMachine(f.home); err != nil || got != (config.Machine{Repo: checkout, Profile: "main"}) {
		t.Errorf("machine.yaml: %+v, %v", got, err)
	}
	if info, err := os.Lstat(filepath.Join(f.home, ".gitconfig")); err != nil || !info.Mode().IsRegular() {
		t.Errorf("~/.gitconfig is not the generated file: %v", err)
	}
	var definitions strings.Builder
	for path, text := range snapshot(t, f.home) {
		if strings.Contains(path, "aqt-rig-sync") {
			definitions.WriteString(text)
		}
	}
	for _, want := range []string{binary, f.home, checkout} {
		if !strings.Contains(definitions.String(), want) {
			t.Errorf("the sync job does not run with %s:\n%s", want, definitions.String())
		}
	}

	before := snapshot(t, f.home)
	out = f.expect(0, "init", remote)
	if after := snapshot(t, f.home); !mapsEqual(before, after) {
		t.Errorf("the second init changed files:\nbefore %v\nafter  %v", before, after)
	}
	if !maps.Equal(f.machine.loaded, map[string]bool{"aqt-rig-sync": true}) {
		t.Errorf("jobs loaded after the second init: %v", f.machine.loaded)
	}
	if !strings.Contains(out, checkout+" exists, so nothing is cloned") || !strings.Contains(out, "unchanged") || !strings.Contains(out, "aqt-rig-sync scheduled") {
		t.Errorf("second init:\n%s", out)
	}

	if out := f.expect(0, "status"); !strings.Contains(out, "timer     on\n") {
		t.Errorf("status after init:\n%s", out)
	}
	f.expect(0, "timer", "off")
	if out := f.expect(0, "status"); !strings.Contains(out, "timer     off: aqt-rig timer on\n") {
		t.Errorf("status after timer off:\n%s", out)
	}
}

func TestTimerOffRemovesTheJobAfterTheCheckoutIsGone(t *testing.T) {
	f := setup(t)
	f.machine = newFakeMachine()
	f.expect(0, "--repo", f.repo, "init", "--profile", "main")
	if err := os.RemoveAll(f.repo); err != nil {
		t.Fatal(err)
	}
	if out := f.expect(0, "timer", "off"); !strings.Contains(out, "aqt-rig-sync removed") || f.machine.loaded["aqt-rig-sync"] {
		t.Errorf("timer off printed:\n%s%s\njobs loaded: %v", out, f.err.String(), f.machine.loaded)
	}
}

func mapsEqual(a, b map[string]string) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if w, ok := b[k]; !ok || w != v {
			return false
		}
	}
	return true
}

func TestInitKeepsTheRememberedProfileAndASwitchRemovesOnlyTheOldProfilesLinks(t *testing.T) {
	f := setup(t)
	f.write(f.repo, "work/config.yaml", "link: {~/.workrc: workrc}\n")
	f.write(f.repo, "work/workrc", "work\n")
	f.write(f.repo, "base/mine", "mine\n")
	if err := os.Symlink(filepath.Join(f.repo, "base", "mine"), filepath.Join(f.home, ".mine")); err != nil {
		t.Fatal(err)
	}
	linked := func(name string) bool {
		_, err := os.Lstat(filepath.Join(f.home, name))
		return err == nil
	}

	f.expect(0, "--repo", f.repo, "init", "--profile", "work", "--no-timer")
	f.expect(0, "--repo", f.repo, "init", "--no-timer")
	if got, _ := config.LoadMachine(f.home); got.Profile != "work" || !linked(".workrc") {
		t.Errorf("an init without --profile did not keep work: %+v", got)
	}
	f.expect(0, "--repo", f.repo, "init", "--profile", "main", "--no-timer")
	if linked(".workrc") {
		t.Error("the link only work made is still there")
	}
	if !linked(".gitconfig") || !linked(".mine") {
		t.Error("a link both profiles make, or one aqt-rig did not make, is gone")
	}
}

func TestInitStopsBeforeWritingAnythingWhenItCannot(t *testing.T) {
	f := setup(t)
	if out := f.expect(1, "--repo", filepath.Join(f.home, "missing"), "init"); out != "" || !strings.Contains(f.err.String(), "which has no rig.yaml") {
		t.Errorf("init without a checkout or URL:\n%s%s", out, f.err.String())
	}
	f.expect(1, "--repo", f.repo, "init", "--profile", "nope", "--no-timer")
	if _, err := os.Stat(config.MachineFile(f.home)); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("an unknown profile wrote machine.yaml: %v", err)
	}
}

func TestTheHomeFlagAndTheTimerNameReachTheJobs(t *testing.T) {
	f := setup(t)
	f.machine = newFakeMachine()
	f.env["AQT_RIG_TIMER_NAME"] = "rig-TEST"
	other := t.TempDir()
	f.expect(0, "--home", other, "--repo", f.repo, "timer", "on")
	if !f.machine.loaded["rig-TEST-sync"] {
		t.Errorf("jobs loaded: %v", f.machine.loaded)
	}
	var definitions strings.Builder
	for path, text := range snapshot(t, other) {
		if strings.Contains(path, "rig-TEST-sync") {
			definitions.WriteString(text)
		}
	}
	if !strings.Contains(definitions.String(), "--home") || !strings.Contains(definitions.String(), other) {
		t.Errorf("the sync job does not run with --home %s:\n%s", other, definitions.String())
	}
	f.expect(0, "--home", other, "--repo", f.repo, "apply")
	if _, err := os.Stat(state.Open(other).Dir()); err != nil {
		t.Errorf("apply with --home kept no state there: %v", err)
	}
	if _, err := os.Stat(state.Open(f.home).Dir()); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("apply with --home wrote the state of the other home: %v", err)
	}
}

func TestStatusSaysTheJobIsOutdatedUntilTimerOnSchedulesThisBinary(t *testing.T) {
	f := setup(t)
	f.machine = newFakeMachine()
	f.executable = "/opt/aqt-rig/1.0.0/aqt-rig"
	f.expect(0, "--repo", f.repo, "timer", "on")
	f.executable = binary
	if out := f.expect(0, "--repo", f.repo, "status"); !strings.Contains(out, "timer     outdated: aqt-rig timer on\n") {
		t.Errorf("status after the binary moved:\n%s", out)
	}
	f.expect(0, "--repo", f.repo, "timer", "on")
	if out := f.expect(0, "--repo", f.repo, "status"); !strings.Contains(out, "timer     on\n") {
		t.Errorf("status after timer on:\n%s", out)
	}
}

const lingerHint = "runs only while you are logged in; to run it at boot: sudo loginctl enable-linger tester"

func TestStatusOnLinuxSaysWhenTheJobRunsOnlyWhileYouAreLoggedIn(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("lingering is systemd's")
	}
	f := setup(t)
	f.machine = newFakeMachine()
	f.lingerDir = t.TempDir()
	f.expect(0, "--repo", f.repo, "timer", "on")
	if out := f.expect(0, "--repo", f.repo, "status"); !strings.Contains(out, "timer     on; "+lingerHint+"\n") {
		t.Errorf("status without lingering:\n%s", out)
	}
	if out := f.expect(0, "--repo", f.repo, "status", "--json"); !strings.Contains(out, `"linger": false`) {
		t.Errorf("status --json without lingering:\n%s", out)
	}
	f.write(f.lingerDir, "tester", "")
	if out := f.expect(0, "--repo", f.repo, "status"); !strings.Contains(out, "timer     on\n") {
		t.Errorf("status with lingering:\n%s", out)
	}
}

func TestTimerOnOnLinuxWarnsWhenTheJobRunsOnlyWhileYouAreLoggedIn(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("lingering is systemd's")
	}
	f := setup(t)
	f.machine = newFakeMachine()
	f.lingerDir = t.TempDir()
	if out := f.expect(0, "--repo", f.repo, "timer", "on"); !strings.Contains(out, "timer    "+lingerHint+"\n") {
		t.Errorf("timer on without lingering:\n%s", out)
	}
	f.write(f.lingerDir, "tester", "")
	if out := f.expect(0, "--repo", f.repo, "timer", "on"); strings.Contains(out, "loginctl") {
		t.Errorf("timer on with lingering:\n%s", out)
	}
}

func TestUpgradeRunsThePackageManagersFromTheHomeFlag(t *testing.T) {
	f := setup(t)
	f.machine = newFakeMachine()
	other := t.TempDir()
	f.expect(0, "--home", other, "--repo", f.repo, "upgrade")
	if f.machine.home != other {
		t.Errorf("the package managers ran from %q, want %q", f.machine.home, other)
	}
}

func TestUpgradeFromTheCommandLineShowsInStatus(t *testing.T) {
	f := setup(t)
	f.machine = newFakeMachine()
	tools := func(version string) string {
		return `{"go": [{"version": "` + version + `", "installed": true, "active": true}]}`
	}
	f.machine.tools = []string{tools("1.27.1"), tools("1.27.2")}
	out := f.expect(0, "--repo", f.repo, "upgrade")
	if !strings.Contains(out, "mise     go 1.27.1 to 1.27.2") || !strings.Contains(out, "brew-formulae skipped, brew is not installed") {
		t.Errorf("upgrade:\n%s", out)
	}
	if out := f.expect(0, "--repo", f.repo, "status"); !strings.Contains(out, "upgrade   ok, just now; 1 tool changed; brew-formulae skipped (brew is not installed)\n") {
		t.Errorf("status after upgrade:\n%s", out)
	}
}

func TestVersionSaysWhatTheBuildKnows(t *testing.T) {
	checkout := &debug.BuildInfo{Main: debug.Module{Version: "v0.0.0-20261201162256-7742a1e06e77+dirty"}, Settings: []debug.BuildSetting{
		{Key: "vcs.revision", Value: "7742a1e06e77aaaabbbbccccddddeeeeffff0000"}, {Key: "vcs.time", Value: "2026-12-01T16:22:56Z"}, {Key: "vcs.modified", Value: "true"},
	}}
	tests := []struct {
		build cli.Build
		info  *debug.BuildInfo
		want  string
	}{
		{cli.Build{Version: "1.2.0", Commit: "abc1234", Date: "2026-12-01T10:00:00Z"}, checkout, "1.2.0 (commit abc1234, built 2026-12-01T10:00:00Z)"},
		{cli.Build{}, checkout, "dev (commit 7742a1e06e77 with local changes, committed 2026-12-01T16:22:56Z)"},
		{cli.Build{}, &debug.BuildInfo{Main: debug.Module{Version: "v1.3.0"}}, "1.3.0"},
		{cli.Build{}, nil, "dev"},
	}
	for _, test := range tests {
		if got := cli.Describe(test.build, test.info); got != test.want {
			t.Errorf("%+v: %q, want %q", test.build, got, test.want)
		}
	}
}

func TestInitStillSchedulesWhenAStepFails(t *testing.T) {
	f := setup(t)
	f.machine = newFakeMachine()
	if out := f.expect(1, "--repo", f.repo, "init", "--profile", "work"); !strings.Contains(out, "failed   broken") {
		t.Errorf("init with a failing step:\n%s", out)
	}
	if !f.machine.loaded["aqt-rig-sync"] {
		t.Errorf("a failed step kept the job from being scheduled: %v", f.machine.loaded)
	}
}

func TestInitWithoutATerminalMovesARealFileAsideAndLinks(t *testing.T) {
	f := setup(t)
	f.machine = newFakeMachine()
	f.write(f.repo, "base/config.yaml", `link: {~/.editorconfig: editorconfig}
after-link: [{name: late, check: 'false', run: 'echo after >> "$HOME/log"'}]
`)
	f.write(f.repo, "base/editorconfig", "root = true\n")
	f.write(f.home, ".editorconfig", "mine\n")
	out := f.expect(0, "--repo", f.repo, "init")
	read := func(name string) string {
		data, _ := os.ReadFile(filepath.Join(f.home, name))
		return string(data)
	}
	if _, err := os.Readlink(filepath.Join(f.home, ".editorconfig")); err != nil || read(".editorconfig") != "root = true\n" {
		t.Errorf("~/.editorconfig is not the repo's link: %q, %v", read(".editorconfig"), err)
	}
	if read(".editorconfig.pre-aqt-rig") != "mine\n" || !strings.Contains(out, "moved to ~/.editorconfig.pre-aqt-rig") {
		t.Errorf("~/.editorconfig.pre-aqt-rig reads %q; output:\n%s", read(".editorconfig.pre-aqt-rig"), out)
	}
	if read("log") != "after\n" {
		t.Errorf("the after-link step did not run once: %q", read("log"))
	}
}

func TestNewWritesTheTypeScriptExampleThatInitSetsUpAndNeverWritesOverAFolder(t *testing.T) {
	f := setup(t)
	dir := filepath.Join(f.home, "config")
	gitconfig := filepath.Join(t.TempDir(), "gitconfig")
	if err := os.WriteFile(gitconfig, []byte("[init]\n\tdefaultBranch = trunk\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GIT_CONFIG_GLOBAL", gitconfig)
	gitDir := "GIT_DIR"
	if runtime.GOOS == "windows" {
		gitDir = "git_dir"
	}
	t.Setenv(gitDir, filepath.Join(t.TempDir(), "elsewhere"))

	out := f.expect(0, "new", dir)
	if err := os.Unsetenv(gitDir); err != nil {
		t.Fatal(err)
	}
	next := "next     cd " + dir + "\n" +
		"         aqt-rig apply --dry-run  shows what would change on this machine, and changes nothing\n" +
		"         aqt-rig init             sets this machine up, remembers this repo, and turns the hourly timer on\n" +
		"         the first commit is yours to make, and a remote is optional\n"
	if !strings.HasSuffix(out, next) {
		t.Errorf("new does not say what comes next:\n%s", out)
	}
	written := snapshot(t, dir)
	if _, ok := written[filepath.Join(".rig", "aqt-rig.ts")]; !ok {
		t.Error("new wrote no .rig/aqt-rig.ts for an editor")
	}
	maps.DeleteFunc(written, func(path, _ string) bool {
		return strings.HasPrefix(path, ".git"+string(filepath.Separator)) || strings.HasPrefix(path, ".rig"+string(filepath.Separator))
	})
	example := snapshot(t, filepath.Join("..", "..", "examples", "config-repo-ts"))
	maps.DeleteFunc(example, func(path, _ string) bool { return strings.HasPrefix(path, ".rig"+string(filepath.Separator)) })
	if !mapsEqual(written, example) {
		t.Errorf("new wrote\n%v\nthe example is\n%v", written, example)
	}
	yamlDir := filepath.Join(f.home, "config-yaml")
	f.expect(0, "new", yamlDir, "--config", "yaml")
	written = snapshot(t, yamlDir)
	maps.DeleteFunc(written, func(path, _ string) bool { return strings.HasPrefix(path, ".git"+string(filepath.Separator)) })
	if example := snapshot(t, filepath.Join("..", "..", "examples", "config-repo")); !mapsEqual(written, example) {
		t.Errorf("new --config yaml wrote\n%v\nthe example is\n%v", written, example)
	}
	if branch, err := exec.Command("git", "-C", dir, "symbolic-ref", "--short", "HEAD").Output(); err != nil || strings.TrimSpace(string(branch)) != "main" {
		t.Errorf("branch %q, %v", branch, err)
	}
	if err := exec.Command("git", "-C", dir, "rev-parse", "--verify", "-q", "HEAD").Run(); err == nil {
		t.Error("new made a commit")
	}
	f.dir = dir
	f.expect(0, "apply", "--dry-run")
	f.expect(0, "init", "--no-timer")
	if got, err := config.LoadMachine(f.home); err != nil || got.Repo != dir {
		t.Errorf("init in the new folder remembered %+v, %v", got, err)
	}

	f.expect(1, "new", dir)
	if !strings.Contains(f.err.String(), dir+" is not empty") {
		t.Errorf("a second new:\n%s", f.err.String())
	}
}

func TestNewLeavesNothingBehindWhenGitFails(t *testing.T) {
	f := setup(t)
	dir := filepath.Join(f.home, "config")
	t.Setenv("PATH", t.TempDir())

	f.expect(1, "new", dir)
	if _, err := os.Stat(dir); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("new left %s behind: %v", dir, err)
	}
	if left, _ := filepath.Glob(filepath.Join(f.home, ".aqt-rig-new-*")); len(left) > 0 {
		t.Errorf("new left its build folder behind: %v", left)
	}
}

func TestNewFillsTheEmptyFolderItRunsIn(t *testing.T) {
	f := setup(t)
	dir := filepath.Join(f.home, "config")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Chdir(dir)

	f.expect(0, "new", ".")
	for _, name := range []string{"rig.yaml", ".gitignore", ".git"} {
		if _, err := os.Stat(filepath.Join(dir, name)); err != nil {
			t.Errorf("no %s: %v", name, err)
		}
	}
	if left, _ := filepath.Glob(filepath.Join(f.home, ".aqt-rig-new-*")); len(left) > 0 {
		t.Errorf("new left its build folder behind: %v", left)
	}
}

func TestNewWritesATypeScriptRepoThatAppliesWithoutARuntime(t *testing.T) {
	f := setup(t)
	dir := filepath.Join(f.home, "config")
	f.expect(0, "new", dir, "--config", "ts", "--runtime-install", "never", "--secrets", "none")
	rig, err := os.ReadFile(filepath.Join(dir, "rig.yaml"))
	if err != nil || !strings.Contains(string(rig), "install: never") {
		t.Errorf("rig.yaml: %s %v", rig, err)
	}
	if schema, err := os.ReadFile(filepath.Join(dir, ".env.schema")); err != nil || strings.Contains(string(schema), "@setValuesBulk") {
		t.Errorf(".env.schema: %s %v", schema, err)
	}
	if status, err := config.CheckLock(dir); err != nil || status.State != config.LockFresh {
		t.Errorf("lock file: %v %v", status, err)
	}
	t.Setenv("PATH", t.TempDir())
	out := f.expect(0, "--repo", dir, "apply", "--dry-run")
	if !strings.Contains(out, "~/.editorconfig: would be created") || strings.Contains(out, "build") {
		t.Errorf("apply --dry-run:\n%s", out)
	}
}

// A dry run and diff plan from a stale lock file built in memory and write nothing; a real
// apply writes it, and build --check then agrees with it. They need mise and Node, so they run
// only with AQT_RIG_TEST_NODE=1.
func TestOnlyARealApplyWritesAStaleLockFile(t *testing.T) {
	if os.Getenv("AQT_RIG_TEST_NODE") != "1" {
		t.Skip("set AQT_RIG_TEST_NODE=1 to run rig.ts with Node through mise")
	}
	f := setup(t)
	for _, name := range []string{"SYSTEMROOT", "LOCALAPPDATA", "USERPROFILE", "HOME", "MISE_DATA_DIR", "MISE_CACHE_DIR"} {
		f.env[name] = os.Getenv(name)
	}
	dir := filepath.Join(f.home, "config")
	f.expect(0, "new", dir, "--config", "ts")
	f.writeIn(dir, "base/inputrc", "set editing-mode vi\n")
	f.writeIn(dir, "base/rig.ts", `import { module } from "../.rig/aqt-rig.ts";

export const base = module(import.meta, {
  link: { "~/.editorconfig": "editorconfig", "~/.inputrc": "inputrc" },
});
`)
	committed, err := os.ReadFile(filepath.Join(dir, config.LockFile))
	if err != nil {
		t.Fatal(err)
	}
	stale := "rig.lock.yaml is stale (base/rig.ts changed since it was generated); planned from rig.ts as it is, and the next apply or aqt-rig build writes it"
	for _, args := range [][]string{{"apply", "--dry-run"}, {"diff"}} {
		out := f.expect(0, append([]string{"--repo", dir}, args...)...)
		if !strings.Contains(out, stale) {
			t.Errorf("%s does not say %q:\n%s", args[0], stale, out)
		}
		if now, _ := os.ReadFile(filepath.Join(dir, config.LockFile)); string(now) != string(committed) {
			t.Errorf("%s wrote rig.lock.yaml", args[0])
		}
	}
	if out := f.expect(0, "--repo", dir, "apply", "--dry-run"); !strings.Contains(out, "~/.inputrc: would be created") {
		t.Errorf("the dry run did not plan from rig.ts:\n%s", out)
	}
	f.expect(1, "--repo", dir, "build", "--check")
	f.expect(0, "--repo", dir, "apply")
	if status, err := config.CheckLock(dir); err != nil || status.State != config.LockFresh {
		t.Errorf("lock file after apply: %v %v", status, err)
	}
	f.expect(0, "--repo", dir, "build", "--check")
	f.expect(0, "--repo", dir, "--home", filepath.Join(f.home, "not-there"), "build")
}

func (f *fixture) writeIn(dir, path, text string) {
	f.t.Helper()
	if err := os.WriteFile(filepath.Join(dir, filepath.FromSlash(path)), []byte(text), 0o600); err != nil {
		f.t.Fatal(err)
	}
}

// A TypeScript repo from new is valid and its lock file is what rig.ts builds; init on it with
// a stale lock file builds it and sets the machine up. They need mise and Node, so they run
// only with AQT_RIG_TEST_NODE=1.
func TestATypeScriptRepoFromNewValidatesAndInitialises(t *testing.T) {
	if os.Getenv("AQT_RIG_TEST_NODE") != "1" {
		t.Skip("set AQT_RIG_TEST_NODE=1 to run rig.ts with Node through mise")
	}
	f := setup(t)
	mise, err := exec.LookPath("mise")
	if err != nil {
		t.Skip("mise is not on PATH")
	}
	f.env["PATH"] = filepath.Dir(mise)
	// Without LOCALAPPDATA the mise shims are off the tool path, so validate does not reach a
	// varlock shim that has no version for a temporary folder.
	for _, name := range []string{"SYSTEMROOT", "USERPROFILE", "HOME", "MISE_DATA_DIR", "MISE_CACHE_DIR"} {
		f.env[name] = os.Getenv(name)
	}
	dir := filepath.Join(f.home, "config")
	f.expect(0, "new", dir, "--config", "ts", "--secrets", "none")
	f.expect(0, "--repo", dir, "validate")
	f.expect(0, "--repo", dir, "build", "--check")

	f.writeIn(dir, "base/rig.ts", "// edited\n"+mustRead(t, filepath.Join(dir, "base", "rig.ts")))
	out := f.expect(0, "--repo", dir, "init", "--no-timer")
	if !strings.Contains(out, "rig.lock.yaml was stale") || !strings.Contains(out, "this machine is set up") {
		t.Errorf("init:\n%s", out)
	}
	if status, err := config.CheckLock(dir); err != nil || status.State != config.LockFresh {
		t.Errorf("lock file after init: %v %v", status, err)
	}
	if _, err := os.Lstat(filepath.Join(f.home, ".editorconfig")); err != nil {
		t.Errorf("init made no link: %v", err)
	}
}

// With lock: local, build --check checks what rig.ts builds, and sync builds the lock file it
// needs when Node is installed and holds back with the reason when it is not. It needs mise and
// Node, so it runs only with AQT_RIG_TEST_NODE=1; install: never keeps mise from installing.
func TestSyncBuildsALocalLockFileOrHoldsBackWithTheReason(t *testing.T) {
	if os.Getenv("AQT_RIG_TEST_NODE") != "1" {
		t.Skip("set AQT_RIG_TEST_NODE=1 to run rig.ts with Node through mise")
	}
	f := setup(t)
	for _, name := range []string{"SYSTEMROOT", "LOCALAPPDATA", "USERPROFILE", "HOME", "MISE_DATA_DIR", "MISE_CACHE_DIR"} {
		f.env[name] = os.Getenv(name)
	}
	dir := filepath.Join(f.home, "config")
	f.expect(0, "new", dir, "--config", "ts", "--lock", "local", "--runtime-install", "never", "--secrets", "none")
	out := f.expect(0, "--repo", dir, "build", "--check")
	if !strings.Contains(out, "rig.ts builds here without problems; lock: local commits no rig.lock.yaml to compare with") {
		t.Errorf("build --check:\n%s", out)
	}
	if _, err := os.Stat(filepath.Join(dir, filepath.FromSlash(config.LocalLockFile))); err == nil {
		t.Error("build --check wrote the lock file")
	}
	gitconfig := filepath.Join(t.TempDir(), "gitconfig")
	f.write(filepath.Dir(gitconfig), "gitconfig", "[user]\n name = t\n email = t@example.test\n[core]\n autocrlf = false\n")
	t.Setenv("GIT_CONFIG_GLOBAL", gitconfig)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	commit := func(message string) {
		f.git(dir, "add", "-A")
		f.git(dir, "commit", "-qm", message)
	}
	commit("feat: config in TypeScript, built on each machine")

	out = f.expect(0, "--repo", dir, "sync")
	if !strings.Contains(out, "built    .rig/rig.lock.yaml from rig.ts") || !strings.Contains(out, "done     ok") {
		t.Errorf("sync:\n%s", out)
	}
	if status, err := config.CheckLock(dir); err != nil || status.State != config.LockFresh {
		t.Errorf("the local lock file after sync: %v %v", status, err)
	}
	if _, err := os.Lstat(filepath.Join(f.home, ".editorconfig")); err != nil {
		t.Errorf("sync applied nothing: %v", err)
	}

	// status chooses the profile before it reads anything, which a stale lock file would stop
	// on a machine that remembers none; init remembers one.
	system, _ := config.CurrentOS()
	f.write(f.home, ".config/aqt-rig/machine.yaml", "repo: "+filepath.ToSlash(dir)+"\nprofile: "+map[config.OS]string{config.Linux: "lin", config.Mac: "mac", config.Windows: "win"}[system]+"\n")
	f.writeIn(dir, "rig.yaml", strings.Replace(mustRead(t, filepath.Join(dir, "rig.yaml")), "use: node@26.14.0", "use: node@26.0.1", 1))
	commit("chore: a runtime this machine does not have")
	f.expect(0, "--repo", dir, "sync")
	want := "aqt-rig: .rig/rig.lock.yaml is stale and could not be built here: node@26.0.1 is not installed; run mise install node@26.0.1, or set runtime: install: auto in rig.yaml\n"
	if out := f.expect(0, "--repo", dir, "status", "--brief"); out != want {
		t.Errorf("status --brief = %q, want %q", out, want)
	}
}

func mustRead(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// A run that writes takes the run lock before it builds a stale lock file, so it never changes
// the lock file under a running sync.
func TestARunThatWritesTakesTheRunLockBeforeItBuilds(t *testing.T) {
	f := setup(t)
	dir := filepath.Join(f.home, "config")
	f.expect(0, "new", dir, "--config", "ts")
	f.writeIn(dir, "base/rig.ts", "// edited\n"+mustRead(t, filepath.Join(dir, "base", "rig.ts")))
	before := mustRead(t, filepath.Join(dir, config.LockFile))
	held, err := lock.Take(sync.LockFile(state.Open(f.home)))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = held.Release() }()
	for _, args := range [][]string{{"apply"}, {"init", "--no-timer"}, {"build"}} {
		f.err.Reset()
		f.expect(1, append([]string{"--repo", dir}, args...)...)
		if !strings.Contains(f.err.String(), "another aqt-rig run is in progress") {
			t.Errorf("%s while a sync runs:\n%s", args[0], f.err.String())
		}
	}
	if mustRead(t, filepath.Join(dir, config.LockFile)) != before {
		t.Error("a run that waited for the lock built rig.lock.yaml")
	}
}
