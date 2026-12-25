package cli_test

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Aquitano/aqt-rig/internal/cli"
	"github.com/Aquitano/aqt-rig/internal/config"
	"github.com/Aquitano/aqt-rig/internal/state"
	"github.com/Aquitano/aqt-rig/internal/status"
)

func TestApplyAndDiffRefuseACheckoutPinnedToAnotherReleaseAndChangeNothing(t *testing.T) {
	t.Parallel()
	f := setup(t)
	f.write(f.repo, "rig.yaml", "rig: \"0.7.0\"\nunknown: true\n")
	for _, args := range [][]string{{"apply"}, {"apply", "--dry-run"}, {"diff"}} {
		out := f.expect(3, append([]string{"--repo", f.repo}, args...)...)
		if !strings.Contains(out, "pins release 0.7.0 and this is release 1.2.3") || !strings.Contains(out, "aqt-rig self-upgrade 0.7.0") {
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

func TestApplyRefusesAReleaseBelowTheMinimumAndAppliesWithOneAtOrAboveIt(t *testing.T) {
	t.Parallel()
	f := setup(t)
	f.write(f.repo, "rig.yaml", "rig: \">=1.3.0\"\n")
	for _, args := range [][]string{{"apply", "--dry-run"}, {"diff"}} {
		out := f.expect(3, append([]string{"--repo", f.repo}, args...)...)
		if !strings.Contains(out, "needs release 1.3.0 or later and this is release 1.2.3") || !strings.Contains(out, "aqt-rig self-upgrade 1.3.0") {
			t.Errorf("aqt-rig %s does not name the minimum and how to install it:\n%s", strings.Join(args, " "), out)
		}
	}
	var s status.Status
	if err := json.Unmarshal([]byte(f.expect(0, "--repo", f.repo, "status", "--json")), &s); err != nil {
		t.Fatal(err)
	}
	if s.Machine.AqtRigPinVerdict != config.PinTooOld || !slices.ContainsFunc(s.Health.Findings, func(f status.Finding) bool { return f.Code == status.RigVersionHeld }) {
		t.Errorf("status --json below the minimum: %+v, %+v", s.Machine, s.Health)
	}
	f.write(f.repo, "rig.yaml", "rig: \">=1.2.0\"\n")
	f.expect(0, "--repo", f.repo, "apply")
}

func TestInitOnACheckoutPinnedToAnotherReleaseSetsNothingUp(t *testing.T) {
	t.Parallel()
	f := setup(t)
	f.machine = newFakeMachine()
	f.write(f.repo, "rig.yaml", "rig: \"0.7.0\"\n")
	out := f.expect(3, "--repo", f.repo, "init", "--profile", "main")
	if !strings.Contains(out, "aqt-rig self-upgrade 0.7.0") || len(f.machine.loaded) > 0 {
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
	t.Parallel()
	f := setup(t)
	f.write(f.repo, "rig.yaml", "rig: \"0.7.0\"\n")
	out := f.expect(0, "--repo", f.repo, "status")
	if !strings.Contains(out, "aqt-rig   1.2.3, and the repo pins 0.7.0") || !strings.Contains(out, "aqt-rig self-upgrade 0.7.0") {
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
	t.Parallel()
	f := setup(t)
	f.version = "0.6.0"
	f.write(f.repo, "rig.yaml", "rig: \"0.6.0\"\n")
	remote := f.withRemote()
	other := filepath.Join(t.TempDir(), "other")
	f.git(f.repo, "clone", "-q", remote, other)
	f.write(other, "rig.yaml", "rig: \"0.7.0\"\n")
	f.git(other, "commit", "-qam", "chore: pin aqt-rig 0.7.0")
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
	if out := f.expect(0, "--repo", f.repo, "status"); !strings.Contains(out, "0.6.0, and the repo pins 0.7.0") || !strings.Contains(out, "aqt-rig self-upgrade 0.7.0") {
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
	t.Parallel()
	f := exampleRepo(t)
	rig := mustRead(t, filepath.Join(f.repo, "rig.yaml"))
	f.write(f.repo, "rig.yaml", "rig: \"^0.7\"\n"+rig)
	if code := f.run("--repo", f.repo, "validate"); code != 1 || !strings.Contains(f.out.String(), "rig.yaml:1: rig: ^0.7 is not one release") {
		t.Errorf("a range: exit %d, printed:\n%s", code, f.out.String())
	}
	f.write(f.repo, "rig.yaml", "rig: \"0.9.0\"\n"+rig)
	f.expect(0, "--repo", f.repo, "validate")
	if !strings.Contains(f.err.String(), "this machine differs from the pin") {
		t.Errorf("stderr:\n%s", f.err.String())
	}
}

// releases is a GitHub that has the versions, the last of which is the latest.
func releases(t *testing.T, versions ...string) func(*cli.System) {
	t.Helper()
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Host == "github.com" && r.URL.Path == "/Aquitano/aqt-rig/releases/latest" {
			http.Redirect(w, r, "https://github.com/Aquitano/aqt-rig/releases/tag/v"+versions[len(versions)-1], http.StatusFound)
			return
		}
		for _, version := range versions {
			if r.Host == "github.com" && r.URL.Path == "/Aquitano/aqt-rig/releases/download/v"+version+"/checksums.txt" {
				_, _ = w.Write([]byte("abc  aqt-rig_" + version + "_linux_amd64.tar.gz\n"))
				return
			}
		}
		http.NotFound(w, r)
	}))
	t.Cleanup(server.Close)
	client := server.Client()
	transport := client.Transport.(*http.Transport).Clone()
	transport.DialContext = func(ctx context.Context, network, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, network, server.Listener.Addr().String())
	}
	transport.TLSClientConfig.ServerName = "example.com"
	client.Transport = transport
	return func(sys *cli.System) { sys.HTTP = client }
}

func TestPinWritesTheReleaseIntoRigYAMLAndKeepsTheRest(t *testing.T) {
	t.Parallel()
	f := exampleRepo(t)
	f.configure = releases(t, "0.7.0", "1.2.3")
	path := filepath.Join(f.repo, "rig.yaml")
	before := mustRead(t, path)
	read := func() string { return mustRead(t, path) }

	f.expect(0, "--repo", f.repo, "pin", "0.7.0", "--dry-run")
	if read() != before || !strings.Contains(f.out.String(), `would add rig: "0.7.0" to rig.yaml`) {
		t.Errorf("a dry run wrote rig.yaml, or did not say what it would write:\n%s", f.out.String())
	}
	f.expect(0, "--repo", f.repo, "pin", "0.7.0")
	if read() != before+"rig: \"0.7.0\"\n" {
		t.Errorf("rig.yaml after pin 0.7.0:\n%s", read())
	}
	f.expect(0, "--repo", f.repo, "pin", "--json")
	if read() != before+"rig: \"1.2.3\"\n" || !strings.Contains(f.out.String(), `"pin": "1.2.3"`) {
		t.Errorf("pin without a version did not pin this release, 1.2.3:\n%s\n%s", read(), f.out.String())
	}

	f.expect(0, "--repo", f.repo, "pin", "--min", "0.7.0")
	if read() != before+"rig: \">=0.7.0\"\n" {
		t.Errorf("rig.yaml after pin --min 0.7.0:\n%s", read())
	}
	f.expect(0, "--repo", f.repo, "pin", "--min")
	if read() != before+"rig: \">=1.2.3\"\n" {
		t.Errorf("pin --min without a version did not pin this release as the minimum:\n%s", read())
	}
	f.expect(2, "--repo", f.repo, "pin", "--min", "0.5.0")
	if read() != before+"rig: \">=1.2.3\"\n" || !strings.Contains(f.err.String(), "releases before 0.6.0 cannot read a minimum pin") {
		t.Errorf("pin --min 0.5.0 wrote rig.yaml, or did not say why it refused:\n%s\n%s", read(), f.err.String())
	}
	f.expect(2, "--repo", f.repo, "pin", ">=0.5.0")
	if read() != before+"rig: \">=1.2.3\"\n" {
		t.Errorf("pin >=0.5.0 wrote rig.yaml:\n%s", read())
	}

	pinned := read()
	f.expect(1, "--repo", f.repo, "pin", "0.9.9")
	if read() != pinned || !strings.Contains(f.err.String(), "0.9.9 has no release") {
		t.Errorf("a version without a release: rig.yaml\n%s\nstderr: %s", read(), f.err.String())
	}
	f.expect(2, "--repo", f.repo, "pin", "v0.7.0")
	f.expect(2, "--repo", f.repo, "pin", "")
	f.version = "dev (commit abc)"
	f.expect(2, "--repo", f.repo, "pin")
	if read() != pinned {
		t.Errorf("a refused pin wrote rig.yaml:\n%s", read())
	}
}

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// While pin asks whether the release exists, the owner may save rig.yaml, and the machine may have
// no connection.
func TestPinKeepsAnEditMadeMeanwhileAndNeverCallsAReleaseMissingOffline(t *testing.T) {
	t.Parallel()
	f := exampleRepo(t)
	path := filepath.Join(f.repo, "rig.yaml")
	edited := mustRead(t, path) + "# mine\n"
	online := releases(t, "0.7.0")
	f.configure = func(sys *cli.System) {
		online(sys)
		next := sys.HTTP.Transport
		sys.HTTP = &http.Client{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
			if err := os.WriteFile(path, []byte(edited), 0o600); err != nil {
				return nil, err
			}
			return next.RoundTrip(r)
		})}
	}
	f.once = "the test edits rig.yaml while Go asks for the release"
	f.expect(1, "--repo", f.repo, "pin", "0.7.0")
	f.once = ""
	if got := mustRead(t, path); got != edited || !strings.Contains(f.err.String(), "rig.yaml changed meanwhile") {
		t.Errorf("rig.yaml:\n%s\nstderr: %s", got, f.err.String())
	}
	f.configure = func(sys *cli.System) {
		sys.HTTP = &http.Client{Transport: roundTrip(func(*http.Request) (*http.Response, error) { return nil, errors.New("no route to host") })}
	}
	f.expect(1, "--repo", f.repo, "pin", "0.7.0")
	if said := f.err.String(); strings.Contains(said, "has no release") || !strings.Contains(said, "cannot tell whether aqt-rig 0.7.0 is released") {
		t.Errorf("offline: %s", said)
	}
}
