package cli_test

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"go.yaml.in/yaml/v4"

	"github.com/Aquitano/aqt-rig/internal/config"
	"github.com/Aquitano/aqt-rig/internal/lock"
	"github.com/Aquitano/aqt-rig/internal/state"
	"github.com/Aquitano/aqt-rig/internal/status"
	rigsync "github.com/Aquitano/aqt-rig/internal/sync"
)

type received struct {
	header http.Header
	body   []byte
}

// hub is a report URL on this machine that keeps what it receives and answers with code.
type hub struct {
	mu      sync.Mutex
	reports []received
	code    int
	// during runs while a report arrives.
	during   func()
	server   *httptest.Server
	endpoint string
}

func newHub(t *testing.T) *hub {
	t.Helper()
	h := &hub{code: http.StatusNoContent}
	h.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		if h.during != nil {
			h.during()
		}
		h.mu.Lock()
		defer h.mu.Unlock()
		h.reports = append(h.reports, received{r.Header.Clone(), body})
		w.WriteHeader(h.code)
	}))
	t.Cleanup(h.server.Close)
	h.endpoint = h.server.URL + "/api/report"
	return h
}

func (h *hub) last(t *testing.T, want int) received {
	t.Helper()
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.reports) != want {
		t.Fatalf("%d reports arrived, want %d", len(h.reports), want)
	}
	return h.reports[want-1]
}

type reportBody struct {
	Machine struct {
		ID string `json:"id"`
	} `json:"machine"`
	Sync struct {
		State  string `json:"state"`
		Reason struct {
			Code string `json:"code"`
		} `json:"reason"`
	} `json:"sync"`
	Apply struct {
		Error string `json:"error"`
	} `json:"apply"`
	Files struct {
		Error string `json:"error"`
	} `json:"files"`
	Report struct {
		Error string `json:"error"`
	} `json:"report"`
}

func reportOf(t *testing.T, data []byte) reportBody {
	t.Helper()
	var body reportBody
	if err := json.Unmarshal(data, &body); err != nil || !strings.HasSuffix(string(data), "}\n") {
		t.Fatalf("the report is not what status --json prints: %v\n%s", err, data)
	}
	return body
}

func (f *fixture) reportingTo(h *hub) {
	f.t.Helper()
	f.write(f.home, ".config/aqt-rig/machine.yaml", "repo: "+filepath.ToSlash(f.repo)+"\nprofile: main\n")
	f.write(f.home, ".config/aqt-rig/fleet.yaml", "id: m-7f3a\nreport: {url: '"+h.endpoint+"'}\n")
	f.write(f.home, ".config/aqt-rig/report.token", "s3cret\n")
}

// A sync that stops blocked and one whose config does not load both report, with the status as
// the body; a dry run and a run that finds the lock held do not.
func TestEverySyncReportsWhateverStateItEndsIn(t *testing.T) {
	f := setup(t)
	f.withRemote()
	h := newHub(t)
	h.during = func() {
		held, err := lock.Take(rigsync.LockFile(state.Open(f.home)))
		if err != nil {
			t.Errorf("the run lock is held while the report is sent: %v", err)
			return
		}
		_ = held.Release()
	}
	f.reportingTo(h)

	f.expect(0, "--repo", f.repo, "sync", "--dry-run")
	f.git(f.repo, "checkout", "-q", "-b", "wip")
	f.expect(3, "--repo", f.repo, "sync", "--scheduled")
	got := h.last(t, 1)
	for name, want := range map[string]string{
		"Content-Type": "application/json", "Authorization": "Bearer s3cret", "User-Agent": "aqt-rig/1.2.3",
		"X-Aqt-Rig-Event": "sync", "X-Aqt-Rig-Source": "scheduled",
	} {
		if got.header.Get(name) != want {
			t.Errorf("%s: %q, want %q", name, got.header.Get(name), want)
		}
	}
	if body := reportOf(t, got.body); body.Sync.State != "blocked" || body.Machine.ID != "m-7f3a" {
		t.Errorf("report after a blocked sync: %+v", body)
	}

	f.git(f.repo, "checkout", "-q", "main")
	f.write(f.repo, "rig.yaml", "profiles:\n  main: {os: bsd, include: [base]}\n")
	f.git(f.repo, "-c", "commit.gpgsign=false", "commit", "-qam", "break the profiles")
	f.expect(1, "--repo", f.repo, "sync")
	got = h.last(t, 2)
	body := reportOf(t, got.body)
	if got.header.Get("X-Aqt-Rig-Source") != "manual" || body.Sync.Reason.Code != "config-invalid" || !strings.Contains(body.Files.Error, "bsd is none of") {
		t.Errorf("report after a sync whose config does not load: %s %+v", got.header.Get("X-Aqt-Rig-Source"), body)
	}

	f.expect(1, "--repo", f.repo, "apply", "--dry-run")
	h.last(t, 2)
}

// A machine whose checkout lost its rig.yaml still reports, and the status says so.
func TestASyncThatFindsNoRepoStillReports(t *testing.T) {
	f := setup(t)
	h := newHub(t)
	f.reportingTo(h)
	if err := os.Remove(filepath.Join(f.repo, "rig.yaml")); err != nil {
		t.Fatal(err)
	}

	f.expect(1, "sync")
	if body := reportOf(t, h.last(t, 1).body); !strings.Contains(body.Files.Error, "has no rig.yaml") {
		t.Errorf("report after a sync that found no repo: %+v", body)
	}
}

// A command on another repo, valid or not, sends no report, so the hub never mistakes it for
// this machine's checkout.
func TestACommandOnAnotherRepoSendsNoReport(t *testing.T) {
	f := setup(t)
	h := newHub(t)
	f.reportingTo(h)
	f.expect(0, "apply")
	h.last(t, 1)

	f.expect(1, "--repo", f.t.TempDir(), "apply")
	other := setup(t)
	f.expect(0, "--repo", other.repo, "apply")
	h.last(t, 1)
}

// An apply that stops before it starts, on an assigned profile the repo does not declare, reports
// that stop instead of the apply before it.
func TestAnApplyThatCannotChooseAProfileReportsWhy(t *testing.T) {
	f := setup(t)
	f.committed()
	h := newHub(t)
	f.reportingTo(h)
	f.expect(0, "--repo", f.repo, "apply")

	f.write(f.repo, "machines.yaml", "m-7f3a: lba\n")
	f.expect(1, "--repo", f.repo, "apply")
	if body := reportOf(t, h.last(t, 2).body); !strings.Contains(body.Apply.Error, "no profile is called lba") {
		t.Errorf("report after an apply that could not choose a profile: %+v", body)
	}
}

// A report that fails is one line, in sync.log too for sync, and a status line, and changes no
// exit code.
func TestAFailedReportChangesNoExitCode(t *testing.T) {
	f := setup(t)
	f.committed()
	h := newHub(t)
	h.code = http.StatusInternalServerError
	f.reportingTo(h)

	out := f.expect(0, "--repo", f.repo, "apply")
	if !strings.Contains(out, "report   failed: "+h.endpoint+" answered 500 Internal Server Error") {
		t.Errorf("apply with a failing report:\n%s", out)
	}
	if got := h.last(t, 1); got.header.Get("X-Aqt-Rig-Event") != "apply" {
		t.Errorf("event: %q", got.header.Get("X-Aqt-Rig-Event"))
	}
	if out := f.expect(0, "--repo", f.repo, "status"); !strings.Contains(out, "report    failed, just now: "+h.endpoint+" answered 500") {
		t.Errorf("status after a failed report:\n%s", out)
	}
	if body := reportOf(t, []byte(f.expect(0, "--repo", f.repo, "status", "--json"))); !strings.Contains(body.Report.Error, "answered 500") {
		t.Errorf("status --json after a failed report: %+v", body.Report)
	}

	f.expect(0, "--repo", f.repo, "sync")
	if log, _ := os.ReadFile(status.SyncLog(state.Open(f.home))); !strings.Contains(string(log), "report   failed: "+h.endpoint+" answered 500") {
		t.Errorf("sync.log after a failed report:\n%s", log)
	}

	h.code = http.StatusOK
	f.expect(0, "--repo", f.repo, "apply")
	if out := f.expect(0, "--repo", f.repo, "status"); strings.Contains(out, "report ") {
		t.Errorf("status after a report that arrived:\n%s", out)
	}
}

// An enrolled machine keeps its id and report URL in fleet.yaml, so machine.yaml holds only the
// keys every aqt-rig version reads, also after init rewrites it.
func TestAnEnrolledMachineYAMLHoldsOnlyRepoAndProfile(t *testing.T) {
	f := setup(t)
	f.committed()
	h := newHub(t)
	f.reportingTo(h)

	f.expect(0, "init", "--no-timer")
	f.expect(0, "apply")
	if body := reportOf(t, h.last(t, 2).body); body.Machine.ID != "m-7f3a" {
		t.Errorf("report from an enrolled machine: %+v", body)
	}
	data, err := os.ReadFile(filepath.Join(f.home, ".config", "aqt-rig", "machine.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	var keys map[string]any
	if err := yaml.Unmarshal(data, &keys); err != nil || len(keys) != 2 || keys["repo"] == nil || keys["profile"] != "main" {
		t.Errorf("machine.yaml after init on an enrolled machine:\n%s", data)
	}
}

// A fleet.yaml with a bad id and an http URL to another machine fails only the report: status and
// sync go on, the report is not sent, and status and validate say why.
func TestABadFleetSettingFailsOnlyTheReport(t *testing.T) {
	f := setup(t)
	f.committed()
	f.write(f.home, ".config/aqt-rig/machine.yaml", "repo: "+filepath.ToSlash(f.repo)+"\nprofile: main\n")
	f.write(f.home, ".config/aqt-rig/fleet.yaml", "id: my laptop\nreport: {url: 'http://hub.example/api/report'}\n")
	fleet := filepath.Join(f.home, ".config", "aqt-rig", "fleet.yaml")
	problem := fleet + ":1: id: my laptop is not a machine id"

	reportOf(t, []byte(f.expect(0, "--repo", f.repo, "status", "--json")))
	if out := f.expect(0, "--repo", f.repo, "sync"); !strings.Contains(out, "report   failed: "+problem) {
		t.Errorf("sync with a bad fleet.yaml:\n%s", out)
	}
	if body := reportOf(t, []byte(f.expect(0, "--repo", f.repo, "status", "--json"))); !strings.Contains(body.Report.Error, problem) {
		t.Errorf("status --json after a sync with a bad fleet.yaml: %+v", body.Report)
	}
	out := f.expect(1, "--repo", f.repo, "validate")
	for _, want := range []string{problem, fleet + ":2: report: url: http://hub.example/api/report is http to another machine"} {
		if !strings.Contains(out, want) {
			t.Errorf("validate with a bad fleet.yaml lacks %q:\n%s", want, out)
		}
	}
}

// init reports after its apply, so the hub sees a machine from its enrollment on.
func TestInitReports(t *testing.T) {
	f := setup(t)
	f.committed()
	h := newHub(t)
	f.reportingTo(h)

	f.expect(0, "init", "--no-timer")
	got := h.last(t, 1)
	if body := reportOf(t, got.body); got.header.Get("X-Aqt-Rig-Event") != "init" || body.Machine.ID != "m-7f3a" || body.Apply.Error != "" {
		t.Errorf("report after init: %s %+v", got.header.Get("X-Aqt-Rig-Event"), body)
	}
}

// A report whose status cannot be collected, here because the saved state does not parse, still
// tells the hub which machine it is and why.
func TestAReportWithoutAStatusSaysWhy(t *testing.T) {
	f := setup(t)
	f.committed()
	h := newHub(t)
	f.reportingTo(h)
	f.write(state.Open(f.home).Dir(), "state.json", "{")

	f.expect(1, "--repo", f.repo, "apply")
	var body struct {
		SchemaVersion int `json:"schema_version"`
		Machine       struct {
			ID      string `json:"id"`
			Version string `json:"aqt_rig_version"`
		} `json:"machine"`
		Error string `json:"error"`
	}
	data := h.last(t, 1).body
	if err := json.Unmarshal(data, &body); err != nil || body.SchemaVersion != status.SchemaVersion ||
		body.Machine.ID != "m-7f3a" || body.Machine.Version != "1.2.3" || !strings.Contains(body.Error, "unexpected end of JSON input") {
		t.Errorf("report without a status: %v\n%s", err, data)
	}
}

// init reports even when machine.yaml cannot be read once it is done, here because the profile
// links a broken file over it: the hub learns which machine it is and why.
func TestInitReportsWhyWhenMachineYAMLCannotBeReadAfterIt(t *testing.T) {
	f := setup(t)
	f.write(f.repo, "base/config.yaml", "generate: {~/.npmrc: npmrc.template, ~/.gitconfig: gitconfig.template}\nlink: {~/.config/aqt-rig/machine.yaml: machine.yaml}\n")
	f.write(f.repo, "base/machine.yaml", "repo: [\n")
	f.committed()
	h := newHub(t)
	f.reportingTo(h)

	f.run("init", "--no-timer")
	var body struct {
		Machine struct {
			ID string `json:"id"`
		} `json:"machine"`
		Error string `json:"error"`
	}
	data := h.last(t, 1).body
	if err := json.Unmarshal(data, &body); err != nil || body.Machine.ID != "m-7f3a" || !strings.Contains(body.Error, "machine.yaml") {
		t.Errorf("init report with an unreadable machine.yaml: %v\n%s", err, data)
	}
}

// init that finds another run holding the lock enrolls nothing and sends no report.
func TestInitWhileAnotherRunHoldsTheLockWritesAndSendsNothing(t *testing.T) {
	f := setup(t)
	f.committed()
	h := newHub(t)
	f.write(f.dir, "token", "s3cret\n")
	held, err := lock.Take(rigsync.LockFile(state.Open(f.home)))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = held.Release() }()

	f.expect(1, "--repo", f.repo, "init", "--id", "m-7f3a", "--report-url", h.endpoint, "--report-token-file", "token", "--no-timer")
	for _, path := range []string{config.FleetFile(f.home), config.ReportTokenFile(f.home)} {
		if _, err := os.Stat(path); err == nil {
			t.Errorf("init that waited for the lock wrote %s", path)
		}
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.reports) != 0 {
		t.Errorf("init that waited for the lock sent %d reports", len(h.reports))
	}
}
