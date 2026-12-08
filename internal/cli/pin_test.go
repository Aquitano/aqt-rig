package cli_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Aquitano/aqt-rig/internal/config"
	"github.com/Aquitano/aqt-rig/internal/state"
	"github.com/Aquitano/aqt-rig/internal/status"
)

func TestApplyAndDiffRefuseACheckoutPinnedToAnotherReleaseAndChangeNothing(t *testing.T) {
	f := setup(t)
	f.write(f.repo, "rig.yaml", "rig: \"0.7.0\"\nunknown: true\n")
	for _, args := range [][]string{{"apply"}, {"apply", "--dry-run"}, {"diff"}} {
		out := f.expect(3, append([]string{"--repo", f.repo}, args...)...)
		if !strings.Contains(out, "pins release 0.7.0 and this is release 1.2.3") || !strings.Contains(out, "mise use -g github:Aquitano/aqt-rig@0.7.0") {
			t.Errorf("aqt-rig %s does not name both releases and how to install 0.7.0:\n%s", strings.Join(args, " "), out)
		}
	}
	if _, err := os.Stat(filepath.Join(f.home, ".npmrc")); err == nil {
		t.Error("a refused apply wrote a file")
	}
	if _, err := os.Stat(filepath.Join(f.repo, ".rig")); err == nil {
		t.Error("a refused apply wrote .rig/aqt-rig.ts")
	}
	if st, err := state.Open(f.home).Load(); err != nil || st.Apply != nil {
		t.Errorf("a refused apply saved a result: %+v, %v", st.Apply, err)
	}
}

func TestADevBuildAppliesAPinnedCheckoutWithAWarning(t *testing.T) {
	f := setup(t)
	f.version = "dev (commit abc)"
	f.write(f.repo, "rig.yaml", "rig: \"0.7.0\"\n")
	out := f.expect(0, "--repo", f.repo, "apply")
	if !strings.Contains(out, "pins release 0.7.0 and this is a dev build") {
		t.Errorf("no warning:\n%s", out)
	}
}

func TestInitOnACheckoutPinnedToAnotherReleaseSetsNothingUp(t *testing.T) {
	f := setup(t)
	f.machine = newFakeMachine()
	f.write(f.repo, "rig.yaml", "rig: \"0.7.0\"\n")
	out := f.expect(3, "--repo", f.repo, "init", "--profile", "main")
	if !strings.Contains(out, "mise use -g github:Aquitano/aqt-rig@0.7.0") || len(f.machine.loaded) > 0 {
		t.Errorf("init turned the timer on, or did not say how to install 0.7.0:\n%s", out)
	}
	if _, err := os.Stat(filepath.Join(f.home, ".npmrc")); err == nil {
		t.Error("init applied a checkout pinned to another release")
	}
	if st, err := state.Open(f.home).Load(); err != nil || st.Apply != nil {
		t.Errorf("init saved an apply: %+v, %v", st.Apply, err)
	}
}

func TestStatusShowsThePinAndHoldsAMachineThatDiffersFromIt(t *testing.T) {
	f := setup(t)
	f.write(f.repo, "rig.yaml", "rig: \"0.7.0\"\n")
	out := f.expect(0, "--repo", f.repo, "status")
	if !strings.Contains(out, "aqt-rig   1.2.3, and the repo pins 0.7.0") || !strings.Contains(out, "mise use -g github:Aquitano/aqt-rig@0.7.0") {
		t.Errorf("status:\n%s", out)
	}
	var s status.Status
	if err := json.Unmarshal([]byte(f.expect(0, "--repo", f.repo, "status", "--json")), &s); err != nil {
		t.Fatal(err)
	}
	held := status.Finding{Severity: status.Failing, Code: status.RigVersionHeld, Message: config.CheckPin("0.7.0", "1.2.3").Held()}
	if s.Machine.AqtRigPin != "0.7.0" || s.Machine.AqtRigPinVerdict != config.PinMismatch || !slices.Contains(s.Health.Findings, held) {
		t.Errorf("status --json: %+v, %+v", s.Machine, s.Health)
	}
}

func TestStatusFollowsThePinASyncHeldForUntilThatReleaseRuns(t *testing.T) {
	f := setup(t)
	f.version = "0.6.0"
	f.write(f.repo, "rig.yaml", "rig: \"0.6.0\"\n")
	remote := f.withRemote()
	other := filepath.Join(t.TempDir(), "other")
	f.git(f.repo, "clone", "-q", remote, other)
	f.write(other, "rig.yaml", "rig: \"0.7.0\"\n")
	f.git(other, "-c", "commit.gpgsign=false", "commit", "-qam", "chore: pin aqt-rig 0.7.0")
	f.git(other, "push", "-q")
	f.expect(3, "--repo", f.repo, "sync")
	statusJSON := func() status.Status {
		t.Helper()
		var s status.Status
		if err := json.Unmarshal([]byte(f.expect(0, "--repo", f.repo, "status", "--json")), &s); err != nil {
			t.Fatal(err)
		}
		return s
	}
	if out := f.expect(0, "--repo", f.repo, "status"); !strings.Contains(out, "0.6.0, and the repo pins 0.7.0") || !strings.Contains(out, "mise use -g github:Aquitano/aqt-rig@0.7.0") {
		t.Errorf("status on 0.6.0:\n%s", out)
	}
	if s := statusJSON(); s.Machine.AqtRigPin != "0.7.0" || s.Machine.AqtRigPinVerdict != config.PinMismatch {
		t.Errorf("status --json on 0.6.0: %+v", s.Machine)
	}
	f.version = "0.7.0"
	failing := func(finding status.Finding) bool { return finding.Severity == status.Failing }
	if s := statusJSON(); s.Machine.AqtRigPinVerdict != config.PinMatches || slices.ContainsFunc(s.Health.Findings, failing) || !strings.Contains(s.Sync.Hint, "run sync") {
		t.Errorf("status --json on 0.7.0: %+v, %+v, hint %q", s.Machine, s.Health, s.Sync.Hint)
	}
	f.version = "dev (commit abc)"
	if s := statusJSON(); strings.Contains(s.Sync.Hint, "the release sync held for") {
		t.Errorf("a dev build is told it is the release sync held for: %q", s.Sync.Hint)
	}
}

func TestValidateReportsABadPinOnItsLineAndPassesAMachineThatDiffersFromAGoodOne(t *testing.T) {
	f := exampleRepo(t)
	rig := mustRead(t, filepath.Join(f.repo, "rig.yaml"))
	f.write(f.repo, "rig.yaml", "rig: \"^0.7\"\n"+rig)
	if code := f.run("--repo", f.repo, "validate"); code != 1 || !strings.Contains(f.out.String(), "rig.yaml:1: rig: ^0.7 is not one release") {
		t.Errorf("a range: exit %d, printed:\n%s", code, f.out.String())
	}
	f.write(f.repo, "rig.yaml", "rig: \"0.7.0\"\n"+rig)
	f.expect(0, "--repo", f.repo, "validate")
	if !strings.Contains(f.err.String(), "this machine differs from the pin") {
		t.Errorf("stderr:\n%s", f.err.String())
	}
}
