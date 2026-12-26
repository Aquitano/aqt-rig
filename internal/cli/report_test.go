package cli_test

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"

	"github.com/Aquitano/aqt-rig/internal/config"
	"github.com/Aquitano/aqt-rig/internal/lock"
	"github.com/Aquitano/aqt-rig/internal/rigtest"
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

// reportOf is the status a report sent, which must be what status --json prints.
func reportOf(t *testing.T, data []byte) status.Status {
	t.Helper()
	if !strings.HasSuffix(string(data), "}\n") {
		t.Fatalf("the report is not what status --json prints:\n%s", data)
	}
	return decoded[status.Status](t, data)
}

func (f *fixture) reportingTo(h *hub) {
	f.t.Helper()
	f.write(f.home, ".config/aqt-rig/machine.yaml", "repo: "+filepath.ToSlash(f.repo)+"\nprofile: main\nid: m-7f3a\nreport: {url: '"+h.endpoint+"'}\n")
	f.write(f.home, ".config/aqt-rig/report.token", "s3cret\n")
}

// A sync that stops blocked and one whose config does not load both report, with the status as
// the body; a dry run and a run that finds the lock held do not.
func TestEverySyncReportsWhateverStateItEndsIn(t *testing.T) {
	t.Parallel()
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
		t.Errorf("report after a blocked sync: %+v, %+v", body.Machine, body.Sync)
	}

	f.git(f.repo, "checkout", "-q", "main")
	f.setProfiles(map[string]rigtest.Profile{"main": {OS: "bsd", Use: []string{"base"}}}, nil)
	f.git(f.repo, "commit", "-qam", "break the profiles")
	f.expect(1, "--repo", f.repo, "sync")
	got = h.last(t, 2)
	body := reportOf(t, got.body)
	if got.header.Get("X-Aqt-Rig-Source") != "manual" || body.Sync.Reason == nil || body.Sync.Reason.Code != "config-invalid" || !strings.Contains(body.Files.Error, "bsd is none of") {
		t.Errorf("report after a sync whose config does not load: %s %+v, %+v", got.header.Get("X-Aqt-Rig-Source"), body.Sync, body.Files)
	}

	f.expect(1, "--repo", f.repo, "apply", "--dry-run")
	h.last(t, 2)
}

// A machine whose checkout lost its rig.yaml still reports, and the status says so.
func TestASyncThatFindsNoRepoStillReports(t *testing.T) {
	t.Parallel()
	f := setup(t)
	h := newHub(t)
	f.reportingTo(h)
	if err := os.Remove(filepath.Join(f.repo, "rig.yaml")); err != nil {
		t.Fatal(err)
	}

	f.expect(1, "sync")
	if body := reportOf(t, h.last(t, 1).body); !strings.Contains(body.Files.Error, "has no rig.yaml") {
		t.Errorf("report after a sync that found no repo: %+v", body.Files)
	}
}

// A command on another repo, valid or not, sends no report, so the hub never mistakes it for
// this machine's checkout.
func TestACommandOnAnotherRepoSendsNoReport(t *testing.T) {
	t.Parallel()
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
	t.Parallel()
	f := setup(t)
	f.committed()
	h := newHub(t)
	f.reportingTo(h)
	f.expect(0, "--repo", f.repo, "apply")

	f.write(f.repo, "machines.yaml", "m-7f3a: lba\n")
	f.expect(1, "--repo", f.repo, "apply")
	if body := reportOf(t, h.last(t, 2).body); !strings.Contains(body.Apply.Error, "no profile is called lba") {
		t.Errorf("report after an apply that could not choose a profile: %+v", body.Apply)
	}
}

// A report that fails is one line, in sync.log too for sync, and a status line, and changes no
// exit code.
func TestAFailedReportChangesNoExitCode(t *testing.T) {
	t.Parallel()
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

// init reports after its apply, so the hub sees a machine from its enrollment on.
func TestInitReports(t *testing.T) {
	t.Parallel()
	f := setup(t)
	f.committed()
	h := newHub(t)
	f.reportingTo(h)

	f.expect(0, "init", "--no-timer")
	got := h.last(t, 1)
	if body := reportOf(t, got.body); got.header.Get("X-Aqt-Rig-Event") != "init" || body.Machine.ID != "m-7f3a" || body.Apply.Error != "" {
		t.Errorf("report after init: %s %+v, %+v", got.header.Get("X-Aqt-Rig-Event"), body.Machine, body.Apply)
	}
}

// A report whose status cannot be collected, here because the saved state does not parse, still
// tells the hub which machine it is and why.
func TestAReportWithoutAStatusSaysWhy(t *testing.T) {
	t.Parallel()
	f := setup(t)
	f.committed()
	h := newHub(t)
	f.reportingTo(h)
	f.write(state.Open(f.home).Dir(), "state.json", "{")

	f.expect(1, "--repo", f.repo, "apply")
	data := h.last(t, 1).body
	if body := decoded[status.Uncollected](t, data); body.SchemaVersion != status.SchemaVersion ||
		body.Machine.ID != "m-7f3a" || body.Machine.AqtRigVersion != "1.2.3" || !strings.Contains(body.Error, "unexpected end of JSON input") {
		t.Errorf("report without a status:\n%s", data)
	}
}

// init reports even when machine.yaml cannot be read once it is done, here because a step
// writes a broken file over it: the hub learns which machine it is and why.
func TestInitReportsWhyWhenMachineYAMLCannotBeReadAfterIt(t *testing.T) {
	t.Parallel()
	f := setup(t)
	base := f.config.Modules[0]
	base.Install = []rigtest.Step{{Name: "break", Check: "false", Run: `echo 'repo: [' > "$HOME/.config/aqt-rig/machine.yaml"`}}
	f.setModule(base)
	f.committed()
	h := newHub(t)
	f.reportingTo(h)

	f.run("init", "--no-timer")
	data := h.last(t, 1).body
	if body := decoded[status.Uncollected](t, data); body.Machine.ID != "m-7f3a" || !strings.Contains(body.Error, "machine.yaml") {
		t.Errorf("init report with an unreadable machine.yaml:\n%s", data)
	}
}

// A dotfiles manager keeps the settings of a machine behind links, which may be there before the files.
func TestInitWritesItsSettingsWhereALinkLeads(t *testing.T) {
	const token = "s3cret"
	vault := func(f *fixture, name string) string { return filepath.Join(f.home, "vault", name) }
	folder := func(f *fixture, path string) {
		f.t.Helper()
		if err := os.MkdirAll(path, 0o700); err != nil {
			f.t.Fatal(err)
		}
	}
	link := func(f *fixture, to, at string) {
		f.t.Helper()
		folder(f, filepath.Dir(at))
		if err := os.Symlink(filepath.FromSlash(to), at); err != nil {
			f.t.Skipf("no links here: %v", err)
		}
	}
	// Each gets the settings file, which it makes a link, and returns where that leads, or nothing when
	// nothing may be written.
	scenarios := map[string]func(f *fixture, file, name string) string{
		"to a file": func(f *fixture, file, name string) string {
			link(f, "../../vault/"+name, file)
			f.write(f.home, "vault/"+name, "id: was\n")
			if err := os.Chmod(vault(f, name), 0o644); err != nil {
				f.t.Fatal(err)
			}
			return vault(f, name)
		},
		"to a file that is not there yet": func(f *fixture, file, name string) string {
			link(f, "../../vault/"+name, file)
			folder(f, filepath.Join(f.home, "vault"))
			return vault(f, name)
		},
		"through links in other folders": func(f *fixture, file, name string) string {
			folder(f, filepath.Join(f.home, "vault"))
			link(f, "../vault", filepath.Join(f.home, "store", "deep"))
			link(f, "../../first/"+name, file)
			link(f, filepath.Join(f.home, "store", "deep", name), filepath.Join(f.home, "first", name))
			return vault(f, name)
		},
		"to the folder above a link": func(f *fixture, file, name string) string {
			folder(f, filepath.Join(f.home, "vault"))
			folder(f, filepath.Join(f.home, "first"))
			folder(f, filepath.Join(f.home, "store", "first"))
			link(f, "../vault", filepath.Join(f.home, "store", "deep"))
			link(f, "../../store/deep/../first/"+name, file)
			if runtime.GOOS == "windows" {
				return filepath.Join(f.home, "store", "first", name)
			}
			// The folder above store/deep is the one above vault.
			return filepath.Join(f.home, "first", name)
		},
		"into a folder that is not there": func(f *fixture, file, name string) string {
			link(f, "../../vault/"+name, file)
			return ""
		},
		"to itself": func(f *fixture, file, name string) string {
			link(f, name, file)
			return ""
		},
		"to a folder": func(f *fixture, file, _ string) string {
			folder(f, filepath.Join(f.home, "vault"))
			link(f, "../../vault", file)
			return ""
		},
	}
	// Such a text names a folder, whatever stands there, and cleaning it would name the file.
	for _, end := range []string{"/.", "/", "/.."} {
		scenarios["to a file as if it were a folder, with "+end] = func(f *fixture, file, name string) string {
			link(f, "../../vault/"+name+end, file)
			f.write(f.home, "vault/"+name, "someone else's")
			return ""
		}
		scenarios["to a missing file as if it were a folder, with "+end] = func(f *fixture, file, name string) string {
			link(f, "../../vault/"+name+end, file)
			folder(f, filepath.Join(f.home, "vault"))
			return ""
		}
	}
	for scenario, prepare := range scenarios {
		for _, name := range []string{"report.token", "machine.yaml"} {
			t.Run(name+" "+scenario, func(t *testing.T) {
				f := setup(t)
				f.committed()
				f.write(f.dir, "token", token+"\n")
				file := filepath.Join(f.home, ".config", "aqt-rig", name)
				to := prepare(f, file, name)
				if name == "report.token" {
					f.write(f.home, ".config/aqt-rig/machine.yaml", "id: was\n")
				}
				was, err := os.Readlink(file)
				if err != nil {
					t.Fatal(err)
				}
				args, want := []string{"--repo", f.repo, "init", "--no-timer", "--id", "new"}, "id: new\n"
				if name == "report.token" {
					args, want = []string{"--repo", f.repo, "init", "--no-timer", "--report-token-file", "token"}, token+"\n"
				}
				behind := func() string {
					entries, err := os.ReadDir(filepath.Join(f.home, "vault"))
					data, _ := os.ReadFile(vault(f, name))
					return fmt.Sprintf("%v %v %q", entries, errors.Is(err, fs.ErrNotExist), data)
				}
				before := behind()
				code := f.run(args...)
				if said := f.out.String() + f.err.String(); strings.Contains(said, token) {
					t.Errorf("init shows the token:\n%s", said)
				}
				if now, err := os.Readlink(file); err != nil || now != was {
					t.Errorf("the link leads to %q, %v, and before to %q", now, err, was)
				}
				if to == "" {
					if code != 1 || !strings.Contains(f.err.String(), file) {
						t.Errorf("exit %d, want 1 with the name of the file:\n%s", code, f.err.String())
					}
					// init reads this one first. Windows has no words of its own for a folder.
					if folder := scenario == "to a folder" && name == "machine.yaml"; folder && !strings.Contains(f.err.String(), "cannot be read: is a directory") {
						t.Errorf("init does not say that the link leads to a folder:\n%s", f.err.String())
					}
					if after := behind(); after != before {
						t.Errorf("init left %s behind the link, and before there was %s", after, before)
					}
					return
				}
				data, err := os.ReadFile(to)
				if code != 0 || err != nil || !strings.Contains(string(data), want) {
					t.Errorf("exit %d, and %s holds %q, %v:\n%s", code, to, data, err, f.err.String())
				}
				if through, err := os.ReadFile(file); err != nil || !bytes.Equal(through, data) {
					t.Errorf("the link shows %q, %v, and %s holds %q", through, err, to, data)
				}
				if info, err := os.Stat(to); runtime.GOOS != "windows" && (err != nil || info.Mode().Perm() != 0o600) {
					t.Errorf("%s has %v, %v, want 0600", to, info, err)
				}
			})
		}
	}
}

// init that finds another run holding the lock enrolls nothing and sends no report.
func TestInitWhileAnotherRunHoldsTheLockWritesAndSendsNothing(t *testing.T) {
	t.Parallel()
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
	for _, path := range []string{config.MachineFile(f.home), config.ReportTokenFile(f.home)} {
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
