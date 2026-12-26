package worker

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Aquitano/aqt-rig/internal/lock"
)

func TestScheduledWorkerOutlastsAStartupProbeButExcludesDuplicates(t *testing.T) {
	folder := t.TempDir()
	path := filepath.Join(folder, "worker.json.lock")
	probe, err := lock.Take(path)
	if err != nil {
		t.Fatal(err)
	}
	held, err := scheduledLock(path, func(time.Duration) {
		if err := probe.Release(); err != nil {
			t.Fatal(err)
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = held.Release() }()
	delays := 0
	wait := func(time.Duration) { delays++ }
	if _, err := scheduledLock(path, wait); !errors.Is(err, lock.ErrHeld) || delays != 3 {
		t.Fatalf("duplicate worker: %v after %d delays", err, delays)
	}
	if _, err := scheduledLock(filepath.Join(path, "child"), wait); err == nil || errors.Is(err, lock.ErrHeld) || delays != 3 {
		t.Fatalf("lock error: %v after %d delays", err, delays)
	}
}

func TestReloadWaitsForEnrollmentAndKeepsTheLastJobConnection(t *testing.T) {
	home := t.TempDir()
	file := filepath.Join(home, "worker.json")
	w := worker{file: file, home: home, active: map[string]activeJob{}}
	write := func(name, value string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(home, name), []byte(value), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("worker.json", `{"url":"https://hub.example","tokenFile":"~/report.token","projects":{"demo":{"repo":"repo","jobs":{"test":{"command":["go","test"]}}}}}`)
	if err := w.reload(); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("before enrollment: %v", err)
	}
	write("report.token", "first\n")
	if err := w.reload(); err != nil {
		t.Fatal(err)
	}
	if w.cfg.Projects["demo"].Repo != filepath.Join(home, "repo") || w.cfg.Slots != 1 {
		t.Fatal("did not apply the config defaults")
	}
	w.active["job"] = activeJob{}
	write("worker.json", `{"url":"https://hub.example","tokenFile":"report.token","slots":3}`)
	if err := w.reload(); err != nil || w.cfg.Slots != 3 || len(w.cfg.Projects) != 0 {
		t.Fatalf("hot reload: %v", err)
	}
	write("report.token", "second")
	if err := w.reload(); err == nil || w.api.token != "first" {
		t.Fatal("switched tokens with a job still running")
	}
	delete(w.active, "job")
	if err := w.reload(); err != nil || w.api.token != "second" {
		t.Fatalf("did not switch after draining: %v", err)
	}
	if err := os.Remove(file); err != nil {
		t.Fatal(err)
	}
	if err := w.pass(t.Context()); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("released config: %v", err)
	}
}

func TestGoWorkerCannotUseAManagedPolicyEvenWhenTheMarkerIsDamaged(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	file := filepath.Join(home, "rig-worker.json")
	writeFile(t, file, `{"url":"https://hub.example","tokenFile":"token"}`)
	writeFile(t, filepath.Join(home, "token"), "machine")
	w := worker{home: home, file: file}
	if err := w.reload(); err != nil {
		t.Fatal(err)
	}
	writeFile(t, file+".activation", "{")
	if err := Check(file, home); err == nil || !strings.Contains(err.Error(), "--managed") {
		t.Fatalf("check accepted a managed config: %v", err)
	}
	if err := w.reload(); err == nil || !strings.Contains(err.Error(), "--managed") {
		t.Fatalf("reloaded a managed config: %v", err)
	}
	s := Service{Home: home, File: file}
	for _, action := range []Action{Status, Install} {
		if err := s.Manage(t.Context(), action); err == nil || !strings.Contains(err.Error(), "--managed") {
			t.Fatalf("service %s: %v", action, err)
		}
	}
}

func TestADrainingWorkerSettlesItsPendingClaimAndStartsNoOther(t *testing.T) {
	var ids []string
	server := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/worker/claim" || r.Header.Get("Authorization") != "Bearer machine" {
			t.Errorf("unexpected claim %s", r.URL.Path)
		}
		var body struct{ RequestID string }
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
		}
		ids = append(ids, body.RequestID)
		switch len(ids) {
		case 1, 2, 3:
			rw.WriteHeader(http.StatusBadGateway)
		case 4:
			rw.WriteHeader(http.StatusBadRequest)
		default:
			_, _ = io.WriteString(rw, "null")
		}
	}))
	defer server.Close()
	w := worker{api: client{url: server.URL, token: "machine"}, cfg: settings{Slots: 1}, nextBeat: time.Now().Add(beatInterval)}
	if err := w.claim(t.Context(), reply{}); err == nil {
		t.Fatal("expected a lost claim reply")
	}
	w.draining = true
	for range 3 {
		_ = w.claim(t.Context(), reply{})
	}
	if len(ids) != 5 || ids[0] == "" || len(slices.Compact(ids)) != 1 {
		t.Fatalf("claim IDs %v, want five requests with one ID", ids)
	}
}

func TestOutputRetriesKeepTheirSequenceAndOnlyThePendingTail(t *testing.T) {
	var parts []part
	server := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		var p part
		if err := json.NewDecoder(r.Body).Decode(&p); err != nil {
			t.Error(err)
		}
		parts = append(parts, p)
		if len(parts) == 1 {
			rw.WriteHeader(http.StatusBadGateway)
			return
		}
		_, _ = io.WriteString(rw, `{"cancel":false}`)
	}))
	defer server.Close()
	api := client{url: server.URL}
	out := output{part: part{Sequence: 1}}
	_, _ = out.Write([]byte("first\x00\xe2"))
	if err := out.flush(t.Context(), api, "job", func() {}, false); err == nil {
		t.Fatal("expected a failed delivery")
	}
	_, _ = out.Write([]byte("\x82\xac"))
	for range 2 {
		if err := out.flush(t.Context(), api, "job", func() {}, false); err != nil {
			t.Fatal(err)
		}
	}
	tail := strings.Repeat("x", 512<<10-1) + "!"
	_, _ = out.Write([]byte("discard" + tail[:len(tail)-1]))
	_, _ = out.Write([]byte("!"))
	if err := out.flush(t.Context(), api, "job", func() {}, true); err != nil {
		t.Fatal(err)
	}
	server.Close()
	if len(parts) < 4 || parts[0] != parts[1] || parts[0].Log != "first" || parts[2].Log != "€" {
		t.Fatal("retry or split UTF-8 changed the log")
	}
	var got strings.Builder
	for i, p := range parts[3:] {
		if !p.Publishing || p.Sequence != i+3 || len(p.Log) > 60_000 {
			t.Fatalf("invalid part %d", i)
		}
		got.WriteString(p.Log)
	}
	if got.String() != tail {
		t.Fatalf("wrong pending tail (%d bytes)", got.Len())
	}
}

func TestFailedPowerProbeKeepsAnExistingBatteryReservation(t *testing.T) {
	var s sample
	s.updatePower(nil, nil)
	if s.Battery != nil {
		t.Fatal("reported a battery on a machine without a reading")
	}
	s.updatePower(powerLabel(true, 57))
	s.updatePower(nil, nil)
	if s.Battery == nil || !*s.Battery || s.Power != nil {
		t.Fatal("a failed probe must keep the reservation and clear the stale percentage")
	}
	s.updatePower(powerLabel(false, 58))
	if s.Battery == nil || *s.Battery {
		t.Fatal("a confirmed AC reading did not release the reservation")
	}
}

func TestBatteryReservationRefreshesPowerBetweenSensorScans(t *testing.T) {
	w := worker{cfg: settings{Volume: t.TempDir()}, scanAt: time.Now().Add(time.Minute)}
	w.metrics.nextIO, w.metrics.nextSensors = w.scanAt, w.scanAt
	w.metrics.Power = new("previous reading")
	w.metrics.run = func(_ context.Context, name string, _ ...string) ([]byte, error) {
		if name != "pmset" {
			t.Errorf("unexpected sensor command %s", name)
		}
		return []byte("Battery Power 57%"), nil
	}
	if err := w.refresh(t.Context()); err != nil {
		t.Fatal(err)
	}
	if p := w.info.Sample.Power; p == nil || *p != "previous reading" {
		t.Fatal("monitoring alone refreshed the cached power reading")
	}
	w.info.Offers = []offer{{Project: "demo"}}
	if err := w.refresh(t.Context()); err != nil {
		t.Fatal(err)
	}
	if p := w.info.Sample.Power; p != nil && *p == "previous reading" {
		t.Fatal("advertised work with an old power reading")
	}
}

func TestMissingVolumeStillRenewsAndCancelsActiveWork(t *testing.T) {
	home := t.TempDir()
	server := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		var h heartbeat
		if err := json.NewDecoder(r.Body).Decode(&h); err != nil {
			t.Error(err)
		}
		if r.URL.Path != "/api/worker/heartbeat" || !slices.Equal(h.Active, []string{"job"}) || h.Offers == nil || len(h.Offers) != 0 || h.Sample.Volume != "Home" {
			t.Errorf("unexpected update %s: %+v", r.URL.Path, h)
		}
		_, _ = io.WriteString(rw, `{"cancel":["job"],"reserved":false}`)
	}))
	defer server.Close()
	w := worker{file: filepath.Join(home, "worker.json"), home: home}
	config := fmt.Sprintf(`{"url":%q,"tokenFile":"token","slots":2,"volume":"missing"}`, server.URL)
	if err := os.WriteFile(w.file, []byte(config), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, "token"), []byte("machine"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := w.reload(); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	timer := time.AfterFunc(time.Hour, cancel)
	defer timer.Stop()
	w.active = map[string]activeJob{"job": {cancel: cancel, watchdog: timer}}
	w.scanAt = time.Now().Add(time.Minute)
	w.info = heartbeat{Sample: sample{Volume: "Home"}, Offers: []offer{{Project: "demo"}}}
	w.metrics.OS = "windows"
	if err := w.pass(t.Context()); err == nil || !strings.Contains(err.Error(), "read disk") || ctx.Err() == nil {
		t.Fatalf("volume error %v, job cancellation %v", err, ctx.Err())
	}
}

func writeFile(t *testing.T, path, data string) {
	t.Helper()
	if err := os.WriteFile(path+".new", []byte(data), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(path+".new", path); err != nil {
		t.Fatal(err)
	}
}

func gitRepo(t *testing.T, files int) (string, string) {
	t.Helper()
	repo := t.TempDir()
	run := func(args ...string) string {
		t.Helper()
		out, err := git(t.Context(), repo, args...)
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	run("init", "-q")
	for i := range files {
		writeFile(t, filepath.Join(repo, fmt.Sprintf("file-%d.txt", i)), "content\n")
	}
	run("add", "-A")
	run("-c", "user.name=test", "-c", "user.email=test@example.test", "-c", "commit.gpgsign=false", "commit", "-q", "--allow-empty", "-m", "base")
	return repo, run("rev-parse", "HEAD")
}

// runWorker starts Run against hub with its own executable file, and returns that file and
// what Run returns.
func runWorker(t *testing.T, hub http.HandlerFunc, settings string) (string, <-chan error) {
	t.Helper()
	home := t.TempDir()
	server := httptest.NewServer(hub)
	t.Cleanup(server.Close)
	binary := filepath.Join(home, "argus-worker")
	writeFile(t, binary, "first build")
	writeFile(t, filepath.Join(home, "token"), "machine")
	file := filepath.Join(home, "worker.json")
	writeFile(t, file, fmt.Sprintf(`{"url":%q,"tokenFile":"token","onBattery":true%s}`, server.URL, settings))
	ctx, cancel := context.WithCancel(t.Context())
	sensors := func(context.Context, string, ...string) ([]byte, error) { return nil, errors.New("no sensors") }
	done, exited := make(chan error, 1), make(chan struct{})
	go func() {
		done <- Run(ctx, file, home, "test", binary, sensors)
		close(exited)
	}()
	// Windows cannot remove the home folder while Run holds its lock file there.
	t.Cleanup(func() {
		cancel()
		<-exited
	})
	return binary, done
}

func waitForRun(t *testing.T, done <-chan error) {
	t.Helper()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("the worker kept running after its executable was replaced")
	}
}

func waitFor(t *testing.T, event <-chan struct{}, what string) {
	t.Helper()
	select {
	case <-event:
	case <-time.After(20 * time.Second):
		t.Fatal(what)
	}
}

func skipWhereAWorkerNeverDrains(t *testing.T) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("install on Windows stops the worker before it replaces the file")
	}
}

func TestAReplacedWorkerFinishesItsJobClaimsNothingAndExits(t *testing.T) {
	skipWhereAWorkerNeverDrains(t)
	t.Parallel()
	repo, head := gitRepo(t, 0)
	var mu sync.Mutex
	claims := 0
	finishing, drained, release := make(chan struct{}), make(chan struct{}), make(chan struct{})
	var drainedOnce, finishingOnce sync.Once
	binary, done := runWorker(t, func(rw http.ResponseWriter, r *http.Request) {
		switch path.Base(r.URL.Path) {
		case "heartbeat":
			var h heartbeat
			if err := json.NewDecoder(r.Body).Decode(&h); err != nil {
				t.Error(err)
			}
			if h.Slots == 1 && len(h.Active) == 1 {
				drainedOnce.Do(func() { close(drained) })
			}
			_, _ = io.WriteString(rw, `{"cancel":[],"reserved":false}`)
		case "claim":
			mu.Lock()
			claims++
			first := claims == 1
			mu.Unlock()
			if !first {
				_, _ = io.WriteString(rw, "null")
				return
			}
			fmt.Fprintf(rw, `{"id":"00000000-0000-4000-8000-000000000001","project":"demo","task":"other","commit":%q}`, head)
		case "output":
			_, _ = io.WriteString(rw, `{"cancel":false}`)
		case "finish":
			finishingOnce.Do(func() { close(finishing) })
			select {
			case <-release:
			case <-r.Context().Done():
			}
			rw.WriteHeader(http.StatusNoContent)
		}
	}, fmt.Sprintf(`,"slots":2,"projects":{"demo":{"repo":%q,"jobs":{"test":{"command":["go","test"]}}}}`, repo))
	waitFor(t, finishing, "the job never finished")
	writeFile(t, binary, "second build")
	waitFor(t, drained, "the worker did not report itself full while its job ran")
	close(release)
	waitForRun(t, done)
	mu.Lock()
	defer mu.Unlock()
	if claims != 2 {
		t.Fatalf("%d claims, want the job and one empty claim before the replacement", claims)
	}
}

func TestAnIdleReplacedWorkerExitsAtItsNextPass(t *testing.T) {
	skipWhereAWorkerNeverDrains(t)
	t.Parallel()
	beat := make(chan struct{}, 8)
	binary, done := runWorker(t, func(rw http.ResponseWriter, r *http.Request) {
		if path.Base(r.URL.Path) != "heartbeat" {
			t.Errorf("unexpected request %s", r.URL.Path)
		}
		beat <- struct{}{}
		_, _ = io.WriteString(rw, `{"cancel":[],"reserved":false}`)
	}, "")
	waitFor(t, beat, "the worker sent no heartbeat")
	writeFile(t, binary, "second build")
	waitForRun(t, done)
}

func TestAJobHandedOutTwiceStartsOnce(t *testing.T) {
	var finished atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		switch path.Base(r.URL.Path) {
		case "claim":
			_, _ = io.WriteString(rw, `{"id":"00000000-0000-4000-8000-000000000001","project":"demo","task":"test","commit":"`+strings.Repeat("a", 40)+`"}`)
		case "output":
			_, _ = io.WriteString(rw, `{"cancel":false}`)
		case "finish":
			finished.Add(1)
			rw.WriteHeader(http.StatusNoContent)
		}
	}))
	defer server.Close()
	w := worker{api: client{url: server.URL}, cfg: settings{Slots: 2}, active: map[string]activeJob{}, done: make(chan string, 2), nextBeat: time.Now().Add(beatInterval)}
	if err := w.claim(t.Context(), reply{}); err == nil || !strings.Contains(err.Error(), "already started") {
		t.Fatalf("second assignment of a running job: %v", err)
	}
	w.completed(<-w.done)
	if err := w.claim(t.Context(), reply{}); err == nil || !strings.Contains(err.Error(), "already started") {
		t.Fatalf("second assignment of a finished job: %v", err)
	}
	server.Close()
	if n := finished.Load(); n != 1 {
		t.Fatalf("the hub got %d finish requests, want 1", n)
	}
}

func TestAJobWhoseLastOutputIsLostStillFinishes(t *testing.T) {
	var result completion
	server := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		switch path.Base(r.URL.Path) {
		case "output":
			rw.WriteHeader(http.StatusBadRequest)
		case "finish":
			if err := json.NewDecoder(r.Body).Decode(&result); err != nil {
				t.Error(err)
			}
			rw.WriteHeader(http.StatusNoContent)
		}
	}))
	defer server.Close()
	job := &assignment{ID: "00000000-0000-4000-8000-000000000001", Project: "demo", Task: "test"}
	if err := (client{url: server.URL}).perform(t.Context(), settings{}, job); err != nil {
		t.Fatal(err)
	}
	if result.State != failed || result.Error == nil || !strings.HasPrefix(*result.Error, "Output is incomplete") {
		t.Fatalf("finished with %+v", result)
	}
}

func TestAJobCancelledWhileItsCheckoutIsPreparedLeavesNothingBehind(t *testing.T) {
	repo, head := gitRepo(t, 2000)
	jobs := filepath.Join(t.TempDir(), "jobs")
	cfg := settings{jobs: jobs, Projects: map[string]project{"demo": {Repo: repo, Jobs: map[string]recipe{"test": {Command: []string{"git", "--version"}}}}}}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	result := make(chan completion, 1)
	go func() {
		result <- execute(ctx, cfg, &assignment{Project: "demo", Task: "test", Commit: head}, &output{})
	}()
	for {
		if checkout, err := filepath.Glob(filepath.Join(jobs, "*", "work", ".git")); err != nil || len(checkout) != 0 {
			break
		}
		select {
		case got := <-result:
			t.Fatalf("job ended before its checkout appeared: %+v", got)
		case <-time.After(time.Millisecond):
		}
	}
	cancel()
	if got := <-result; got.State != cancelled {
		t.Fatalf("job ended with %+v", got)
	}
	if entries, err := os.ReadDir(jobs); err != nil || len(entries) != 0 {
		t.Fatalf("job folder left behind: %v %v", entries, err)
	}
	if info, err := os.Stat(jobs); err != nil || runtime.GOOS != "windows" && info.Mode().Perm() != 0o700 {
		t.Fatalf("the folder of job folders: %v %v", info.Mode(), err)
	}
}

func runJob(t *testing.T, repo, commit string, command ...string) (completion, string) {
	t.Helper()
	cfg := settings{jobs: t.TempDir(), Projects: map[string]project{"demo": {Repo: repo, Jobs: map[string]recipe{"test": {Command: command}}}}}
	out := &output{}
	result := execute(t.Context(), cfg, &assignment{Project: "demo", Task: "test", Commit: commit}, out)
	return result, out.take(true)
}

func TestTheConfigAndRefsAJobWritesStayOutOfTheRepository(t *testing.T) {
	repo, head := gitRepo(t, 1)
	for _, command := range [][]string{{"git", "config", "core.fsmonitor", "planted"}, {"git", "update-ref", "refs/tags/planted", "HEAD"}} {
		if result, log := runJob(t, repo, head, command...); result.State != succeeded {
			t.Fatalf("%v: %+v\n%s", command, result, log)
		}
	}
	if _, err := git(t.Context(), repo, "config", "--local", "--get", "core.fsmonitor"); err == nil {
		t.Error("the job's config reached the repository")
	}
	if _, err := git(t.Context(), repo, "rev-parse", "--verify", "--quiet", "refs/tags/planted"); err == nil {
		t.Error("the job's tag reached the repository")
	}
	if _, err := os.Stat(filepath.Join(repo, ".git", "worktrees")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the job registered a worktree: %v", err)
	}
}

func TestAJobChecksOutACommitThatNoRefOfTheRepositoryNames(t *testing.T) {
	repo, _ := gitRepo(t, 1)
	if _, err := git(t.Context(), repo, "-c", "user.name=test", "-c", "user.email=test@example.test", "-c", "commit.gpgsign=false", "commit", "-q", "--allow-empty", "-m", "loose"); err != nil {
		t.Fatal(err)
	}
	loose, err := git(t.Context(), repo, "rev-parse", "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := git(t.Context(), repo, "reset", "-q", "--soft", "HEAD~1"); err != nil {
		t.Fatal(err)
	}
	result, log := runJob(t, repo, loose, "git", "rev-parse", "HEAD")
	if result.State != succeeded || !strings.Contains(log, loose) {
		t.Fatalf("%+v\n%s", result, log)
	}
}

func TestAWorkerRemovesTheJobFoldersALastRunLeftOnItsVolume(t *testing.T) {
	home := t.TempDir()
	file := filepath.Join(home, "worker.json")
	writeFile(t, filepath.Join(home, "token"), "machine")
	writeFile(t, file, `{"url":"https://hub.example","tokenFile":"token","volume":"disk"}`)
	jobs := filepath.Join(home, "disk", ".argus-jobs")
	other := filepath.Join(jobs, "another-config", "job-1")
	left := filepath.Join(jobFolders(filepath.Join(home, "disk"), file), "job-1")
	active := filepath.Join(filepath.Dir(left), "job-still-running")
	cache := filepath.Join(left, "work", "pkg", "mod")
	for _, dir := range []string{cache, other, active} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	writeFile(t, filepath.Join(active, ".aqt-rig-active"), "")
	writeFile(t, filepath.Join(active, "work"), "still running")
	writeFile(t, filepath.Join(left, ".aqt-rig-done"), "")
	if err := os.WriteFile(filepath.Join(cache, "go.mod"), nil, 0o400); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(cache, 0o500); err != nil {
		t.Fatal(err)
	}
	w := worker{file: file, home: home, active: map[string]activeJob{}}
	if err := w.reload(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(left); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the job folder the last run left: %v", err)
	}
	if _, err := os.Stat(other); err != nil {
		t.Errorf("the job folder of a worker with another config: %v", err)
	}
	if data, err := os.ReadFile(filepath.Join(active, "work")); err != nil || string(data) != "still running" {
		t.Errorf("a job may have outlived its worker: %q, %v", data, err)
	}
}

func TestAJobKeepsItsFolderMarkedUntilItEnds(t *testing.T) {
	repo, commit := gitRepo(t, 1)
	jobs := t.TempDir()
	err := inCheckout(t.Context(), jobs, project{Repo: repo}, &assignment{Commit: commit}, func(work string) error {
		_, err := os.Stat(filepath.Join(filepath.Dir(work), ".aqt-rig-active"))
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	if left, err := os.ReadDir(jobs); err != nil || len(left) != 0 {
		t.Fatalf("after the job: %v, %v", left, err)
	}
}

// passes runs count passes of a worker against hub, each with a scan, and calls before(i) ahead of pass i.
func passes(t *testing.T, hub http.HandlerFunc, settings string, count int, before func(int)) {
	t.Helper()
	home := t.TempDir()
	server := httptest.NewServer(hub)
	t.Cleanup(server.Close)
	writeFile(t, filepath.Join(home, "token"), "machine")
	w := worker{
		file: filepath.Join(home, "worker.json"), home: home, active: map[string]activeJob{},
		metrics: collector{run: func(context.Context, string, ...string) ([]byte, error) { return nil, errors.New("no sensors") }},
	}
	writeFile(t, w.file, fmt.Sprintf(`{"url":%q,"tokenFile":"token"%s}`, server.URL, settings))
	for i := range count {
		before(i)
		w.scanAt = time.Time{}
		if err := w.pass(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
}

func TestAnUnchangedInventoryGoesAsItsDigestWhileTheHubHoldsIt(t *testing.T) {
	agent := t.TempDir()
	skill := filepath.Join(agent, "skills", "review", "SKILL.md")
	if err := os.MkdirAll(filepath.Dir(skill), 0o700); err != nil {
		t.Fatal(err)
	}
	var sent []string
	held, answers := "", true
	settings := fmt.Sprintf(`,"agents":{"Claude":{"instructions":%q,"skills":%q}}`, filepath.Join(agent, "AGENTS.md"), filepath.Join(agent, "skills"))
	passes(t, func(rw http.ResponseWriter, r *http.Request) {
		var h heartbeat
		if err := json.NewDecoder(r.Body).Decode(&h); err != nil {
			t.Error(err)
		}
		switch {
		case h.InventoryError != "":
			sent = append(sent, "error")
		case h.Inventory != nil:
			sent = append(sent, (*h.Inventory)[0].Skills[0].Hash[:7])
			held = h.InventoryDigest
		default:
			sent = append(sent, "digest")
		}
		if answers && h.InventoryDigest != "" {
			fmt.Fprintf(rw, `{"cancel":[],"reserved":false,"inventoryDigest":%q}`, held)
			return
		}
		_, _ = io.WriteString(rw, `{"cancel":[],"reserved":false}`)
	}, settings, 10, func(i int) {
		switch i {
		case 0:
			writeFile(t, skill, "first")
		case 2:
			held = "restored"
		case 4:
			writeFile(t, skill, "second")
		case 5:
			if err := os.Remove(skill); err != nil {
				t.Fatal(err)
			}
			if err := os.Mkdir(skill, 0o700); err != nil {
				t.Fatal(err)
			}
		case 6:
			if err := os.Remove(skill); err != nil {
				t.Fatal(err)
			}
			writeFile(t, skill, "second")
		case 7:
			answers = false
		}
	})
	want := []string{"fe4f02a", "digest", "digest", "fe4f02a", "2147e41", "error", "digest", "digest", "2147e41", "2147e41"}
	if !slices.Equal(sent, want) {
		t.Fatalf("inventories sent %q, want %q", sent, want)
	}
}

func TestAnInventoryLeavesOutSkillsWhoseNameTheHubRefuses(t *testing.T) {
	skills := t.TempDir()
	names := []string{"review", strings.Repeat("a", 201)}
	if runtime.GOOS != "windows" {
		names = append(names, "  ")
	}
	for _, name := range names {
		if err := os.Mkdir(filepath.Join(skills, name), 0o700); err != nil {
			t.Fatal(err)
		}
		writeFile(t, filepath.Join(skills, name, "SKILL.md"), name)
	}
	items, err := observe(t.Context(), map[string]agent{"Claude": {Instructions: filepath.Join(skills, "AGENTS.md"), Skills: skills}})
	if err != nil {
		t.Fatal(err)
	}
	if len(items[0].Skills) != 1 || items[0].Skills[0].Name != "review" {
		t.Fatalf("skills %+v, want review alone", items[0].Skills)
	}
}

func TestAWorkerClaimsOnlyWhenItsHubHasQueuedWorkHoldsClaimsOrDoesNotSay(t *testing.T) {
	repo, _ := gitRepo(t, 0)
	replies := []string{`,"queued":false`, `,"queued":true`, ``, `,"queued":false,"claimWait":4`}
	var requests []string
	passes(t, func(rw http.ResponseWriter, r *http.Request) {
		requests = append(requests, path.Base(r.URL.Path))
		if path.Base(r.URL.Path) == "claim" {
			_, _ = io.WriteString(rw, "null")
			return
		}
		fmt.Fprintf(rw, `{"cancel":[],"reserved":false%s}`, replies[0])
		replies = replies[1:]
	}, fmt.Sprintf(`,"onBattery":true,"projects":{"demo":{"repo":%q,"jobs":{"test":{"command":["go","test"]}}}}`, repo), 4, func(int) {})
	if want := []string{"heartbeat", "heartbeat", "claim", "heartbeat", "claim", "heartbeat", "claim"}; !slices.Equal(requests, want) {
		t.Fatalf("requests %q, want %q", requests, want)
	}
}

func TestAClaimWaitsOnlyForTheWholeSecondsLeftBeforeTheNextHeartbeat(t *testing.T) {
	var waits []int
	server := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		switch path.Base(r.URL.Path) {
		case "claim":
			var body claimRequest
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Error(err)
			}
			waits = append(waits, body.Wait)
			if len(waits) > 1 {
				_, _ = io.WriteString(rw, "null")
				return
			}
			time.Sleep(time.Second)
			_, _ = io.WriteString(rw, `{"id":"00000000-0000-4000-8000-000000000001","project":"demo","task":"test","commit":"`+strings.Repeat("a", 40)+`"}`)
		case "output":
			_, _ = io.WriteString(rw, `{"cancel":false}`)
		case "finish":
			rw.WriteHeader(http.StatusNoContent)
		}
	}))
	defer server.Close()
	w := worker{api: client{url: server.URL}, cfg: settings{Slots: 2}, active: map[string]activeJob{}, done: make(chan string, 1), nextBeat: time.Now().Add(3 * time.Second)}
	if err := w.claim(t.Context(), reply{ClaimWait: 4}); err != nil {
		t.Fatal(err)
	}
	w.completed(<-w.done)
	if !slices.Equal(waits, []int{2, 1}) || time.Now().After(w.nextBeat) {
		t.Fatalf("claims waited %v s, want 2 s and then the 1 s left before the next heartbeat", waits)
	}
}

func TestAClaimThatCannotWaitStillEndsByTheNextHeartbeat(t *testing.T) {
	var waits []int
	server := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		var body claimRequest
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
		}
		waits = append(waits, body.Wait)
		<-r.Context().Done()
	}))
	w := worker{api: client{url: server.URL}, cfg: settings{Slots: 1}, active: map[string]activeJob{}, nextBeat: time.Now().Add(1200 * time.Millisecond)}
	err := w.claim(t.Context(), reply{ClaimWait: 4})
	late := time.Since(w.nextBeat)
	server.Close()
	if !errors.Is(err, context.DeadlineExceeded) || !slices.Equal(waits, []int{0}) {
		t.Fatalf("a stalled claim sent with waits %v ended with %v, want one claim without a wait that ends at the deadline", waits, err)
	}
	if late > time.Second {
		t.Fatalf("the stalled claim ended %v after the next heartbeat was due", late)
	}
}

func TestAJobThatEndsBetweenHeartbeatsIsFollowedByAClaimBeforeTheNextHeartbeat(t *testing.T) {
	repo, head := gitRepo(t, 0)
	var mu sync.Mutex
	var requests []string
	claims := 0
	refilled := make(chan struct{})
	runWorker(t, func(rw http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		switch path.Base(r.URL.Path) {
		case "heartbeat":
			requests = append(requests, "heartbeat")
			_, _ = io.WriteString(rw, `{"cancel":[],"reserved":false,"queued":false,"claimWait":4}`)
		case "claim":
			var body claimRequest
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Error(err)
			}
			requests = append(requests, fmt.Sprintf("claim waiting %t", body.Wait > 0))
			claims++
			switch claims {
			case 1:
				fmt.Fprintf(rw, `{"id":"00000000-0000-4000-8000-000000000001","project":"demo","task":"other","commit":%q}`, head)
				return
			case 2:
				close(refilled)
			}
			_, _ = io.WriteString(rw, "null")
		case "output":
			_, _ = io.WriteString(rw, `{"cancel":false}`)
		case "finish":
			rw.WriteHeader(http.StatusNoContent)
		}
	}, fmt.Sprintf(`,"projects":{"demo":{"repo":%q,"jobs":{"test":{"command":["go","test"]}}}}`, repo))
	waitFor(t, refilled, "the worker sent no claim after its job ended")
	mu.Lock()
	defer mu.Unlock()
	if want := []string{"heartbeat", "claim waiting true", "claim waiting true"}; !slices.Equal(requests, want) {
		t.Fatalf("requests %q, want %q", requests, want)
	}
}

func TestAJobFetchesFromTheOriginOfTheRepositoryAndSeesNoneOfItsOtherConfig(t *testing.T) {
	repo, head := gitRepo(t, 1)
	absolute := t.TempDir()
	origins := map[string]string{
		"https://git.example/demo.git": "https://git.example/demo.git",
		"git@git.example:demo.git":     "git@git.example:demo.git",
		absolute:                       absolute,
		"../upstream.git":              filepath.Join(filepath.Dir(repo), "upstream.git"),
		"sibling.git":                  filepath.Join(repo, "sibling.git"),
	}
	if _, err := git(t.Context(), repo, "config", "argus.private", "secret"); err != nil {
		t.Fatal(err)
	}
	for origin, want := range origins {
		if _, err := git(t.Context(), repo, "config", "remote.origin.url", origin); err != nil {
			t.Fatal(err)
		}
		if result, log := runJob(t, repo, head, "git", "remote", "get-url", "origin"); result.State != succeeded || !strings.Contains(log, want+"\n") {
			t.Fatalf("the origin of the clone for %s: %+v\n%s", origin, result, log)
		}
	}
	if result, log := runJob(t, repo, head, "git", "config", "--get", "argus.private"); result.State == succeeded {
		t.Fatalf("the clone read the repository's config: %s", log)
	}
}

func TestAJobOfARepositoryWithoutOriginHasNoRemote(t *testing.T) {
	repo, head := gitRepo(t, 1)
	result, log := runJob(t, repo, head, "git", "remote", "-v")
	if result.State != succeeded || strings.Contains(log, "origin") {
		t.Fatalf("%+v\n%s", result, log)
	}
}

func TestAJobComparesAgainstTheOriginTheRepositoryLastFetched(t *testing.T) {
	repo, fetched := gitRepo(t, 1)
	commit := []string{"-c", "user.name=test", "-c", "user.email=test@example.test", "-c", "commit.gpgsign=false", "commit", "-q", "--allow-empty", "-m", "local"}
	for _, args := range [][]string{
		{"remote", "add", "origin", "https://git.example/demo.git"},
		{"update-ref", "refs/remotes/origin/Fix\u00a0", fetched},
		{"symbolic-ref", "refs/remotes/origin/HEAD", "refs/remotes/origin/Fix\u00a0"},
		{"branch", "local-only"},
		commit,
	} {
		if _, err := git(t.Context(), repo, args...); err != nil {
			t.Fatal(err)
		}
	}
	head, err := git(t.Context(), repo, "rev-parse", "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	result, log := runJob(t, repo, head, "git", "for-each-ref", "--format=%(refname) %(objectname) %(symref)", "refs/remotes/")
	want := fmt.Sprintf("refs/remotes/origin/Fix\u00a0 %s \nrefs/remotes/origin/HEAD %s refs/remotes/origin/Fix\u00a0\n", fetched, fetched)
	if result.State != succeeded || !strings.Contains(log, want) || strings.Count(log, "refs/remotes/") != 3 {
		t.Fatalf("the tracking refs of the clone: %+v\n%s", result, log)
	}
}

func TestAnIdleWorkerWithdrawsItsOffersWhileItsVolumeCannotHoldJobFolders(t *testing.T) {
	repo, _ := gitRepo(t, 0)
	home := t.TempDir()
	var requests []string
	var offered string
	server := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		if path.Base(r.URL.Path) == "claim" {
			requests = append(requests, "claim")
			_, _ = io.WriteString(rw, "null")
			return
		}
		var h heartbeat
		if err := json.NewDecoder(r.Body).Decode(&h); err != nil {
			t.Error(err)
		}
		requests = append(requests, fmt.Sprintf("%d offers", len(h.Offers)))
		if len(h.Offers) > 0 {
			offered = h.Offers[0].Head
		}
		_, _ = io.WriteString(rw, `{"cancel":[],"reserved":false,"queued":true}`)
	}))
	defer server.Close()
	writeFile(t, filepath.Join(home, "token"), "machine")
	for _, volume := range []string{"good", "bad"} {
		if err := os.Mkdir(filepath.Join(home, volume), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	blocker := filepath.Join(home, "bad", ".argus-jobs")
	writeFile(t, blocker, "a file where the folder belongs")
	w := worker{
		file: filepath.Join(home, "worker.json"), home: home, active: map[string]activeJob{},
		metrics: collector{run: func(context.Context, string, ...string) ([]byte, error) { return nil, errors.New("no sensors") }},
	}
	configure := func(volume string) {
		writeFile(t, w.file, fmt.Sprintf(`{"url":%q,"tokenFile":"token","onBattery":true,"volume":%q,"projects":{"demo":{"repo":%q,"jobs":{"test":{"command":["go","test"]}}}}}`, server.URL, volume, repo))
	}
	configure("good")
	if err := w.pass(t.Context()); err != nil {
		t.Fatal(err)
	}
	configure("bad")
	if err := w.pass(t.Context()); err == nil || !strings.Contains(err.Error(), "cannot hold job folders") {
		t.Fatalf("a pass on a volume without room for job folders: %v", err)
	}
	if _, err := git(t.Context(), repo, "-c", "user.name=test", "-c", "user.email=test@example.test", "-c", "commit.gpgsign=false", "commit", "-q", "--allow-empty", "-m", "while the volume was down"); err != nil {
		t.Fatal(err)
	}
	head, err := git(t.Context(), repo, "rev-parse", "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(blocker); err != nil {
		t.Fatal(err)
	}
	if err := w.pass(t.Context()); err != nil {
		t.Fatalf("a pass once the volume holds job folders again: %v", err)
	}
	if want := []string{"1 offers", "claim", "0 offers", "1 offers", "claim"}; !slices.Equal(requests, want) || offered != head {
		t.Fatalf("requests %q offering %s, want %q offering %s", requests, offered, want, head)
	}
}
