package cli_test

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Aquitano/aqt-rig/internal/lock"
	"github.com/Aquitano/aqt-rig/internal/state"
	"github.com/Aquitano/aqt-rig/internal/status"
	"github.com/Aquitano/aqt-rig/internal/sync"
)

// committed makes the fixture's repo a git checkout with one commit and no remote.
func (f *fixture) committed() {
	f.t.Helper()
	f.write(f.repo, ".gitignore", "out/\n.rig/\n")
	for _, args := range [][]string{
		{"init", "-q", "-b", "main"},
		{"add", "-A"},
		{"commit", "-qm", "base"},
	} {
		f.git(f.repo, args...)
	}
}

// withRemote makes the fixture's repo a checkout of a bare remote and returns the remote.
func (f *fixture) withRemote() string {
	f.t.Helper()
	f.committed()
	remote := filepath.Join(f.t.TempDir(), "remote.git")
	f.git(f.repo, "init", "-q", "--bare", "-b", "main", remote)
	f.git(f.repo, "remote", "add", "origin", remote)
	f.git(f.repo, "push", "-q", "-u", "origin", "main")
	return remote
}

// git runs git in dir for the test, whose own commits are not signed, and returns what git printed
// on standard output, so a warning on standard error never ends up in a hash.
func (f *fixture) git(dir string, args ...string) string {
	f.t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir, "-c", "commit.gpgsign=false"}, args...)...)
	var stderr strings.Builder
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		f.t.Fatalf("git %v: %v\n%s%s", args, err, out, stderr.String())
	}
	return strings.TrimSpace(string(out))
}

func TestSyncAndStatusFromTheCommandLine(t *testing.T) {
	t.Parallel()
	f := setup(t)
	f.withRemote()
	repo := []string{"--repo", f.repo}
	run := func(want int, args ...string) string {
		t.Helper()
		if code := f.run(append(repo, args...)...); code != want {
			t.Errorf("aqt-rig %s: exit %d, want %d\n%s%s", strings.Join(args, " "), code, want, f.out.String(), f.err.String())
		}
		return f.out.String()
	}

	if out := run(0, "status"); !strings.Contains(out, "sync      never ran here") {
		t.Errorf("status on a new machine:\n%s", out)
	}
	if _, err := os.Stat(state.Open(f.home).Dir()); err == nil {
		t.Error("status wrote the state folder")
	}

	run(0, "sync")
	if out := run(0, "status"); !strings.Contains(out, "sync      ok, just now") {
		t.Errorf("status after a sync:\n%s", out)
	}
	s := f.status(repo...)
	if s.SchemaVersion != status.SchemaVersion || s.Sync.State != "ok" || s.Repo.Path != f.repo || len(s.Repo.Head) != 40 {
		t.Errorf("status --json: schema %d, repo %+v, sync %s", s.SchemaVersion, s.Repo, s.Sync.State)
	}

	held, err := lock.Take(sync.LockFile(state.Open(f.home)))
	if err != nil {
		t.Fatal(err)
	}
	if out := run(0, "sync"); !strings.Contains(out, "another aqt-rig run is in progress") {
		t.Errorf("a second sync:\n%s", out)
	}
	run(1, "apply")
	if !strings.Contains(f.err.String(), "another aqt-rig run is in progress") {
		t.Errorf("apply while a sync runs:\n%s", f.err.String())
	}
	run(0, "apply", "--dry-run")
	machineFile := filepath.Join(f.home, ".config", "aqt-rig", "machine.yaml")
	before, _ := os.ReadFile(machineFile)
	run(1, "init", "--profile", "work", "--no-timer")
	if after, _ := os.ReadFile(machineFile); string(after) != string(before) {
		t.Errorf("init while a sync runs changed machine.yaml from %q to %q", before, after)
	}
	if err := held.Release(); err != nil {
		t.Fatal(err)
	}

	f.git(f.repo, "checkout", "-q", "-b", "wip")
	run(3, "sync")
	if out := run(0, "status", "--json"); !strings.Contains(out, `"state": "blocked"`) || strings.Contains(out, "aqt-rig ") {
		t.Errorf("status --json after a blocked sync holds a command or the wrong state:\n%s", out)
	}
	log, _ := os.ReadFile(filepath.Join(state.Open(f.home).Dir(), "sync.log"))
	if !strings.Contains(string(log), "another aqt-rig run is in progress") || !strings.Contains(string(log), "blocked") {
		t.Errorf("sync.log:\n%s", log)
	}
}

// A Rust rollback leaves a durable marker that the older Go binary must honor before it can
// rewrite the checkout. The marker is opaque here so a damaged or newer marker also stops safely.
func TestOlderBinaryStopsWhileARustRollbackHoldExists(t *testing.T) {
	t.Parallel()
	f := setup(t)
	f.withRemote()
	repo := []string{"--repo", f.repo}
	if code := f.run(append(repo, "sync")...); code != 0 {
		t.Fatalf("initial sync: exit %d\n%s%s", code, f.out.String(), f.err.String())
	}
	store := state.Open(f.home)
	if err := os.MkdirAll(store.Dir(), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(store.Dir(), "rollback.json"), []byte(`{"version":1}`), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"sync"}, {"apply"}, {"init", "--no-timer"}} {
		f.err.Reset()
		if code := f.run(append(repo, args...)...); code != 3 {
			t.Errorf("aqt-rig %s: exit %d, want 3\n%s%s", strings.Join(args, " "), code, f.out.String(), f.err.String())
		}
		message := f.out.String() + f.err.String()
		if !strings.Contains(message, "rollback hold") {
			t.Errorf("aqt-rig %s did not explain the hold:\n%s", strings.Join(args, " "), message)
		}
	}
}

func TestALocalOnlyRepoSyncsOKAndStatusDoesNotWarn(t *testing.T) {
	t.Parallel()
	f := setup(t)
	f.committed()
	repo := []string{"--repo", f.repo}
	run := func(want int, args ...string) string {
		t.Helper()
		if code := f.run(append(repo, args...)...); code != want {
			t.Errorf("aqt-rig %s: exit %d, want %d\n%s%s", strings.Join(args, " "), code, want, f.out.String(), f.err.String())
		}
		return f.out.String()
	}

	if out := run(0, "sync", "--dry-run"); !strings.Contains(out, "local only") || !strings.Contains(out, "dry run; nothing changed") {
		t.Errorf("sync --dry-run in a local-only repo:\n%s", out)
	}
	if out := run(0, "sync"); !strings.Contains(out, "local only") {
		t.Errorf("sync in a local-only repo:\n%s", out)
	}
	if out := run(0, "status"); !strings.Contains(out, "on main, local only, no remote\n") || !strings.Contains(out, "sync      ok, just now") {
		t.Errorf("status of a local-only repo:\n%s", out)
	}
	var s status.Status
	if err := json.Unmarshal([]byte(run(0, "status", "--json")), &s); err != nil {
		t.Fatal(err)
	}
	if !s.Repo.LocalOnly || s.Sync.State != state.SyncOK {
		t.Errorf("status --json of a local-only repo: %+v %+v", s.Repo, s.Sync)
	}
}

// A repo whose rig.yaml has no upgrade key never has the timer upgrade, though none ran here.
func TestTheTimersSyncUpgradesNothingWithoutAnUpgradeKey(t *testing.T) {
	t.Parallel()
	f := setup(t)
	f.withRemote()
	f.machine = newFakeMachine()
	f.expect(0, "--repo", f.repo, "sync", "--scheduled")
	if slices.ContainsFunc(f.machine.ran, func(ran string) bool { return strings.HasPrefix(ran, "mise ") }) {
		t.Errorf("the timer's sync ran mise: %v", f.machine.ran)
	}
	if out := f.expect(0, "--repo", f.repo, "status"); !strings.Contains(out, "upgrade   never ran here\n") {
		t.Errorf("status after the timer's sync:\n%s", out)
	}
}

// A failed upgrade stays in status, but is a finding only while the timer's sync upgrades.
func TestAFailedUpgradeIsAFindingOnlyWhileTheTimerUpgrades(t *testing.T) {
	t.Parallel()
	f := setup(t)
	failed := state.UpgradeResult{At: time.Now(), Managers: []state.ManagerUpgrade{{Manager: "mise", Outcome: state.UpgradeFailed}}}
	if err := state.Open(f.home).Update(func(st *state.State) { st.Upgrade = &failed }); err != nil {
		t.Fatal(err)
	}
	for rig, finding := range map[string]bool{"": false, "upgrade: {managers: []}\n": false, "upgrade: {managers: [mise]}\n": true} {
		f.write(f.repo, "rig.yaml", rig)
		s := f.status("--repo", f.repo)
		found := slices.ContainsFunc(s.Health.Findings, func(h status.Finding) bool { return h.Code == status.UpgradeFailing })
		if s.Upgrade.State != status.UpgradeFailed || found != finding {
			t.Errorf("rig.yaml %q: upgrade %s, upgrade-failed finding %t, want %t", rig, s.Upgrade.State, found, finding)
		}
	}
}

func TestTheTimersSyncUpgradesOnlyWhenAnUpgradeIsDue(t *testing.T) {
	t.Parallel()
	f := setup(t)
	f.write(f.repo, "rig.yaml", "upgrade: {managers: [mise, brew-formulae]}\n")
	f.withRemote()
	f.machine = newFakeMachine()
	store := state.Open(f.home)
	upgradesAfter := func(last state.UpgradeResult, args ...string) bool {
		t.Helper()
		if err := store.Update(func(st *state.State) { st.Upgrade = &last }); err != nil {
			t.Fatal(err)
		}
		f.machine.ran = nil
		f.expect(0, append([]string{"--repo", f.repo, "sync"}, args...)...)
		return slices.Contains(f.machine.ran, "mise upgrade --yes")
	}
	ago := func(d time.Duration) state.UpgradeResult { return state.UpgradeResult{At: time.Now().Add(-d)} }
	failedAgo := func(d time.Duration) state.UpgradeResult {
		r := ago(d)
		r.Managers = []state.ManagerUpgrade{{Manager: "mise", Outcome: state.UpgradeFailed}}
		return r
	}
	const day = 24 * time.Hour

	if upgradesAfter(ago(6*day), "--scheduled") {
		t.Error("the timer's sync ran the weekly upgrade six days after the last one")
	}
	if upgradesAfter(ago(7 * day)) {
		t.Error("a sync the timer did not start ran the upgrade")
	}
	if !upgradesAfter(ago(7*day), "--scheduled") {
		t.Error("the timer's sync did not run the weekly upgrade a week after the last one")
	}
	if log, _ := os.ReadFile(status.SyncLog(store)); !strings.Contains(string(log), "mise     upgrading") {
		t.Errorf("the upgrade is not in sync.log:\n%s", log)
	}
	if upgradesAfter(failedAgo(day-time.Hour), "--scheduled") || !upgradesAfter(failedAgo(day), "--scheduled") {
		t.Error("a failed upgrade is not tried again a day later, and not sooner")
	}
}

// Without a remembered profile, sync chooses the default only when it applies, so profiles that
// do not load, as with a default that names no profile, stop only the apply, which is the error
// the run ends with.
func TestSyncWithoutARememberedProfileRunsUpToItsApply(t *testing.T) {
	t.Parallel()
	f := setup(t)
	if err := os.RemoveAll(f.repo); err != nil {
		t.Fatal(err)
	}
	f.expect(0, "new", f.repo)
	f.writeIn(f.repo, "rig.ts", strings.Replace(mustRead(t, filepath.Join(f.repo, "rig.ts")), `default: { linux: "lin", mac: "mac", windows: "win" }`, `default: { linux: "nope", mac: "nope", windows: "nope" }`, 1))
	f.committed()
	out := f.expect(1, "--repo", f.repo, "sync")
	if !strings.Contains(out, "the repo is local only") || !strings.Contains(out+f.err.String(), "no profile is called nope") {
		t.Errorf("sync:\n%s%s", out, f.err.String())
	}
}

// A repo that does not declare the profile machine.yaml remembers stops sync's apply, and the
// reason says on one line how to give the machine another profile.
func TestSyncNamesTheFixForARememberedProfileTheRepoDoesNotDeclare(t *testing.T) {
	t.Parallel()
	f := setup(t)
	f.committed()
	f.write(f.home, ".config/aqt-rig/machine.yaml", "repo: "+filepath.ToSlash(f.repo)+"\nprofile: desk\n")
	f.expect(1, "--repo", f.repo, "sync")
	// A long temp path, as on a Windows runner, cuts the profile list off; the fix comes first so it stays.
	fix := "rig.ts: no profile is called desk, the profile machine.yaml remembers for this machine; run aqt-rig init --repo " + printed(f.repo) +
		" --profile <name> to give this machine one of these:"
	if reason := f.status("--repo", f.repo).Sync.Reason; reason == nil || reason.Code != "profile-unknown" || !strings.HasPrefix(reason.Message, fix) {
		t.Errorf("sync with a remembered profile the repo does not declare: %+v", reason)
	}
}

// A file a call marks with sync: true that waits for its quiet period is counted as such, not as
// a file of an own skill.
func TestStatusNamesAMarkedFileThatWaitsForItsQuietPeriod(t *testing.T) {
	t.Parallel()
	f := setup(t)
	f.write(f.repo, "base/zshrc", "alias a=b\n")
	f.write(f.repo, "base/rig.ts", `import { type Machine } from "aqt-rig";

export function base(m: Machine) {
  m.link("~/.zshrc", "base/zshrc", { sync: true });
}
`)
	f.expect(0, "--repo", f.repo, "validate")
	f.committed()
	f.write(f.repo, "base/zshrc", "alias a=c\n")
	out := f.expect(0, "--repo", f.repo, "status")
	if !strings.Contains(out, "1 file marked sync: true and changed within the quiet period") || strings.Contains(out, "own skills") {
		t.Errorf("status:\n%s", out)
	}
}

func TestATimersSyncHeldByThePinRunsNoUpgradeAndExits3(t *testing.T) {
	t.Parallel()
	f := setup(t)
	f.write(f.repo, "rig.yaml", "rig: \"0.7.0\"\nupgrade: {managers: [mise]}\n")
	f.withRemote()
	f.machine = newFakeMachine()
	f.expect(3, "--repo", f.repo, "sync", "--scheduled")
	if slices.Contains(f.machine.ran, "mise upgrade --yes") || !strings.Contains(f.out.String(), "aqt-rig self-upgrade 0.7.0") {
		t.Errorf("a held sync upgraded, or said nothing about installing 0.7.0:\n%s", f.out.String())
	}
	var s status.Status
	if err := json.Unmarshal([]byte(f.expect(0, "--repo", f.repo, "status", "--json")), &s); err != nil {
		t.Fatal(err)
	}
	if s.Sync.State != state.SyncBlocked || s.Sync.Reason.Code != state.ReasonRigVersion || strings.Contains(s.Sync.Reason.Message+s.Sync.Hint, "aqt-rig ") {
		t.Errorf("status --json after the held sync: %+v", s.Sync)
	}
	codes := make([]status.FindingCode, len(s.Health.Findings))
	for i, finding := range s.Health.Findings {
		codes[i] = finding.Code
	}
	if !slices.Contains(codes, status.RigVersionHeld) || slices.Contains(codes, status.SyncStopped) {
		t.Errorf("health after the held sync: %v", codes)
	}
}

func TestATimersSyncThatStopsBeforeItReadsThePinUpgradesNothing(t *testing.T) {
	t.Parallel()
	f := setup(t)
	f.write(f.repo, "rig.yaml", "rig: \"0.7.0\"\nupgrade: {managers: [mise]}\n")
	if err := os.RemoveAll(f.withRemote()); err != nil {
		t.Fatal(err)
	}
	f.machine = newFakeMachine()
	f.run("--repo", f.repo, "sync", "--scheduled")
	if slices.Contains(f.machine.ran, "mise upgrade --yes") || strings.Contains(f.out.String(), "pins release 0.7.0") {
		t.Errorf("a sync that stopped before the pin upgraded, or got to the pin:\n%s", f.out.String())
	}
}

func TestSignersInMachineYAMLHoldASyncThatCannotCheckSignatures(t *testing.T) {
	t.Parallel()
	f := setup(t)
	remote := f.withRemote()
	other := filepath.Join(t.TempDir(), "other")
	f.git(f.repo, "clone", "-q", remote, other)
	f.write(other, "zshrc", "alias x\n")
	f.git(other, "add", "-A")
	f.git(other, "commit", "-qm", "feat: zshrc")
	f.git(other, "push", "-q", "origin", "main")
	signers := filepath.Join(t.TempDir(), "allowed_signers")
	f.write(f.home, ".config/aqt-rig/machine.yaml", "signers: "+signers+"\n")
	head := f.git(f.repo, "rev-parse", "HEAD")
	f.expect(3, "--repo", f.repo, "sync")
	var s status.Status
	if err := json.Unmarshal([]byte(f.expect(0, "--repo", f.repo, "status", "--json")), &s); err != nil {
		t.Fatal(err)
	}
	if s.Sync.State != state.SyncBlocked || s.Sync.Reason.Code != state.ReasonRefused || !strings.Contains(s.Sync.Reason.Message, signers) ||
		f.git(f.repo, "rev-parse", "HEAD") != head {
		t.Errorf("a sync whose signers file is missing: %+v", s.Sync)
	}
}

func TestSettingsOnlySyncReportsParseFailure(t *testing.T) {
	t.Parallel()
	f := setup(t)
	f.writeBase(`m.json("~/prefs.json", { flag: true });`)
	f.committed()
	f.expect(0, "--repo", f.repo, "sync")
	f.write(f.home, "prefs.json", "{")
	if out := f.expect(1, "--repo", f.repo, "sync"); !strings.Contains(out, "the settings check failed: ~/prefs.json") {
		t.Errorf("a settings file that does not parse fails the sync:\n%s", out)
	}
	if out := f.expect(0, "--repo", f.repo, "status", "--json"); !strings.Contains(out, `"code": "file-failing"`) {
		t.Errorf("status shows the file the sync failed on:\n%s", out)
	}
}

// A JSON target that still holds a text file's records, from an apply of a draft, is settled by a
// full apply, which the settings check hands over to.
func TestSettingsCheckLeavesAChangeOfKindToAFullApply(t *testing.T) {
	t.Parallel()
	f := setup(t)
	f.writeBase(`m.json("~/prefs.json", { flag: true });`)
	f.committed()
	f.expect(0, "--repo", f.repo, "sync")
	f.writeBase(`m.text("~/prefs.json", "draft");`)
	f.expect(0, "--repo", f.repo, "apply", "--overwrite", "~/prefs.json")
	f.writeBase(`m.json("~/prefs.json", { flag: true });`)
	if out := f.expect(0, "--repo", f.repo, "sync"); !strings.Contains(out, "runs, a JSON or TOML file's target held another kind") {
		t.Errorf("sync does not run a full apply:\n%s", out)
	}
	if data, err := os.ReadFile(filepath.Join(f.home, "prefs.json")); err != nil || !strings.Contains(string(data), `"flag": true`) {
		t.Errorf("prefs.json = %q, %v", data, err)
	}
}
