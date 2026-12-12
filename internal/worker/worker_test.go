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
		if len(ids) == 1 {
			rw.WriteHeader(http.StatusBadGateway)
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
	if err := w.claim(t.Context(), false); err != nil {
		t.Fatal(err)
	}
	server.Close()
	if len(ids) != 2 || ids[0] == "" || ids[0] != ids[1] || w.requestID != "" || w.busy.Locked() {
		t.Fatalf("claim IDs %v or lock retained", ids)
	}
}

func TestServiceUsesTheCurrentBinaryAndWaitsForWork(t *testing.T) {
	home := t.TempDir()
	file := filepath.Join(home, "worker.json")
	if err := os.WriteFile(file, []byte(`{"url":"https://hub.example","tokenFile":"pending"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	var calls []string
	s := Service{File: file, Home: home, Binary: filepath.Join(home, "one space", "argus-worker"), Managed: true, Run: func(_ context.Context, name string, args ...string) ([]byte, error) {
		calls = append(calls, fmt.Sprintf("%s %s", name, strings.Join(args, " ")))
		return nil, nil
	}}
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
	for _, action := range []string{"install", "status", "uninstall"} {
		if err := s.Manage(t.Context(), action); err != nil {
			t.Fatalf("%s: %v", action, err)
		}
	}
	if !slices.ContainsFunc(calls, func(call string) bool { return strings.Contains(call, s.name()) }) {
		t.Fatalf("no scheduler calls for this service: %v", calls)
	}
}
