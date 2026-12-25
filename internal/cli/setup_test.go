package cli_test

import (
	"context"
	"errors"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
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
	"github.com/Aquitano/aqt-rig/internal/rigtest"
	"github.com/Aquitano/aqt-rig/internal/skills"
	"github.com/Aquitano/aqt-rig/internal/state"
	"github.com/Aquitano/aqt-rig/internal/sync"
	rigskill "github.com/Aquitano/aqt-rig/skills"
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
	// noScheduler leaves the scheduler's program off the tool path, as in a container.
	noScheduler bool
	// versions are what binaries of aqt-rig print for --version.
	versions map[string]string
	// asked runs while a binary says its version.
	asked func()
	// rigs are the folders of the aqt-rig releases mise installed, below rigRoot, and refuse makes
	// mise fail to install another. fake is what an installed one says it is, when it lies.
	rigs    []string
	rigRoot string
	refuse  bool
	fake    string
	// active is the aqt-rig release mise runs, and useFails makes mise use fail after it saved it.
	active   string
	useFails bool
	// command is the ExecStart systemctl show gives.
	command string
}

func newFakeMachine() *fakeMachine {
	return &fakeMachine{loaded: map[string]bool{}, tools: []string{"{}"}}
}

var jobName = regexp.MustCompile(`[A-Za-z0-9_-]+-sync(-[0-9a-f]{16})?`)

// mutating are the words of the scheduler commands that load and unload a job.
var loads, unloads = []string{"enable", "bootstrap", "/Create"}, []string{"disable", "bootout", "/Delete"}

func (m *fakeMachine) run(_ context.Context, name string, args ...string) ([]byte, error) {
	m.ran = append(m.ran, strings.Join(append([]string{name}, args...), " "))
	job := jobName.FindString(strings.Join(args, " "))
	switch {
	case slices.Equal(args, []string{"--version"}) && m.versions[name] != "":
		if m.asked != nil {
			m.asked()
		}
		return []byte(m.versions[name]), nil
	case name == "mise" && slices.ContainsFunc(args, func(arg string) bool { return strings.HasPrefix(arg, rigTool) }):
		return m.miseRig(args)
	case name == "systemctl" && slices.Contains(args, "show"):
		return []byte(m.command), nil
	case name == "mise" && args[0] == "ls":
		answer := m.tools[0]
		if len(m.tools) > 1 {
			m.tools = m.tools[1:]
		}
		return []byte(answer), nil
	case name == "mise" && args[0] == "outdated":
		return []byte("{}"), nil
	case name == "mise":
		return nil, nil
	case name == "brew" || m.noScheduler && slices.Contains([]string{"systemctl", "launchctl", "schtasks"}, name):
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
	t.Parallel()
	f := setup(t)
	remote := f.withRemote()
	f.machine = newFakeMachine()
	checkout := filepath.Join(f.home, ".dotfiles")

	out := f.expect(0, "init", remote)
	for _, want := range []string{"clone    " + remote + " into " + checkout, "timer    aqt-rig-sync scheduled, every 1h\n", "timer    syncs every 1h, no scheduled upgrades; set upgrade: in rig.yaml to add them\n"} {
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
	if after := snapshot(t, f.home); !maps.Equal(before, after) {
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
	if out := f.expect(0, "status"); !strings.Contains(out, "timer     off: aqt-rig timer on --repo "+printed(checkout)+"\n") {
		t.Errorf("status after timer off:\n%s", out)
	}
}

func TestInitSaysWhatTheTimerUpgradesRightAfterItSchedulesIt(t *testing.T) {
	t.Parallel()
	f := setup(t)
	f.machine = newFakeMachine()
	f.write(f.repo, "rig.yaml", "upgrade: {every: daily, managers: [mise, brew-formulae]}\n")
	want := "timer    aqt-rig-sync scheduled, every 1h\ntimer    syncs every 1h and upgrades mise and Homebrew formulae daily\n"
	if out := f.expect(0, "--repo", f.repo, "init"); !strings.Contains(out, want) {
		t.Errorf("init does not say %q:\n%s", want, out)
	}
}

func TestTimerOnStopsAtARollbackHold(t *testing.T) {
	t.Parallel()
	f := setup(t)
	f.machine = newFakeMachine()
	store := state.Open(f.home)
	if err := os.MkdirAll(store.Dir(), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(store.Dir(), "rollback.json"), []byte(`{"version":1}`), 0o600); err != nil {
		t.Fatal(err)
	}
	f.expect(3, "--repo", f.repo, "timer", "on")
	if len(f.machine.ran) != 0 {
		t.Errorf("timer scheduler ran while rollback was held: %v", f.machine.ran)
	}
}

func TestTimerOffRemovesTheJobAfterTheCheckoutIsGone(t *testing.T) {
	t.Parallel()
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

func TestInitKeepsTheRememberedProfileAndASwitchRemovesOnlyTheOldProfilesLinks(t *testing.T) {
	t.Parallel()
	f := setup(t)
	f.setModule(rigtest.Module{Dir: "work", Link: rigtest.Paths{{"~/.workrc", "workrc"}}})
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
	t.Parallel()
	f := setup(t)
	if out := f.expect(1, "--repo", filepath.Join(f.home, "missing"), "init"); out != "" || !strings.Contains(f.err.String(), "which has no rig.yaml") {
		t.Errorf("init without a checkout or URL:\n%s%s", out, f.err.String())
	}
	f.expect(1, "--repo", f.repo, "init", "--profile", "nope", "--no-timer")
	if _, err := os.Stat(config.MachineFile(f.home)); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("an unknown profile wrote machine.yaml: %v", err)
	}
}

func TestTheHomeFlagAndTheTimerNameReachAJobOfThatHomesOwn(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "linux" {
		t.Skip("systemd has no timer for another home")
	}
	f := setup(t)
	f.machine = newFakeMachine()
	f.env["AQT_RIG_TIMER_NAME"] = "rig-TEST"
	other := t.TempDir()
	f.expect(0, "--repo", f.repo, "timer", "on")
	if out := f.expect(0, "--home", other, "--repo", f.repo, "status"); !strings.Contains(out, "timer     off: aqt-rig timer on --repo "+printed(f.repo)+" --home "+printed(other)+"\n") {
		t.Errorf("status of the other home before timer on:\n%s", out)
	}
	if out := f.expect(0, "--home", other, "--repo", f.repo, "timer", "on"); strings.Contains(out, "until you log out") != (runtime.GOOS == "darwin") {
		t.Errorf("timer on for the other home:\n%s", out)
	}
	var job string
	for name, loaded := range f.machine.loaded {
		if loaded && strings.HasPrefix(name, "rig-TEST-sync-") {
			job = name
		}
	}
	if job == "" || !f.machine.loaded["rig-TEST-sync"] {
		t.Fatalf("jobs loaded: %v", f.machine.loaded)
	}
	var definitions strings.Builder
	for path, text := range snapshot(t, other) {
		if strings.Contains(path, job) {
			definitions.WriteString(text)
		}
	}
	if !strings.Contains(definitions.String(), "--home") || !strings.Contains(definitions.String(), other) {
		t.Errorf("the sync job does not run with --home %s:\n%s", other, definitions.String())
	}
	if out := f.expect(0, "--home", other, "--repo", f.repo, "status"); !strings.Contains(out, "timer     on\n") {
		t.Errorf("status of the other home:\n%s", out)
	}
	if out := f.expect(0, "--home", other, "timer", "off"); !strings.Contains(out, job+" removed") || f.machine.loaded[job] || !f.machine.loaded["rig-TEST-sync"] {
		t.Errorf("timer off for the other home:\n%s\njobs loaded: %v", out, f.machine.loaded)
	}
}

func TestOnLinuxAnotherHomeGetsNoTimer(t *testing.T) {
	t.Parallel()
	if runtime.GOOS != "linux" {
		t.Skip("systemd loads user units only from the user's own home")
	}
	f := setup(t)
	f.machine = newFakeMachine()
	f.lingerDir = t.TempDir()
	other := t.TempDir()
	f.write(state.Open(other).Dir(), "timer/job-id", "0123456789abcdef\n")
	f.expect(2, "--home", other, "--repo", filepath.Join(other, "missing"), "timer", "on")
	if out := f.expect(0, "--home", other, "--repo", f.repo, "status"); !strings.Contains(out, "timer     off: systemd runs no timer for a home that is not your own\n") || strings.Contains(out, "loginctl") || len(f.machine.ran) > 0 {
		t.Errorf("status of the other home:\n%s", out)
	}
	f.expect(2, "--home", other, "--repo", f.repo, "init")
	if !strings.Contains(f.err.String(), "--no-timer") || slices.Contains(slices.Collect(maps.Values(f.machine.loaded)), true) {
		t.Errorf("init with another home:\n%s\njobs loaded: %v", f.err.String(), f.machine.loaded)
	}
	if _, err := os.Stat(config.MachineFile(other)); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a refused init wrote machine.yaml: %v", err)
	}
	f.expect(0, "--home", other, "--repo", f.repo, "init", "--no-timer")
}

func TestARealApplyForAnotherHomeWarnsThatStepsRunOnThisMachine(t *testing.T) {
	t.Parallel()
	f := setup(t)
	other := t.TempDir()
	const warning = "--home only changes HOME"
	if out := f.expect(0, "--home", other, "--repo", f.repo, "apply", "--dry-run"); strings.Contains(out, warning) {
		t.Errorf("a dry run warned:\n%s", out)
	}
	if out := f.expect(0, "--repo", f.repo, "apply"); strings.Contains(out, warning) {
		t.Errorf("an apply for the own home warned:\n%s", out)
	}
	if out := f.expect(0, "--home", other, "--repo", f.repo, "apply"); strings.Count(out, warning) != 1 {
		t.Errorf("an apply for another home did not warn once:\n%s", out)
	} else if strings.Contains(out, "USERPROFILE") != (runtime.GOOS == "windows") {
		t.Errorf("USERPROFILE in --home warning on %s:\n%s", runtime.GOOS, out)
	}
	if _, err := os.Stat(state.Open(other).Dir()); err != nil {
		t.Errorf("apply with --home kept no state there: %v", err)
	}
}

// Typed in another checkout, a bare timer on would schedule that one instead.
func TestStatusAdvisesTimerOnForTheRepoItShows(t *testing.T) {
	t.Parallel()
	f := setup(t)
	f.machine = newFakeMachine()
	f.dir = t.TempDir()
	rigtest.Write(t, f.dir, f.config)
	if out := f.expect(0, "--repo", f.repo, "status"); !strings.Contains(out, "timer     off: aqt-rig timer on --repo "+printed(f.repo)+"\n") {
		t.Errorf("status of another checkout:\n%s", out)
	}
}

func TestStatusSaysTheJobIsOutdatedUntilTimerOnSchedulesThisBinary(t *testing.T) {
	t.Parallel()
	f := setup(t)
	f.machine = newFakeMachine()
	f.executable = "/opt/aqt-rig/1.0.0/aqt-rig"
	f.expect(0, "--repo", f.repo, "timer", "on")
	f.executable = binary
	if out := f.expect(0, "--repo", f.repo, "status"); !strings.Contains(out, "timer     outdated: aqt-rig timer on --repo "+printed(f.repo)+"\n") {
		t.Errorf("status after the binary moved:\n%s", out)
	}
	f.expect(0, "--repo", f.repo, "timer", "on")
	if out := f.expect(0, "--repo", f.repo, "status"); !strings.Contains(out, "timer     on\n") {
		t.Errorf("status after timer on:\n%s", out)
	}
}

// After an upgrade, a sync or apply typed by hand moves the job to the new release. A dry run only
// says so, and the timer's own sync, an older release, a dev build and a release the pin refuses
// leave the job outdated.
func TestARunByHandMovesTheTimerToANewerRelease(t *testing.T) {
	t.Parallel()
	f := setup(t)
	remote := f.withRemote()
	f.machine = newFakeMachine()
	old := filepath.Join(t.TempDir(), "0.8.0", "aqt-rig")
	f.write(filepath.Dir(old), "aqt-rig", "")
	f.machine.versions = map[string]string{old: "aqt-rig version 0.8.0 (commit c7a43c18917b)\n"}
	f.executable, f.version = old, "0.8.0"
	f.expect(0, "--repo", f.repo, "timer", "on")
	f.executable = binary
	outdated := "timer     outdated: aqt-rig timer on --repo " + printed(f.repo) + "\n"
	for _, run := range []struct {
		version string
		args    []string
	}{
		{"0.7.0", []string{"apply"}},
		{"dev", []string{"apply"}},
		{"0.9.0", []string{"sync", "--scheduled"}},
		{"0.9.0", []string{"apply", "--dry-run"}},
	} {
		f.version = run.version
		out := f.expect(0, append([]string{"--repo", f.repo}, run.args...)...)
		dryRun := run.args[len(run.args)-1] == "--dry-run"
		if strings.Contains(out, "timer    would move aqt-rig-sync from release 0.8.0 to 0.9.0\n") != dryRun || strings.Contains(out, "timer    moved") {
			t.Errorf("%s %v:\n%s", run.version, run.args, out)
		}
		if out := f.expect(0, "--repo", f.repo, "status"); !strings.Contains(out, outdated) {
			t.Errorf("status after %s %v:\n%s", run.version, run.args, out)
		}
	}
	other := filepath.Join(t.TempDir(), "other")
	f.git(f.repo, "clone", "-q", remote, other)
	f.write(other, "rig.yaml", "rig: 0.8.0\n")
	f.git(other, "commit", "-qam", "pin 0.8.0")
	f.git(other, "push", "-q")
	if out := f.expect(3, "--repo", f.repo, "sync"); strings.Contains(out, "timer    moved") {
		t.Errorf("sync by hand that the incoming pin holds back:\n%s", out)
	}
	f.git(f.repo, "merge", "-q", "--ff-only", "origin/main")
	if out := f.expect(3, "--repo", f.repo, "sync"); strings.Contains(out, "timer    moved") {
		t.Errorf("sync by hand on a release the pin refuses:\n%s", out)
	}
	f.write(f.repo, "rig.yaml", "rig: \">=0.9.0\"\n")
	f.git(f.repo, "commit", "-qam", "pin 0.9.0 or later")
	f.git(f.repo, "push", "-q")
	for _, command := range []string{"sync", "apply"} {
		if out := f.expect(0, "--repo", f.repo, command); command == "sync" != strings.Contains(out, "timer    moved aqt-rig-sync from release 0.8.0 to 0.9.0\n") {
			t.Errorf("%s by hand:\n%s", command, out)
		}
		if out := f.expect(0, "--repo", f.repo, "status"); !strings.Contains(out, "timer     on\n") {
			t.Errorf("status after %s by hand:\n%s", command, out)
		}
	}
}

// A job whose binary is gone cannot run at all, so a run by hand moves it without asking that
// binary for its release.
func TestARunByHandMovesATimerWhoseBinaryIsGone(t *testing.T) {
	t.Parallel()
	f := setup(t)
	f.committed()
	f.machine = newFakeMachine()
	gone := filepath.Join(t.TempDir(), "0.8.0", "aqt-rig")
	f.executable, f.version = gone, "0.8.0"
	f.expect(0, "--repo", f.repo, "timer", "on")
	f.executable, f.version = binary, "0.9.0"
	if out := f.expect(0, "--repo", f.repo, "apply"); !strings.Contains(out, "timer    moved aqt-rig-sync from "+gone+", which is gone, to release 0.9.0\n") {
		t.Errorf("apply by hand:\n%s", out)
	}
	if out := f.expect(0, "--repo", f.repo, "status"); !strings.Contains(out, "timer     on\n") {
		t.Errorf("status:\n%s", out)
	}
	for _, ran := range f.machine.ran {
		if strings.HasPrefix(ran, gone) {
			t.Errorf("ran %s", ran)
		}
	}
}

const lingerHint = "runs only while you are logged in; to run it at boot: sudo loginctl enable-linger tester"

func TestStatusOnLinuxSaysWhenTheJobRunsOnlyWhileYouAreLoggedIn(t *testing.T) {
	t.Parallel()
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
	t.Parallel()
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
	t.Parallel()
	f := setup(t)
	f.machine = newFakeMachine()
	other := t.TempDir()
	f.expect(0, "--home", other, "--repo", f.repo, "upgrade")
	if f.machine.home != other {
		t.Errorf("the package managers ran from %q, want %q", f.machine.home, other)
	}
}

func TestUpgradeFromTheCommandLineShowsInStatus(t *testing.T) {
	t.Parallel()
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

// managers: [] is how a repo upgrades nothing, also when someone runs upgrade.
func TestUpgradeWithAnEmptyListOfManagersUpgradesNothing(t *testing.T) {
	t.Parallel()
	f := setup(t)
	f.machine = newFakeMachine()
	f.write(f.repo, "rig.yaml", "upgrade: {managers: []}\n")
	out := f.expect(0, "--repo", f.repo, "upgrade")
	if !strings.Contains(out, "upgrade  upgrade.managers is empty; nothing to upgrade\n") || len(f.machine.ran) > 0 {
		t.Errorf("upgrade ran %v:\n%s", f.machine.ran, out)
	}
	if out := f.expect(0, "--repo", f.repo, "status"); !strings.Contains(out, "upgrade   never ran here\n") {
		t.Errorf("status after upgrade:\n%s", out)
	}
}

func TestVersionSaysWhatTheBuildKnows(t *testing.T) {
	t.Parallel()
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
	t.Parallel()
	f := setup(t)
	f.machine = newFakeMachine()
	if out := f.expect(1, "--repo", f.repo, "init", "--profile", "work"); !strings.Contains(out, "failed   broken") {
		t.Errorf("init with a failing step:\n%s", out)
	}
	if !f.machine.loaded["aqt-rig-sync"] {
		t.Errorf("a failed step kept the job from being scheduled: %v", f.machine.loaded)
	}
}

// init decides what is in the way as apply does: without a terminal it keeps it, at a terminal it
// asks the one question, and --replace-in-the-way replaces it without asking, as a yes would.
func TestInitAsksAboutWhatIsInTheWayAndTheFlagReplacesIt(t *testing.T) {
	t.Parallel()
	f := setup(t)
	f.machine = newFakeMachine()
	f.setModule(rigtest.Module{Dir: "base", Link: rigtest.Paths{{"~/.editorconfig", "editorconfig"}}})
	f.write(f.repo, "base/editorconfig", "root = true\n")
	f.write(f.home, ".editorconfig", "mine\n")
	read := func(name string) string {
		data, _ := os.ReadFile(filepath.Join(f.home, name))
		return string(data)
	}
	linked := func(name string) bool {
		_, err := os.Readlink(filepath.Join(f.home, name))
		return err == nil
	}

	out := f.expect(0, "--repo", f.repo, "init")
	if linked(".editorconfig") || read(".editorconfig") != "mine\n" || !strings.HasSuffix(out, "done     this machine is set up, except what is in the way: ~/.editorconfig\n") {
		t.Errorf("init without a terminal replaced ~/.editorconfig (%q) or did not say it kept it:\n%s", read(".editorconfig"), out)
	}

	answers := &setupAnswers{}
	f.configure = func(sys *cli.System) { sys.Prompter = answers }
	f.terminal = true
	out = f.expect(0, "--repo", f.repo, "init", "--install-tools=never")
	if len(answers.questions) != 1 || !strings.Contains(answers.questions[0], "~/.editorconfig (a real file)") {
		t.Errorf("questions %q, want one that names ~/.editorconfig", answers.questions)
	}
	if !linked(".editorconfig") || read(".editorconfig.pre-aqt-rig") != "mine\n" || !strings.Contains(out, "moved to ~/.editorconfig.pre-aqt-rig") {
		t.Errorf("a yes did not move ~/.editorconfig aside (%q):\n%s", read(".editorconfig.pre-aqt-rig"), out)
	}

	f.configure, f.terminal = nil, false
	f.setModule(rigtest.Module{Dir: "base", Link: rigtest.Paths{{"~/.editorconfig", "editorconfig"}, {"~/.toolrc", "editorconfig"}}})
	f.write(f.home, ".toolrc", "mine too\n")
	out = f.expect(0, "--repo", f.repo, "init", "--replace-in-the-way")
	if !linked(".toolrc") || read(".toolrc.pre-aqt-rig") != "mine too\n" || !strings.HasSuffix(out, "done     this machine is set up\n") {
		t.Errorf("--replace-in-the-way did not move ~/.toolrc aside (%q):\n%s", read(".toolrc.pre-aqt-rig"), out)
	}
}

func TestNewWritesTheExampleThatInitSetsUpAndNeverWritesOverAFolder(t *testing.T) {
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

	out := f.expect(0, "new", dir, "--values")
	if err := os.Unsetenv(gitDir); err != nil {
		t.Fatal(err)
	}
	next := "next     aqt-rig apply --dry-run --repo " + printed(dir) + "  shows what would change on this machine, and changes nothing\n" +
		"         aqt-rig init --repo " + printed(dir) + "             sets this machine up, remembers this repo, and turns the hourly timer on\n"
	if runtime.GOOS == "windows" {
		next += "         these commands are for PowerShell\n"
	}
	next += "         the first commit is yours to make, and a remote is optional\n"
	if !strings.Contains(out, next) {
		t.Errorf("new does not say what comes next:\n%s", out)
	}
	if !strings.Contains(out, "\neditor   types that follow your files need TypeScript ") {
		t.Errorf("new does not say what the editor needs:\n%s", out)
	}
	_, agent, _ := strings.Cut(out, "\nagent ")
	for _, command := range []string{"aqt-rig skill print", "aqt-rig skill install --global", "`aqt-rig --repo " + printed(dir) + " module list`"} {
		if !strings.Contains(agent, command) {
			t.Errorf("new does not end with %s for a coding agent:\n%s", command, out)
		}
	}
	if strings.Contains(agent, "in PowerShell") != (runtime.GOOS == "windows") {
		t.Errorf("the agent's prompt names PowerShell only on Windows, whose paths it is written for:\n%s", out)
	}
	written := snapshot(t, dir)
	if _, ok := written[filepath.Join(".rig", "aqt-rig.ts")]; !ok {
		t.Error("new wrote no .rig/aqt-rig.ts for an editor")
	}
	maps.DeleteFunc(written, func(path, _ string) bool {
		return strings.HasPrefix(path, ".git"+string(filepath.Separator)) || strings.HasPrefix(path, ".rig"+string(filepath.Separator))
	})
	example := snapshot(t, filepath.Join("..", "..", "examples", "config-repo"))
	maps.DeleteFunc(example, func(path, _ string) bool { return strings.HasPrefix(path, ".rig"+string(filepath.Separator)) })
	example["rig.yaml"] += "rig: \"1.2.3\"\n"
	manifest := filepath.Join("lib", "modules.json")
	example[manifest] = strings.Replace(example[manifest], `"version": "dev"`, `"version": "1.2.3"`, 1)
	files, err := rigskill.Files()
	if err != nil {
		t.Fatal(err)
	}
	for _, file := range files {
		data := file.Data
		if file.Name == rigskill.Main {
			data = skills.Render(data, "1.2.3")
		}
		example[filepath.Join("common", "agents", "skills", "aqt-rig", file.Name)] = string(data)
	}
	if !maps.Equal(written, example) {
		t.Errorf("new wrote\n%v\nthe example is\n%v", written, example)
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

func TestNewWritesARepoThatAppliesWithoutARuntime(t *testing.T) {
	f := setup(t)
	dir := filepath.Join(f.home, "config")
	f.expect(0, "new", dir, "--values")
	if schema, err := os.ReadFile(filepath.Join(dir, ".env.schema")); err != nil || strings.Contains(string(schema), "@setValuesBulk") {
		t.Errorf(".env.schema: %s %v", schema, err)
	}
	t.Setenv("PATH", t.TempDir())
	out := f.expect(0, "--repo", dir, "apply", "--dry-run")
	if !strings.Contains(out, "~/.editorconfig: would be created") {
		t.Errorf("apply --dry-run:\n%s", out)
	}
}

// apply, a dry run and diff run rig.ts as it is, so an edit needs no build first.
func TestApplyUsesAnEditOfRigTSWithoutABuild(t *testing.T) {
	t.Parallel()
	f := setup(t)
	dir := filepath.Join(f.home, "config")
	f.expect(0, "new", dir)
	f.writeIn(dir, "base/inputrc", "set editing-mode vi\n")
	editorconfig := `m.link("~/.editorconfig", "base/editorconfig");`
	f.writeIn(dir, "modules/base.ts", strings.Replace(mustRead(t, filepath.Join(dir, "modules", "base.ts")), editorconfig, editorconfig+`
  m.link("~/.inputrc", "base/inputrc");`, 1))
	if out := f.expect(0, "--repo", dir, "apply", "--dry-run"); !strings.Contains(out, "~/.inputrc: would be created") {
		t.Errorf("the dry run did not plan from rig.ts:\n%s", out)
	}
	f.expect(0, "--repo", dir, "diff")
	f.expect(0, "--repo", dir, "apply")
	if _, err := os.Lstat(filepath.Join(f.home, ".inputrc")); err != nil {
		t.Errorf("apply did not use the edit: %v", err)
	}
	f.expect(0, "--repo", dir, "--home", filepath.Join(f.home, "not-there"), "validate")
}

func (f *fixture) writeIn(dir, path, text string) {
	f.t.Helper()
	if err := os.WriteFile(filepath.Join(dir, filepath.FromSlash(path)), []byte(text), 0o600); err != nil {
		f.t.Fatal(err)
	}
}

// A repo from new builds and is valid; init on it after an edit runs rig.ts as it is and sets the
// machine up, with no runtime on PATH.
func TestARepoFromNewValidatesAndInitialises(t *testing.T) {
	t.Parallel()
	f := setup(t)
	f.env["PATH"] = t.TempDir()
	dir := filepath.Join(f.home, "config")
	f.expect(0, "new", dir)
	f.expect(0, "--repo", dir, "validate")

	f.writeIn(dir, "modules/base.ts", "// edited\n"+mustRead(t, filepath.Join(dir, "modules", "base.ts")))
	out := f.expect(0, "--repo", dir, "init", "--no-timer")
	if !strings.Contains(out, "this machine is set up") || strings.Contains(out, "module list") {
		t.Errorf("init:\n%s", out)
	}
	if _, err := os.Lstat(filepath.Join(f.home, ".editorconfig")); err != nil {
		t.Errorf("init made no link: %v", err)
	}
}

// Sync runs rig.ts and applies, or records why rig.ts does not build.
func TestSyncRunsRigTSOrRecordsWhyItDoesNotBuild(t *testing.T) {
	t.Parallel()
	f := setup(t)
	dir := filepath.Join(f.home, "config")
	f.expect(0, "new", dir)
	commit := func(message string) {
		f.git(dir, "add", "-A")
		f.git(dir, "commit", "-qm", message)
	}
	commit("feat: config in TypeScript, built on each machine")

	out := f.expect(0, "--repo", dir, "sync")
	if !strings.Contains(out, "done     ok") {
		t.Errorf("sync:\n%s", out)
	}
	if _, err := os.Lstat(filepath.Join(f.home, ".editorconfig")); err != nil {
		t.Errorf("sync applied nothing: %v", err)
	}

	// status chooses the profile before it reads anything, which a rig.ts that does not build
	// would stop on a machine that remembers none; init remembers one.
	system, _ := config.CurrentOS()
	f.write(f.home, ".config/aqt-rig/machine.yaml", "repo: "+filepath.ToSlash(dir)+"\nprofile: "+map[config.OS]string{config.Linux: "lin", config.Mac: "mac", config.Windows: "win"}[system]+"\n")
	f.writeIn(dir, "rig.ts", "throw new Error(\"not yet\");\n"+mustRead(t, filepath.Join(dir, "rig.ts")))
	commit("feat: a rig.ts that fails")
	f.expect(1, "--repo", dir, "sync")
	if s := f.status("--repo", dir).Sync; s.State != state.SyncError || s.Reason == nil || s.Reason.Code != state.ReasonConfigInvalid || !strings.Contains(s.Reason.Message, "Error: not yet at rig.ts:1:7") {
		t.Errorf("status --json after a rig.ts that does not build: sync %+v", s)
	}
}

// printed is a path with no quote in it as a command to copy shows it. A temporary folder may need
// quotes, such as C:\Users\RUNNER~1 on a Windows runner.
func printed(path string) string {
	safe := "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789-_./:"
	if runtime.GOOS == "windows" {
		safe += `\`
	}
	if strings.Trim(path, safe) == "" {
		return path
	}
	return "'" + path + "'"
}

func mustRead(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// A run that writes takes the run lock before it runs rig.ts, so it never writes .rig/aqt-rig.ts
// under a running sync.
func TestARunThatWritesTakesTheRunLockBeforeItBuilds(t *testing.T) {
	t.Parallel()
	f := setup(t)
	dir := filepath.Join(f.home, "config")
	f.expect(0, "new", dir)
	f.writeIn(dir, "modules/base.ts", "// edited\n"+mustRead(t, filepath.Join(dir, "modules", "base.ts")))
	helper := filepath.Join(dir, ".rig", "aqt-rig.ts")
	if err := os.Remove(helper); err != nil {
		t.Fatal(err)
	}
	held, err := lock.Take(sync.LockFile(state.Open(f.home)))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = held.Release() }()
	for _, args := range [][]string{{"apply"}, {"init", "--no-timer"}, {"module", "add", "git"}, {"module", "update"}} {
		f.err.Reset()
		f.expect(1, append([]string{"--repo", dir}, args...)...)
		if !strings.Contains(f.err.String(), "another aqt-rig run is in progress") {
			t.Errorf("%s while a sync runs:\n%s", args[0], f.err.String())
		}
	}
	if _, err := os.Stat(helper); err == nil {
		t.Error("a run that waited for the lock wrote .rig/aqt-rig.ts")
	}
}

// Neither command reads a profile, so neither needs rig.ts to have run in this process. A repo
// that new wrote has a rig.ts nothing ran yet, unlike the fixture's.
func TestUpgradeAndTimerOnRunBeforeRigTSHasRun(t *testing.T) {
	t.Parallel()
	f := setup(t)
	f.machine = newFakeMachine()
	dir := filepath.Join(t.TempDir(), "repo")
	f.expect(0, "new", dir)
	f.expect(0, "--repo", dir, "upgrade", "--dry-run")
	f.expect(0, "--repo", dir, "timer", "on")
}

// A machine without systemd, such as a container, has no scheduler to ask, so its status has no
// timer finding and no lingering advice.
func TestStatusWithoutASchedulerHasNoTimerFinding(t *testing.T) {
	t.Parallel()
	f := setup(t)
	f.machine = newFakeMachine()
	f.machine.noScheduler = true
	f.lingerDir = t.TempDir()
	s := document(t, f.expect(0, "--repo", f.repo, "status", "--json"))
	timer, _ := s["timer"].(map[string]any)
	health, _ := s["health"].(map[string]any)
	findings, _ := health["findings"].([]any)
	timerFinding := slices.ContainsFunc(findings, func(f any) bool {
		code := f.(map[string]any)["code"]
		return code == "timer-unknown" || code == "linger-off"
	})
	if !reflect.DeepEqual(timer, map[string]any{"state": "unknown"}) || timerFinding {
		t.Errorf("timer %v, health %v", timer, health)
	}
}
