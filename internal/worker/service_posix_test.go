//go:build darwin || linux

package worker

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/Aquitano/aqt-rig/internal/state"
)

func TestOfflineSchedulerLeavesNoNewServiceDefinition(t *testing.T) {
	home := t.TempDir()
	offline := errors.New("user scheduler offline")
	s := Service{Home: home, File: filepath.Join(home, "worker.json"), Binary: "/new/worker", Managed: true}
	s.Run = func(context.Context, string, ...string) ([]byte, error) { return nil, offline }
	path, _ := s.unit()
	if err := s.manage(t.Context(), "install"); !errors.Is(err, offline) {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("failed install left a unit at %s: %v", path, err)
	}

	old := s
	old.Binary = "/old/worker"
	_, previous := old.unit()
	if err := state.WriteFile(path, []byte(previous)); err != nil {
		t.Fatal(err)
	}
	if err := s.manage(t.Context(), "install"); !errors.Is(err, offline) {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(path); err != nil || string(got) != previous {
		t.Fatalf("failed upgrade changed the previous unit: %s (%v)", got, err)
	}
}
