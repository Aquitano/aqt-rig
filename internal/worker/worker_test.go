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
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/gofrs/flock"
)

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

func TestClaimRetriesAreIdempotentAndRespectDraining(t *testing.T) {
	home := t.TempDir()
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
		if len(ids) <= 3 {
			rw.WriteHeader(http.StatusBadGateway)
			return
		}
		if len(ids) == 4 {
			rw.WriteHeader(http.StatusBadRequest)
			return
		}
		_, _ = io.WriteString(rw, "null")
	}))
	defer server.Close()
	path := filepath.Join(home, "drain")
	w := worker{api: client{url: server.URL, token: "machine"}, cfg: settings{Slots: 1}, drain: flock.New(path), busy: flock.New(filepath.Join(home, "busy"))}
	drain := flock.New(path)
	if err := drain.Lock(); err != nil {
		t.Fatal(err)
	}
	if err := w.claim(t.Context(), false); err != nil || len(ids) != 0 {
		t.Fatalf("claimed while draining: %v", err)
	}
	if err := drain.Unlock(); err != nil {
		t.Fatal(err)
	}
	if err := w.claim(t.Context(), false); err == nil || !w.busy.Locked() || w.requestID == "" {
		t.Fatal("released an unresolved claim")
	}
	if err := drain.Lock(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = drain.Unlock() }()
	deadline := w.replayUntil
	if err := w.claim(t.Context(), false); err == nil || w.replayUntil != deadline || !w.busy.Locked() {
		t.Fatal("a failed replay changed the deadline or released the busy lock")
	}
	if err := w.claim(t.Context(), false); err != nil {
		t.Fatal(err)
	}
	server.Close()
	if len(ids) != 5 || ids[0] == "" || len(slices.Compact(ids)) != 1 || w.requestID != "" || w.busy.Locked() {
		t.Fatalf("claim IDs %v or lock retained", ids)
	}
	w.requestID, w.replayUntil = "expired", time.Now().Add(-time.Second)
	if err := w.claim(t.Context(), false); !errors.Is(err, context.DeadlineExceeded) || w.requestID != "" || w.busy.Locked() {
		t.Fatalf("expired claim blocked the drain: %v", err)
	}
}

func TestUninstallSkipsForegroundWorkerWhenServiceIsAbsent(t *testing.T) {
	home := t.TempDir()
	file := filepath.Join(home, "worker.json")
	s := Service{File: file, Home: home, Managed: true}
	s.Run = func(context.Context, string, ...string) ([]byte, error) { return nil, nil }
	for _, suffix := range []string{".lock", ".busy", ".drain"} {
		held := flock.New(file + suffix)
		if err := held.Lock(); err != nil {
			t.Fatal(err)
		}
		defer func() { _ = held.Unlock() }()
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		err := s.Manage(ctx, "uninstall")
		cancel()
		if err != nil {
			t.Errorf("foreground worker holding %s: %v", suffix, err)
		}
	}
}

func TestServiceUsesTheCurrentBinaryAndWaitsForWork(t *testing.T) {
	home := t.TempDir()
	file := filepath.Join(home, "worker.json")
	if err := os.WriteFile(file, []byte(`{"url":"https://hub.example","tokenFile":"pending"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	held := flock.New(file + ".lock")
	defer func() { _ = held.Unlock() }()
	var calls []string
	s := Service{File: file, Home: home, Binary: filepath.Join(home, "one space", "argus-worker"), Version: "1.0.0", Managed: true}
	start := func() error {
		if err := held.Lock(); err != nil {
			return err
		}
		return os.WriteFile(file+".running", []byte(s.Version+"\n"+s.Binary), 0o600)
	}
	s.Run = func(_ context.Context, name string, args ...string) ([]byte, error) {
		call := fmt.Sprintf("%s %s", name, strings.Join(args, " "))
		calls = append(calls, call)
		if strings.Contains(call, "$op='registered'") {
			return []byte(s.name()), nil
		}
		if slices.Contains(args, "restart") || slices.Contains(args, "bootstrap") || strings.Contains(call, "$op='install'") {
			return nil, start()
		}
		return nil, nil
	}
	busy := flock.New(file + ".busy")
	if err := busy.Lock(); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := s.Manage(ctx, "install"); err == nil || len(calls) != 0 {
		t.Fatalf("interrupted an active worker: %v", calls)
	}
	if err := busy.Unlock(); err != nil {
		t.Fatal(err)
	}
	if err := s.Manage(t.Context(), "install"); err != nil {
		t.Fatal(err)
	}
	s.Version = "2.0.0"
	if err := s.Manage(t.Context(), "status"); err == nil || !strings.Contains(err.Error(), "1.0.0") {
		t.Fatalf("missed stale worker: %v", err)
	}
	s.Version = "1.0.0"
	if err := s.Manage(t.Context(), "status"); err != nil {
		t.Fatal(err)
	}
	if err := held.Unlock(); err != nil {
		t.Fatal(err)
	}
	if err := s.Manage(t.Context(), "status"); err == nil {
		t.Fatal("accepted a stale version file after the worker exited")
	}
	calls = nil
	if err := s.Manage(t.Context(), "uninstall"); err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(calls, func(call string) bool {
		remove := strings.Contains(call, " disable ") || strings.Contains(call, " bootout ") || strings.Contains(call, "$op='uninstall'")
		return remove && strings.Contains(call, s.name())
	}) {
		t.Fatalf("did not unregister this service: %v", calls)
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
