package cli_test

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Aquitano/aqt-rig/internal/cli"
	"github.com/Aquitano/aqt-rig/internal/command"
	"github.com/Aquitano/aqt-rig/internal/links"
	"github.com/Aquitano/aqt-rig/internal/state"
	"github.com/Aquitano/aqt-rig/internal/status"
)

const rigTool = "github:Aquitano/aqt-rig"

// miseRig answers mise about aqt-rig: ls lists its installs, and install adds one.
func (m *fakeMachine) miseRig(args []string) ([]byte, error) {
	switch args[0] {
	case "ls":
		installs := []map[string]any{}
		for _, version := range m.rigs {
			installs = append(installs, map[string]any{"version": version, "install_path": filepath.Join(m.rigRoot, version), "installed": true, "active": version == m.active})
		}
		return json.Marshal(installs)
	case "install":
		_, version, _ := strings.Cut(args[1], "@")
		if m.refuse {
			return nil, &command.Error{Name: "mise", Args: args, Code: 1, Err: errors.New("exit status 1"), Stderr: "mise ERROR checksum mismatch\nmise ERROR Version: 2026.9.18"}
		}
		return nil, m.addRig(version)
	case "use":
		_, m.active, _ = strings.Cut(args[len(args)-1], "@")
		if m.useFails {
			return nil, &command.Error{Name: "mise", Args: args, Code: 1, Err: errors.New("exit status 1"), Stderr: "mise ERROR cannot rebuild the shims"}
		}
	}
	return nil, nil
}

func (m *fakeMachine) rig(version string) string {
	return filepath.Join(m.rigRoot, version, "aqt-rig")
}

func (m *fakeMachine) addRig(version string) error {
	path := m.rig(version)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	says := version
	if m.fake != "" {
		says = m.fake
	}
	m.rigs, m.versions[path] = append(m.rigs, version), "aqt-rig version "+says+" (commit abc)\n"
	return os.WriteFile(path, nil, 0o755)
}

// ranOfRig are the commands that changed which aqt-rig mise has.
func (m *fakeMachine) ranOfRig() []string {
	return slices.DeleteFunc(slices.Clone(m.ran), func(line string) bool {
		return !strings.HasPrefix(line, "mise install") && !strings.HasPrefix(line, "mise use")
	})
}

// withRig is a fixture whose aqt-rig is release 0.9.0, installed by mise, on a GitHub whose latest
// release is 0.11.0.
func withRig(t *testing.T) *fixture {
	t.Helper()
	const version = "0.9.0"
	f := setup(t)
	f.machine = newFakeMachine()
	f.machine.versions, f.machine.rigRoot = map[string]string{}, links.Canonical(t.TempDir())
	if err := f.machine.addRig(version); err != nil {
		t.Fatal(err)
	}
	f.version, f.executable, f.machine.active = version, f.machine.rig(version), version
	f.configure = releases(t, "0.8.0", "0.10.0", "0.11.0")
	return f
}

func TestSelfUpgradeInstallsTheLatestReleaseThroughMiseAndMovesTheTimer(t *testing.T) {
	t.Parallel()
	f := withRig(t)
	f.expect(0, "--repo", f.repo, "timer", "on")
	out := f.expect(0, "--repo", f.repo, "self-upgrade", "--dry-run")
	if !strings.Contains(out, "would install 0.11.0 through mise in place of 0.9.0") || !strings.Contains(out, "timer    would move aqt-rig-sync from release 0.9.0 to 0.11.0\n") || len(f.machine.ranOfRig()) > 0 {
		t.Errorf("dry run ran %v:\n%s", f.machine.ranOfRig(), out)
	}
	upgraded := document(t, f.expect(0, "--repo", f.repo, "self-upgrade", "--json"))
	if result, _ := upgraded["result"].(map[string]any); result["from"] != "0.9.0" || result["to"] != "0.11.0" || result["changed"] != true || result["dry_run"] != false {
		t.Errorf("self-upgrade --json: %v", upgraded)
	}
	if want := []string{"mise install " + rigTool + "@0.11.0", "mise use -g --pin " + rigTool + "@0.11.0"}; !slices.Equal(f.machine.ranOfRig(), want) {
		t.Errorf("ran %q, want %q", f.machine.ranOfRig(), want)
	}
	f.version, f.executable = "0.11.0", f.machine.rig("0.11.0")
	if out := f.expect(0, "--repo", f.repo, "status"); !strings.Contains(out, "timer     on\n") {
		t.Errorf("status on the new release:\n%s", out)
	}
	if out := f.expect(0, "--repo", f.repo, "self-upgrade"); !strings.Contains(out, "this already is release 0.11.0") || len(f.machine.ranOfRig()) != 2 {
		t.Errorf("self-upgrade on the latest release:\n%s", out)
	}
}

func TestSelfUpgradeUnderRollbackHoldTellsTheOwnerToResume(t *testing.T) {
	t.Parallel()
	f := withRig(t)
	f.hold()
	out := f.expect(0, "--repo", f.repo, "self-upgrade", "0.11.0")
	if !strings.Contains(out, "run resume with the Rust aqt-rig from the separate Rust archive at a release the repo pin allows") {
		t.Errorf("self-upgrade under a rollback hold:\n%s", out)
	}
}

func TestSelfUpgradeOfABinaryMiseDidNotInstallPrintsTheStepsAndExits3(t *testing.T) {
	t.Parallel()
	f := withRig(t)
	f.executable = binary
	out := f.expect(3, "--repo", f.repo, "self-upgrade", "0.10.0")
	if len(f.machine.ranOfRig()) > 0 || !strings.Contains(out, "releases/tag/v0.10.0") || !strings.Contains(out, "verify the archive") || !strings.Contains(out, "mise use -g --pin "+rigTool+"@0.10.0") {
		t.Errorf("ran %v:\n%s", f.machine.ranOfRig(), out)
	}
}

func TestSelfUpgradeRefusesWhatThePinDoesNotAllowAndADowngrade(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		pin, version string
		exit         int
		says         string
	}{
		{"0.10.0", "0.11.0", 3, "aqt-rig self-upgrade 0.10.0 installs a release it allows"},
		{"0.10.0", "", 3, "does not allow 0.11.0"},
		{">=0.10.0", "0.8.0", 3, "does not allow 0.8.0"},
		{">=0.8.0", "0.8.0", 3, "0.8.0 is older than this release, 0.9.0"},
		{"0.8.0", "0.8.0", 0, "installed 0.8.0 in place of 0.9.0"},
		{">=0.8.0", "0.12.0", 1, "0.12.0 has no release"},
		{">=0.8.0", "v0.10.0", 2, "is not one release"},
		{">=0.8.0", "0.10", 2, "is not one release"},
		{">=0.8.0", "0.10.0 --force", 2, "is not one release"},
		{">=0.8.0", "", 0, "installed 0.11.0 in place of 0.9.0"},
	} {
		f := withRig(t)
		f.write(f.repo, "rig.yaml", "rig: \""+c.pin+"\"\n")
		args := []string{"--repo", f.repo, "self-upgrade"}
		if c.version != "" {
			args = append(args, c.version)
		}
		out := f.expect(c.exit, args...) + f.err.String()
		if !strings.Contains(out, c.says) || (len(f.machine.ranOfRig()) > 0) != (c.exit == 0) {
			t.Errorf("pin %s, self-upgrade %s ran %v:\n%s", c.pin, c.version, f.machine.ranOfRig(), out)
		}
	}
}

func TestSelfUpgradeToAnOlderReleaseThePinNamesMovesTheTimerBack(t *testing.T) {
	t.Parallel()
	f := withRig(t)
	f.expect(0, "--repo", f.repo, "timer", "on")
	f.write(f.repo, "rig.yaml", "rig: \"0.8.0\"\n")
	if out := f.expect(0, "--repo", f.repo, "self-upgrade", "0.8.0"); !strings.Contains(out, "timer    moved aqt-rig-sync from release 0.9.0 to 0.8.0\n") {
		t.Errorf("self-upgrade to the older release the pin names:\n%s", out)
	}
	f.version, f.executable = "0.8.0", f.machine.rig("0.8.0")
	if out := f.expect(0, "--repo", f.repo, "status"); !strings.Contains(out, "timer     on\n") {
		t.Errorf("status on the older release:\n%s", out)
	}
}

// A newer release may know a key this one does not, so only a pin that cannot be told stops the
// upgrade.
func TestSelfUpgradeNeedsOnlyThePinOfARigYAMLThisReleaseCannotRead(t *testing.T) {
	t.Parallel()
	for rig, exit := range map[string]int{
		"future: true\n":                       0,
		"rig: \"0.10.0\"\nfuture: true\n":      3,
		"rig:\nfuture: true\n":                 1,
		"rig: \"0.10.0\"\nfuture: [unclosed\n": 1,
	} {
		f := withRig(t)
		f.write(f.repo, "rig.yaml", rig)
		out := f.expect(exit, "--repo", f.repo, "self-upgrade", "0.11.0")
		if (len(f.machine.ranOfRig()) > 0) != (exit == 0) {
			t.Errorf("rig.yaml %q ran %v:\n%s", rig, f.machine.ranOfRig(), out)
		}
	}
}

func TestSelfUpgradeLeavesAJobThatIsOffOrChangedAndSaysSo(t *testing.T) {
	t.Parallel()
	f := withRig(t)
	if out := f.expect(0, "--repo", f.repo, "self-upgrade", "0.10.0"); !strings.Contains(out, "timer    off, so there is no job to move\n") {
		t.Errorf("with the timer off:\n%s", out)
	}
	f = withRig(t)
	f.expect(0, "--repo", f.repo, "timer", "on")
	f.write(f.repo, "rig.yaml", "sync: {every: 2h}\n")
	before := snapshot(t, f.home)
	if out := f.expect(0, "--repo", f.repo, "self-upgrade", "0.10.0"); !strings.Contains(out, "timer    aqt-rig-sync stays as it is") {
		t.Errorf("with a job that differs in more than its binary:\n%s", out)
	}
	if runtime.GOOS == "linux" {
		f.write(f.repo, "rig.yaml", "")
		f.machine.command = "ExecStart={ path=" + f.executable + " ; argv[]=" + f.executable + " sync --scheduled --no-push ; ignore_errors=no }"
		if out := f.expect(0, "--repo", f.repo, "self-upgrade", "0.11.0"); !strings.Contains(out, "systemd runs it with another command") {
			t.Errorf("with a drop-in that replaces the command:\n%s", out)
		}
	}
	for path, text := range snapshot(t, f.home) {
		if old, ok := before[path]; ok && old != text {
			t.Errorf("self-upgrade changed %s", path)
		}
	}
}

func TestAHoldDuringTheVersionCheckStopsTheTimerMove(t *testing.T) {
	t.Parallel()
	f := withRig(t)
	f.expect(0, "--repo", f.repo, "timer", "on")
	f.machine.asked = func() {
		if len(f.machine.ranOfRig()) == 2 {
			f.hold()
		}
	}
	out := f.expect(0, "--repo", f.repo, "self-upgrade", "0.10.0")
	if !strings.Contains(out, "the job stays as it is: a rollback hold") {
		t.Errorf("self-upgrade missed the hold:\n%s", out)
	}
}

func TestAJobTurnedOffDuringTheUpgradeStaysOff(t *testing.T) {
	t.Parallel()
	f := withRig(t)
	f.expect(0, "--repo", f.repo, "timer", "on")
	f.machine.asked = func() {
		if len(f.machine.ranOfRig()) == 2 {
			clear(f.machine.loaded)
		}
	}
	out := f.expect(0, "--repo", f.repo, "self-upgrade", "0.10.0")
	if strings.Contains(out, "timer    moved") || len(f.machine.loaded) > 0 {
		t.Errorf("self-upgrade turned the job on again:\n%s", out)
	}
}

func TestABinaryThatIsAnotherReleaseNeverBecomesTheGlobalOne(t *testing.T) {
	t.Parallel()
	f := withRig(t)
	f.expect(0, "--repo", f.repo, "timer", "on")
	f.machine.fake = "0.8.0"
	f.expect(1, "--repo", f.repo, "self-upgrade", "0.10.0")
	if want := []string{"mise install " + rigTool + "@0.10.0"}; !slices.Equal(f.machine.ranOfRig(), want) || !strings.Contains(f.err.String(), `is release "0.8.0", not 0.10.0`) {
		t.Errorf("ran %q:\n%s", f.machine.ranOfRig(), f.err.String())
	}
	if out := f.expect(0, "--repo", f.repo, "status"); !strings.Contains(out, "timer     on\n") {
		t.Errorf("the job moved:\n%s", out)
	}
}

func TestSelfUpgradeCountsAReleaseMiseSwitchedToBeforeItFailed(t *testing.T) {
	t.Parallel()
	f := withRig(t)
	f.machine.useFails = true
	if out := f.expect(0, "--repo", f.repo, "self-upgrade", "0.10.0"); !strings.Contains(out, "installed 0.10.0 in place of 0.9.0") {
		t.Errorf("self-upgrade:\n%s", out)
	}
}

// A sync that held for the pin of another checkout says nothing about this one.
func TestSelfUpgradeGoesByThePinOfTheCheckoutItNames(t *testing.T) {
	t.Parallel()
	f := withRig(t)
	other := t.TempDir()
	f.write(f.repo, "rig.yaml", "rig: \">=0.9.0\"\n")
	hold := func(repo string) {
		if err := state.Open(f.home).Update(func(st *state.State) {
			st.Sync = &state.SyncRecord{Last: state.SyncResult{State: state.SyncBlocked, WantedRelease: "0.8.0", WantedRepo: repo}}
		}); err != nil {
			t.Fatal(err)
		}
	}
	hold(other)
	f.expect(3, "--repo", f.repo, "self-upgrade", "0.8.0")
	hold(f.repo)
	f.expect(0, "--repo", f.repo, "self-upgrade", "0.8.0")
}

// pinned pushes a rig.yaml with pin from another clone of the fixture's repo.
func (f *fixture) pinned(remote, pin string) {
	f.t.Helper()
	other := filepath.Join(f.t.TempDir(), "other")
	f.git(f.repo, "clone", "-q", remote, other)
	f.write(other, "rig.yaml", "rig: \""+pin+"\"\n")
	f.git(other, "commit", "-qam", "chore: pin aqt-rig "+pin)
	f.git(other, "push", "-q")
}

// handOvers makes each hand-over end with exit and returns the command lines handed over.
func (f *fixture) handOvers(exit int) *[]string {
	var ran []string
	github := f.configure
	f.configure = func(sys *cli.System) {
		github(sys)
		sys.HandOver = func(_ context.Context, path string, args []string) (int, error) {
			ran = append(ran, strings.Join(append([]string{path}, args...), " "))
			return exit, nil
		}
	}
	return &ran
}

func TestTheTimersSyncInstallsTheReleaseAnIncomingPinNeedsAndHandsOver(t *testing.T) {
	t.Parallel()
	f := withRig(t)
	remote := f.withRemote()
	f.pinned(remote, ">=0.10.0")
	f.expect(0, "--repo", f.repo, "timer", "on")
	handed := f.handOvers(1)
	head := f.git(f.repo, "rev-parse", "HEAD")

	if out := f.expect(3, "--repo", f.repo, "sync", "--scheduled"); !strings.Contains(out, "aqt-rig self-upgrade 0.10.0") {
		t.Errorf("a held sync without the setting:\n%s", out)
	}
	f.write(f.home, ".config/aqt-rig/machine.yaml", "self_upgrade: on\n")
	f.expect(3, "--repo", f.repo, "sync")
	if out := f.expect(3, "--repo", f.repo, "sync", "--dry-run"); !strings.Contains(out, "the timer's sync would install 0.10.0") {
		t.Errorf("sync --dry-run:\n%s", out)
	}
	if len(f.machine.ranOfRig()) > 0 || len(*handed) > 0 {
		t.Fatalf("a sync that should not upgrade ran %v and handed over %v", f.machine.ranOfRig(), *handed)
	}

	out := f.expect(1, "--repo", f.repo, "sync", "--scheduled", "--no-push")
	if want := []string{f.machine.rig("0.10.0") + " --repo " + f.repo + " sync --scheduled --no-push"}; !slices.Equal(*handed, want) {
		t.Errorf("handed over %q, want %q:\n%s", *handed, want, out)
	}
	if want := []string{"mise install " + rigTool + "@0.10.0", "mise use -g --pin " + rigTool + "@0.10.0"}; !slices.Equal(f.machine.ranOfRig(), want) {
		t.Errorf("ran %q, want %q", f.machine.ranOfRig(), want)
	}
	if moved := strings.Contains(out, "timer    moved aqt-rig-sync from release 0.9.0 to 0.10.0\n"); moved == (runtime.GOOS == "darwin") {
		t.Errorf("the job moved: %t:\n%s", moved, out)
	}
	if f.git(f.repo, "rev-parse", "HEAD") != head {
		t.Error("the old release took in the commit it held for")
	}
	f.expect(1, "--repo", f.repo, "sync", "--scheduled")
	if len(*handed) != 2 || len(f.machine.ranOfRig()) != 2 {
		t.Errorf("a job that still runs the old release handed over %d times and ran %q", len(*handed), f.machine.ranOfRig())
	}
}

// The owner may have a newer release in mise than the minimum, while the job still runs an old one.
func TestTheTimersSyncKeepsANewerReleaseTheOwnerChose(t *testing.T) {
	t.Parallel()
	f := withRig(t)
	remote := f.withRemote()
	f.pinned(remote, ">=0.10.0")
	f.write(f.home, ".config/aqt-rig/machine.yaml", "self_upgrade: on\n")
	handed := f.handOvers(0)
	if err := f.machine.addRig("0.11.0"); err != nil {
		t.Fatal(err)
	}
	f.machine.active = "0.11.0"
	f.expect(0, "--repo", f.repo, "sync", "--scheduled")
	if len(f.machine.ranOfRig()) > 0 || len(*handed) != 1 || !strings.HasPrefix((*handed)[0], f.machine.rig("0.11.0")+" ") {
		t.Errorf("ran %q and handed over %q", f.machine.ranOfRig(), *handed)
	}
}

func TestAHoldBeforeSavingTheFailureDoesNotDelayTheNextUpgrade(t *testing.T) {
	t.Parallel()
	f := withRig(t)
	f.pinned(f.withRemote(), "0.10.0")
	f.write(f.home, ".config/aqt-rig/machine.yaml", "self_upgrade: on\n")
	handed := f.handOvers(0)
	f.machine.refuse = true
	configure := f.configure
	f.configure = func(sys *cli.System) {
		configure(sys)
		sys.Now = func() time.Time {
			if len(f.machine.ranOfRig()) != 0 {
				f.hold()
			}
			return time.Now()
		}
	}
	f.expect(3, "--repo", f.repo, "sync", "--scheduled")
	if err := os.Remove(f.holdMarker()); err != nil {
		t.Fatal(err)
	}
	f.configure, f.machine.refuse = configure, false
	f.expect(0, "--repo", f.repo, "sync", "--scheduled")
	if len(*handed) != 1 {
		t.Error("the retry after resume did not run the new release")
	}
}

func TestAFailedInstallShowsInStatusAndWaitsADay(t *testing.T) {
	t.Parallel()
	f := withRig(t)
	remote := f.withRemote()
	f.pinned(remote, "0.10.0")
	f.write(f.home, ".config/aqt-rig/machine.yaml", "self_upgrade: on\n")
	f.expect(0, "--repo", f.repo, "timer", "on")
	handed := f.handOvers(0)
	f.machine.refuse = true
	head := f.git(f.repo, "rev-parse", "HEAD")
	for range 2 {
		f.expect(3, "--repo", f.repo, "sync", "--scheduled")
	}
	if want := []string{"mise install " + rigTool + "@0.10.0"}; !slices.Equal(f.machine.ranOfRig(), want) || len(*handed) > 0 || f.git(f.repo, "rev-parse", "HEAD") != head {
		t.Errorf("two runs ran %q and handed over %v", f.machine.ranOfRig(), *handed)
	}
	s := f.status("--repo", f.repo)
	held := slices.IndexFunc(s.Health.Findings, func(h status.Finding) bool { return h.Code == status.RigVersionHeld })
	if s.SelfUpgrade == nil || s.SelfUpgrade.Release != "0.10.0" || s.Timer.State != status.TimerOn || held < 0 || !strings.Contains(s.Health.Findings[held].Message, "checksum mismatch") {
		t.Errorf("status after a failed install: %+v, %+v, timer %s", s.SelfUpgrade, s.Health, s.Timer.State)
	}
	if out := f.expect(0, "--repo", f.repo, "status"); !strings.Contains(out, "the timer's sync could not install 0.10.0, just now") {
		t.Errorf("status:\n%s", out)
	}

	f.machine.refuse = false
	store := state.Open(f.home)
	if err := store.Update(func(st *state.State) { st.SelfUpgrade.At = time.Now().Add(-25 * time.Hour) }); err != nil {
		t.Fatal(err)
	}
	f.expect(0, "--repo", f.repo, "sync", "--scheduled")
	if st, err := store.Load(); err != nil || st.SelfUpgrade != nil || len(*handed) != 1 {
		t.Errorf("a day later: %+v, %v, handed over %v", st.SelfUpgrade, err, *handed)
	}
}
