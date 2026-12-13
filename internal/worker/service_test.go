package worker

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/gofrs/flock"
)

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
