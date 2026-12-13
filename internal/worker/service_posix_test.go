//go:build darwin || linux

package worker

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Aquitano/aqt-rig/internal/command"
)

// scheduler answers systemctl and launchctl like a user scheduler whose one service runs once
// started, and records every call.
type scheduler struct {
	active, down bool
	calls        []string
}

func (f *scheduler) run(_ context.Context, name string, args ...string) ([]byte, error) {
	f.calls = append(f.calls, name+" "+strings.Join(args, " "))
	switch {
	case f.down:
		return nil, &command.Error{Name: name, Args: args, Code: 1}
	case slices.Contains(args, "is-active"), slices.Contains(args, "print"):
		if !f.active {
			return nil, &command.Error{Name: name, Args: args, Code: 3}
		}
	case slices.Contains(args, "bootout"), slices.Contains(args, "disable"):
		f.active = false
	case slices.Contains(args, "restart"), slices.Contains(args, "--now"), slices.Contains(args, "bootstrap"):
		f.active = true
	}
	return nil, nil
}

func (f *scheduler) restarted() bool {
	return slices.ContainsFunc(f.calls, func(call string) bool {
		return strings.Contains(call, "start ") || strings.Contains(call, " boot")
	})
}

func newService(t *testing.T) (Service, *scheduler) {
	t.Helper()
	home := t.TempDir()
	file := filepath.Join(home, "worker.json")
	writeFile(t, file, `{"url":"https://hub.example","tokenFile":"pending"}`)
	f := &scheduler{}
	return Service{Home: home, File: file, Binary: release(t, home, "first build"), Run: f.run}, f
}

func release(t *testing.T, home, build string) string {
	t.Helper()
	dir := filepath.Join(home, "workers", build)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(dir, "argus-worker"), build)
	return filepath.Join(dir, "argus-worker")
}

func TestAFailedInstallRemovesOnlyTheDefinitionItCreated(t *testing.T) {
	s, f := newService(t)
	path, want := s.definition()
	f.down = true
	if err := s.Manage(t.Context(), Install); err == nil {
		t.Fatal("install succeeded without a scheduler")
	}
	if _, err := os.Stat(path); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("definition after a failed first install: %v", err)
	}
	writeFile(t, path, "an earlier definition")
	if err := s.Manage(t.Context(), Install); err == nil || mustRead(t, path) != want {
		t.Fatalf("failed install over an earlier definition: %v", err)
	}
}

func TestInstallPlacesTheWorkerAndRestartsOnlyForANewDefinition(t *testing.T) {
	s, f := newService(t)
	path, want := s.definition()
	if err := s.Manage(t.Context(), Install); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(s.installed())
	if err != nil || info.Mode().Perm()&0o100 == 0 || mustRead(t, s.installed()) != "first build" || mustRead(t, path) != want || !f.active {
		t.Fatalf("fresh install: %v, calls %v", err, f.calls)
	}

	s.Binary, f.calls = release(t, s.Home, "second build"), nil
	if err := s.Manage(t.Context(), Install); err != nil {
		t.Fatal(err)
	}
	if mustRead(t, s.installed()) != "second build" || f.restarted() {
		t.Fatalf("upgrade of an active service: calls %v", f.calls)
	}

	writeFile(t, path, "an older definition")
	f.calls = nil
	if err := s.Manage(t.Context(), Install); err != nil {
		t.Fatal(err)
	}
	if mustRead(t, path) != want || !f.restarted() {
		t.Fatalf("new definition: calls %v", f.calls)
	}
}

func TestStatusFailsWhileTheInstalledWorkerDiffersAndUninstallKeepsIt(t *testing.T) {
	s, f := newService(t)
	if err := s.Manage(t.Context(), Install); err != nil {
		t.Fatal(err)
	}
	if err := s.Manage(t.Context(), Status); err != nil {
		t.Fatal(err)
	}
	writeFile(t, s.installed(), "another build")
	if err := s.Manage(t.Context(), Status); err == nil || !strings.Contains(err.Error(), s.installed()) {
		t.Fatalf("status with another installed build: %v", err)
	}
	if err := s.Manage(t.Context(), Uninstall); err != nil {
		t.Fatal(err)
	}
	path, _ := s.definition()
	if _, err := os.Stat(path); !os.IsNotExist(err) || f.active || mustRead(t, s.installed()) != "another build" {
		t.Fatalf("uninstall: %v, calls %v", err, f.calls)
	}
}

func mustRead(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}
