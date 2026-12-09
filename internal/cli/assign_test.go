package cli_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"

	"github.com/Aquitano/aqt-rig/internal/config"
	"github.com/Aquitano/aqt-rig/internal/rigtest"
)

// A repo whose lab profile links two files from lab/, beside the fixture's main profile.
func withLabProfile(f *fixture) {
	f.t.Helper()
	system, err := config.CurrentOS()
	if err != nil {
		f.t.Fatal(err)
	}
	f.setModule(rigtest.Module{Dir: "lab", Link: rigtest.Paths{{"~/.labrc", "labrc"}, {"~/.toolrc", "toolrc"}}})
	f.setProfiles(map[string]rigtest.Profile{
		"main": {OS: system, Use: []string{"base"}},
		"lab":  {OS: system, Use: []string{"base", "lab"}},
	}, map[config.OS]string{system: "main"})
	f.write(f.repo, "lab/labrc", "lab\n")
	f.write(f.repo, "lab/toolrc", "tool\n")
}

// The hub assigns a profile by pushing machines.yaml. The machine's next sync takes it in and
// applies it unattended, which replaces nothing in the way and names it in status, and
// machine.yaml keeps its profile.
func TestSyncAppliesAnAssignedProfileUnattended(t *testing.T) {
	t.Parallel()
	f := setup(t)
	withLabProfile(f)
	remote := f.withRemote()
	f.write(f.home, ".config/aqt-rig/machine.yaml", "repo: "+filepath.ToSlash(f.repo)+"\nprofile: main\nid: m-7f3a\n")
	f.write(f.home, ".toolrc", "mine\n")
	f.expect(0, "--repo", f.repo, "sync")
	if _, err := os.Lstat(filepath.Join(f.home, ".labrc")); err == nil {
		t.Fatal("main linked a file of lab")
	}

	hub := filepath.Join(t.TempDir(), "hub")
	f.git(f.repo, "clone", "-q", remote, hub)
	f.write(hub, "machines.yaml", "m-91bc: main\nm-7f3a: lab\n")
	f.git(hub, "add", "machines.yaml")
	f.git(hub, "-c", "commit.gpgsign=false", "commit", "-qm", "assign lab")
	f.git(hub, "push", "-q", "origin", "main")

	out := f.expect(0, "--repo", f.repo, "sync")
	if !strings.Contains(out, "profile  lab on") || !strings.Contains(out, "~/.toolrc: a real file is in the way, kept") {
		t.Errorf("sync after the assignment:\n%s", out)
	}
	if data, err := os.ReadFile(filepath.Join(f.home, ".labrc")); err != nil || string(data) != "lab\n" {
		t.Errorf("~/.labrc: %q, %v", data, err)
	}
	if data, _ := os.ReadFile(filepath.Join(f.home, ".toolrc")); string(data) != "mine\n" {
		t.Errorf("the real ~/.toolrc became %q", data)
	}
	if got, err := config.LoadMachine(f.home); err != nil || got.Profile != "main" {
		t.Errorf("machine.yaml: %+v, %v", got, err)
	}
	var assigned struct {
		Machine struct {
			ID            string `json:"id"`
			Profile       string `json:"profile"`
			ProfileSource string `json:"profile_source"`
			Version       string `json:"aqt_rig_version"`
		} `json:"machine"`
		Apply struct {
			InTheWay []string `json:"in_the_way"`
		} `json:"apply"`
	}
	if err := json.Unmarshal([]byte(f.expect(0, "--repo", f.repo, "status", "--json")), &assigned); err != nil {
		t.Fatal(err)
	}
	m := assigned.Machine
	if m.ID != "m-7f3a" || m.Profile != "lab" || m.ProfileSource != "assigned" || m.Version != "1.2.3" ||
		!reflect.DeepEqual(assigned.Apply.InTheWay, []string{filepath.Join(f.home, ".toolrc")}) {
		t.Errorf("status --json after the assignment: %+v", assigned)
	}

	f.write(hub, "machines.yaml", "m-7f3a: lba\n")
	f.git(hub, "-c", "commit.gpgsign=false", "commit", "-qam", "assign a typo")
	f.git(hub, "push", "-q", "origin", "main")
	f.expect(1, "--repo", f.repo, "sync")
	var s struct {
		Sync struct {
			Reason struct {
				Code    string `json:"code"`
				Message string `json:"message"`
			} `json:"reason"`
		} `json:"sync"`
	}
	if err := json.Unmarshal([]byte(f.expect(0, "--repo", f.repo, "status", "--json")), &s); err != nil {
		t.Fatal(err)
	}
	if s.Sync.Reason.Code != "profile-unknown" || !strings.Contains(s.Sync.Reason.Message, "m-7f3a: no profile is called lba; did you mean lab?") {
		t.Errorf("an unknown assigned profile: %+v", s.Sync.Reason)
	}
}

// init keeps the remembered profile in machine.yaml when machines.yaml assigns one. A profile
// given to init is applied now, with a line that the assignment wins at the next sync; without
// one, the assignment wins.
func TestInitKeepsTheRememberedProfileAndNamesAnAssignment(t *testing.T) {
	t.Parallel()
	f := setup(t)
	withLabProfile(f)
	f.write(f.repo, "machines.yaml", "m-7f3a: lab\n")
	f.write(f.home, ".config/aqt-rig/machine.yaml", "repo: "+filepath.ToSlash(f.repo)+"\nprofile: main\nid: m-7f3a\n")
	want := config.Machine{Repo: f.repo, Profile: "main", ID: "m-7f3a"}

	out := f.expect(0, "init", "--profile", "main", "--no-timer")
	if !strings.Contains(out, "machines.yaml assigns this machine (m-7f3a) the profile lab, which the next sync applies instead of main") {
		t.Errorf("init --profile main:\n%s", out)
	}
	if got, err := config.LoadMachine(f.home); err != nil || got != want {
		t.Errorf("machine.yaml after init --profile: %+v, %v", got, err)
	}

	out = f.expect(0, "init", "--no-timer")
	if !strings.Contains(out, "machine  profile lab as machines.yaml assigns") {
		t.Errorf("init:\n%s", out)
	}
	if got, err := config.LoadMachine(f.home); err != nil || got != want {
		t.Errorf("machine.yaml after init: %+v, %v", got, err)
	}
}

// init on a checkout machine.yaml does not remember applies the assigned profile and saves no
// profile, since the remembered one belongs to the other checkout.
func TestInitOnAnotherCheckoutSavesNoProfileWhenAssigned(t *testing.T) {
	t.Parallel()
	f := setup(t)
	withLabProfile(f)
	f.write(f.repo, "machines.yaml", "m-7f3a: lab\n")
	old := t.TempDir()
	f.write(f.home, ".config/aqt-rig/machine.yaml", "repo: "+filepath.ToSlash(old)+"\nprofile: desk\nid: m-7f3a\n")

	f.expect(0, "--repo", f.repo, "init", "--no-timer")
	if got, err := config.LoadMachine(f.home); err != nil || got.Repo != f.repo || got.Profile != "" {
		t.Errorf("machine.yaml after init on another checkout: %+v, %v", got, err)
	}
}

// A hub's install script enrolls a machine that already has a checkout with init's flags alone:
// init writes the id and the URL to machine.yaml and the token to report.token, keeps the checkout
// machine.yaml remembers, and a flag left out keeps what machine.yaml has.
func TestInitEnrollsAMachineAndKeepsItsCheckout(t *testing.T) {
	t.Parallel()
	f := setup(t)
	remote := f.withRemote()
	h := newHub(t)
	f.write(f.home, ".config/aqt-rig/machine.yaml", "repo: "+filepath.ToSlash(f.repo)+"\nprofile: main\n")
	f.write(f.dir, "token", "s3cret\n")

	f.expect(0, "init", remote, "--id", "m-7f3a", "--report-url", h.endpoint, "--report-token-file", "token", "--no-timer")
	if _, err := os.Stat(filepath.Join(f.home, ".dotfiles")); err == nil {
		t.Error("init cloned a second checkout into ~/.dotfiles")
	}
	if got, err := config.LoadMachine(f.home); err != nil || got != (config.Machine{Repo: f.repo, Profile: "main", ID: "m-7f3a", ReportURL: h.endpoint}) {
		t.Errorf("machine.yaml after enrolling: %+v, %v", got, err)
	}
	if got := h.last(t, 1); got.header.Get("Authorization") != "Bearer s3cret" || reportOf(t, got.body).Machine.ID != "m-7f3a" {
		t.Errorf("report after enrolling: %v", got.header)
	}
	if info, err := os.Stat(config.ReportTokenFile(f.home)); err != nil || (runtime.GOOS != "windows" && info.Mode().Perm() != 0o600) {
		t.Errorf("report.token: %v, %v", info, err)
	}

	f.expect(0, "init", "--report-url", h.endpoint+"/v2", "--no-timer")
	want := config.Machine{Repo: f.repo, Profile: "main", ID: "m-7f3a", ReportURL: h.endpoint + "/v2"}
	if got, err := config.LoadMachine(f.home); err != nil || got != want {
		t.Errorf("machine.yaml after a second init: %+v, %v; want %+v", got, err, want)
	}

	f.expect(2, "init", "--id", "my laptop", "--no-timer")
}

// An entry of machines.yaml that is not valid stops only the machine it names: another machine
// still applies its own assignment, and validate lists every bad entry, a repeated id and a merge
// key included.
func TestABadEntryInMachinesYAMLStopsOnlyItsMachine(t *testing.T) {
	t.Parallel()
	f := setup(t)
	withLabProfile(f)
	f.write(f.home, ".config/aqt-rig/machine.yaml", "repo: "+filepath.ToSlash(f.repo)+"\nprofile: main\nid: m-7f3a\n")
	f.write(f.repo, "machines.yaml", "m-7f3a: lab\nother laptop: main\nm-91bc: main\nm-91bc: lab\nbad: {<<: nope}\n")

	if out := f.expect(0, "--repo", f.repo, "apply"); !strings.Contains(out, "profile  lab on") {
		t.Errorf("apply beside bad entries for other machines:\n%s", out)
	}
	out := f.expect(1, "--repo", f.repo, "validate")
	for _, want := range []string{
		"machines.yaml:2: other laptop is not a machine id",
		"machines.yaml:4: m-91bc is assigned again; line 3 assigns it too",
		"machines.yaml:5: bad: expected a single value",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("validate lacks %q:\n%s", want, out)
		}
	}

	f.write(f.home, ".config/aqt-rig/machine.yaml", "repo: "+filepath.ToSlash(f.repo)+"\nprofile: main\nid: m-91bc\n")
	f.expect(1, "--repo", f.repo, "apply")
	if !strings.Contains(f.err.String(), "m-91bc is assigned again") {
		t.Errorf("apply on the machine whose id is repeated:\n%s", f.err.String())
	}
}

// An alias used as a key names no machine, so it neither assigns that machine a profile nor
// repeats its id; validate lists it.
func TestAnAliasInMachinesYAMLAssignsNoMachine(t *testing.T) {
	t.Parallel()
	f := setup(t)
	withLabProfile(f)
	f.write(f.home, ".config/aqt-rig/machine.yaml", "repo: "+filepath.ToSlash(f.repo)+"\nprofile: main\nid: m-7f3a\n")
	f.write(f.repo, "machines.yaml", "other: &m-7f3a main\n*m-7f3a: lab\n")

	if out := f.expect(0, "--repo", f.repo, "apply"); !strings.Contains(out, "profile  main on") {
		t.Errorf("apply took the alias for an assignment:\n%s", out)
	}
	if out := f.expect(1, "--repo", f.repo, "validate"); !strings.Contains(out, "machines.yaml:1: other: an entry is a machine id and a profile, with no anchor or alias") ||
		!strings.Contains(out, "machines.yaml:2: m-7f3a: an entry is a machine id and a profile, with no anchor or alias") {
		t.Errorf("validate does not list the anchor and the alias:\n%s", out)
	}
}

// An anchor on a profile stops the machine the entry names, rather than letting it fall back to
// the profile it remembers.
func TestAnAnchoredProfileStopsItsMachine(t *testing.T) {
	t.Parallel()
	f := setup(t)
	withLabProfile(f)
	f.write(f.home, ".config/aqt-rig/machine.yaml", "repo: "+filepath.ToSlash(f.repo)+"\nprofile: main\nid: m-7f3a\n")
	f.write(f.repo, "machines.yaml", "m-7f3a: &p lab\n")

	f.expect(1, "--repo", f.repo, "apply")
	if !strings.Contains(f.err.String(), "machines.yaml:1: m-7f3a: an entry is a machine id and a profile, with no anchor or alias") {
		t.Errorf("apply with an anchored profile:\n%s", f.err.String())
	}
}

// An entry of machines.yaml without a profile stops the machine it names, rather than letting it
// fall back to the profile it remembers, and validate lists it.
func TestAnEntryWithoutAProfileStopsItsMachine(t *testing.T) {
	t.Parallel()
	f := setup(t)
	f.write(f.home, ".config/aqt-rig/machine.yaml", "repo: "+filepath.ToSlash(f.repo)+"\nprofile: main\nid: m-7f3a\n")
	f.write(f.repo, "machines.yaml", "m-7f3a:\nm-91bc: main\n")

	f.expect(1, "--repo", f.repo, "apply")
	if !strings.Contains(f.err.String(), "machines.yaml:1: m-7f3a: names no profile") {
		t.Errorf("apply with an empty entry:\n%s", f.err.String())
	}
	if out := f.expect(1, "--repo", f.repo, "validate"); !strings.Contains(out, "machines.yaml:1: m-7f3a: names no profile") {
		t.Errorf("validate with an empty entry:\n%s", out)
	}

	f.write(f.home, ".config/aqt-rig/machine.yaml", "repo: "+filepath.ToSlash(f.repo)+"\nprofile: main\nid: m-91bc\n")
	f.expect(0, "--repo", f.repo, "apply")
}

// A machine.yaml that does not parse stops sync before it chooses a profile, so a machine that
// machines.yaml assigns a profile never falls back to the one machine.yaml remembers.
func TestABrokenMachineYAMLStopsSyncRatherThanDropTheAssignment(t *testing.T) {
	t.Parallel()
	f := setup(t)
	withLabProfile(f)
	f.write(f.repo, "machines.yaml", "m-7f3a: lab\n")
	f.committed()
	machineYAML := "repo: " + filepath.ToSlash(f.repo) + "\nprofile: main\nid: m-7f3a\n"
	f.write(f.home, ".config/aqt-rig/machine.yaml", machineYAML)
	f.expect(0, "--repo", f.repo, "sync")
	f.write(f.repo, "notes.md", "a commit the next sync applies\n")
	f.git(f.repo, "add", "notes.md")
	f.git(f.repo, "-c", "commit.gpgsign=false", "commit", "-qm", "notes")

	f.write(f.home, ".config/aqt-rig/machine.yaml", machineYAML+"id: [\n")
	f.expect(1, "--repo", f.repo, "sync")
	if !strings.Contains(f.err.String(), config.MachineFile(f.home)) {
		t.Errorf("sync with a broken machine.yaml does not name it:\n%s", f.err.String())
	}
	if data, err := os.ReadFile(filepath.Join(f.home, ".labrc")); err != nil || string(data) != "lab\n" {
		t.Errorf("sync with a broken machine.yaml left the assigned profile: ~/.labrc %q, %v", data, err)
	}
}
