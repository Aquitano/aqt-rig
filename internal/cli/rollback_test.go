package cli_test

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Aquitano/aqt-rig/internal/lock"
	"github.com/Aquitano/aqt-rig/internal/rigtest"
	"github.com/Aquitano/aqt-rig/internal/state"
)

// heldAt is the marker the Rust rollback command leaves until resume.
const heldAt = `{"version":1,"repo":"/config","branch":"main","target":"0123456789abcdef0123456789abcdef01234567","profile":"main"}`

func (f *fixture) holdMarker() string {
	return filepath.Join(state.Open(f.home).Dir(), "rollback.json")
}

func (f *fixture) hold() {
	f.t.Helper()
	f.write(f.home, ".local/state/aqt-rig/rollback.json", heldAt)
}

// stops runs a command that has to stop for the hold, and gives all it printed.
func (f *fixture) stops(args ...string) string {
	f.t.Helper()
	out := f.expect(3, append([]string{"--repo", f.repo}, args...)...) + f.err.String()
	if !strings.Contains(out, "rollback hold") {
		f.t.Errorf("aqt-rig %s does not name the hold:\n%s", strings.Join(args, " "), out)
	}
	return out
}

// Every command that changes the machine or the checkout stops, and leaves both as they were.
func TestOlderBinaryStopsWhileARustRollbackHoldExists(t *testing.T) {
	t.Parallel()
	f := setup(t)
	f.withRemote()
	f.expect(0, "--repo", f.repo, "sync")
	f.hold()
	home, repo := snapshot(t, f.home), snapshot(t, f.repo)
	for _, line := range []string{
		"sync", "sync --dry-run", "sync --json", "apply", "apply --json", "init --no-timer", "tools", "env add NAME", "module add git", "module update", "pin 0.11.1",
		"skill install --local", "skill install --global",
	} {
		f.stops(strings.Fields(line)...)
	}
	f.expect(0, "--repo", f.repo, "apply", "--dry-run")
	for path := range home {
		// Go and Rust both write the log and the lock files.
		if strings.HasSuffix(path, ".log") || strings.HasSuffix(path, ".lock") {
			delete(home, path)
		}
	}
	now := snapshot(t, f.home)
	for path, want := range home {
		if now[path] != want {
			t.Errorf("%s changed during the hold: %q, want %q", path, now[path], want)
		}
	}
	for path, now := range snapshot(t, f.repo) {
		if !strings.HasPrefix(filepath.ToSlash(path), ".git/") && now != repo[path] {
			t.Errorf("%s in the checkout changed during the hold: %q, want %q", path, now, repo[path])
		}
	}
	log, err := os.ReadFile(filepath.Join(state.Open(f.home).Dir(), "sync.log"))
	if err != nil || !strings.Contains(string(log), "rollback hold") {
		t.Errorf("the log of sync does not name the hold: %v\n%s", err, log)
	}
}

// A marker that says nothing useful stops a run as a good one does.
func TestAMarkerNobodyCanReadIsAHold(t *testing.T) {
	t.Parallel()
	f := setup(t)
	f.machine = newFakeMachine()
	f.expect(0, "--repo", f.repo, "apply")
	stop := func(marker string) {
		t.Helper()
		f.machine.ran = nil
		for _, args := range [][]string{{"sync"}, {"apply"}, {"timer", "on"}, {"upgrade"}} {
			f.stops(args...)
		}
		if len(f.machine.ran) > 0 {
			t.Errorf("ran %q behind a marker that is %s", f.machine.ran, marker)
		}
	}
	for marker, content := range map[string]string{"empty": "", "damaged": `{"version":1}`, "cut off": heldAt[:40], "of a later version": `{"version":2,"held":true}`} {
		f.write(f.home, ".local/state/aqt-rig/rollback.json", content)
		stop(marker)
	}
	if err := os.Remove(f.holdMarker()); err != nil {
		t.Fatal(err)
	}
	f.expect(0, "--repo", f.repo, "apply")
	if err := os.Symlink(filepath.Join(f.home, "gone"), f.holdMarker()); err != nil {
		t.Skip("this account may make no link:", err)
	}
	stop("a link that leads nowhere")
}

func TestAHeldRunReportsWithoutSavingOverTheRollback(t *testing.T) {
	t.Parallel()
	f := setup(t)
	h := newHub(t)
	f.reportingTo(h)
	f.hold()
	f.stops("sync")
	f.stops("upgrade")
	h.last(t, 2)
	if exists(state.Open(f.home).Dir(), "state.json") {
		t.Error("a report wrote state during a hold")
	}
}

// The scheduler gets no job during a hold, and an owner can still take one away.
func TestTimerOnStopsAtARollbackHold(t *testing.T) {
	t.Parallel()
	f := setup(t)
	f.machine = newFakeMachine()
	held, err := lock.Take(filepath.Join(state.Open(f.home).Dir(), "timer.lock"))
	if err != nil {
		t.Fatal(err)
	}
	f.expect(1, "--repo", f.repo, "timer", "on")
	if err := held.Release(); err != nil {
		t.Fatal(err)
	}
	if len(f.machine.ran) != 0 {
		t.Errorf("timer ran during rollback: %v", f.machine.ran)
	}
	f.expect(0, "--repo", f.repo, "timer", "on")
	f.hold()
	ran := len(f.machine.ran)
	f.stops("timer", "on")
	f.stops("timer", "on", "--json")
	f.stops("init")
	if len(f.machine.ran) != ran {
		t.Errorf("the scheduler ran while rollback was held: %q", f.machine.ran[ran:])
	}
	if out := f.expect(0, "--repo", f.repo, "timer", "off"); !strings.Contains(out, "removed") {
		t.Errorf("timer off during a hold:\n%s", out)
	}
}

func TestExtensionsDoNotRunWhileARollbackHoldExists(t *testing.T) {
	t.Parallel()
	f, dir := tsRepo(t, "record", recorder)
	f.machine = newFakeMachine()
	f.hold()
	if out := f.expect(3, "--repo", dir, "sync"); !strings.Contains(out, "none run while a rollback holds this machine") {
		t.Errorf("sync:\n%s", out)
	}
	f.expect(3, "--repo", dir, "upgrade")
	if len(f.machine.ran) > 0 {
		t.Errorf("ran %q during a rollback hold", f.machine.ran)
	}
	if got := f.events(); got != "" {
		t.Errorf("extensions ran while rollback was held: %q", got)
	}
}

// The timer's sync gives its lock back before it upgrades, so a rollback can begin in between.
func TestARollbackThatBeginsAfterTheSyncStopsItsUpgrade(t *testing.T) {
	t.Parallel()
	f := setup(t)
	f.machine = newFakeMachine()
	f.write(f.repo, "rig.yaml", "upgrade:\n  managers: [mise]\n")
	f.setModule(rigtest.Module{Dir: "base", Install: []rigtest.Step{{Name: "rollback", Check: "false", Run: `echo '` + heldAt + `' > "$HOME/.local/state/aqt-rig/rollback.json"`}}})
	f.withRemote()
	f.run("--repo", f.repo, "sync", "--scheduled")
	if out := f.out.String(); !strings.Contains(out, "upgrade  waits: ") {
		t.Errorf("sync:\n%s", out)
	}
	if slices.ContainsFunc(f.machine.ran, func(line string) bool { return strings.HasPrefix(line, "mise") }) {
		t.Errorf("upgraded during a hold: %q", f.machine.ran)
	}
	if st, err := state.Open(f.home).Load(); err != nil || st.Upgrade != nil {
		t.Errorf("the state has the upgrade %+v, %v", st.Upgrade, err)
	}
}

// resume needs the release the branch pins, so an owner can move to a newer one during a hold. The job
// stays, and so does a release that may not know of holds.
func TestSelfUpgradeDuringAHoldOnlyGoesForwardAndLeavesTheTimer(t *testing.T) {
	t.Parallel()
	f := withRig(t)
	f.expect(0, "--repo", f.repo, "timer", "on")
	f.hold()
	for _, pin := range []string{"0.8.0", "0.9.0"} {
		f.write(f.repo, "rig.yaml", "rig: \""+pin+"\"\n")
		for _, more := range [][]string{nil, {"--dry-run"}} {
			if out := f.stops(append([]string{"self-upgrade", pin}, more...)...); !strings.Contains(out, "only goes to a newer release") {
				t.Errorf("self-upgrade %s %v:\n%s", pin, more, out)
			}
		}
	}
	if len(f.machine.ranOfRig()) > 0 {
		t.Fatalf("ran %q", f.machine.ranOfRig())
	}
	f.write(f.repo, "rig.yaml", "rig: \"0.10.0\"\n")
	if out := f.expect(0, "--repo", f.repo, "self-upgrade", "0.10.0"); !strings.Contains(out, "installed 0.10.0") || !strings.Contains(out, "the job stays as it is: a rollback hold") {
		t.Errorf("self-upgrade to the pinned release:\n%s", out)
	}
	if f.machine.active != "0.10.0" {
		t.Errorf("mise runs %s", f.machine.active)
	}
}

// Only the program that made a hold can say what it holds. Go's status stays as it was.
func TestStatusWorksDuringARollbackHold(t *testing.T) {
	t.Parallel()
	f := setup(t)
	f.hold()
	if out := f.expect(0, "--repo", f.repo, "status"); !strings.Contains(out, "sync") {
		t.Errorf("status:\n%s", out)
	}
}
