package worker

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/gofrs/flock"

	"github.com/Aquitano/aqt-rig/internal/command"
)

func TestAFailedFirstInstallUnregistersItsTask(t *testing.T) {
	home := t.TempDir()
	file := filepath.Join(home, "worker.json")
	writeFile(t, file, `{"url":"https://hub.example","tokenFile":"pending"}`)
	s := Service{Home: home, File: file, Binary: filepath.Join(home, "argus-worker-new.exe")}
	writeFile(t, s.Binary, "first build")
	unregistered := false
	s.Run = func(_ context.Context, _ string, args ...string) ([]byte, error) {
		script := args[len(args)-1]
		switch {
		case strings.Contains(script, "Unregister-ScheduledTask"):
			unregistered = true
		case strings.Contains(script, "Register-ScheduledTask"):
			return nil, &command.Error{Name: "powershell.exe", Code: 1}
		case strings.Contains(script, "exit 2"):
			return nil, &command.Error{Name: "powershell.exe", Code: 2}
		}
		return nil, nil
	}
	if err := s.Manage(t.Context(), Install); err == nil || !unregistered {
		t.Fatalf("failed first install: %v, unregistered %v", err, unregistered)
	}
}

func TestInstallReplacesTheWorkerOnlyAfterTheTaskStopped(t *testing.T) {
	home := t.TempDir()
	file := filepath.Join(home, "worker.json")
	writeFile(t, file, `{"url":"https://hub.example","tokenFile":"pending"}`)
	s := Service{Home: home, File: file, Binary: filepath.Join(home, "argus-worker-new.exe")}
	writeFile(t, s.Binary, "second build")
	if err := os.MkdirAll(filepath.Dir(s.installed()), 0o700); err != nil {
		t.Fatal(err)
	}
	writeFile(t, s.installed(), "first build")
	worker := flock.New(file + ".lock")
	if err := worker.Lock(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = worker.Unlock() }()
	var calls []string
	s.Run = func(_ context.Context, _ string, args ...string) ([]byte, error) {
		script := args[len(args)-1]
		switch {
		case strings.Contains(script, "Stop-ScheduledTask"):
			calls = append(calls, "stop")
			if data, _ := os.ReadFile(s.installed()); string(data) != "first build" {
				t.Error("replaced the worker while it ran")
			}
			return nil, worker.Unlock()
		case strings.Contains(script, "Register-ScheduledTask"):
			calls = append(calls, "register")
			return nil, worker.Lock()
		case strings.Contains(script, "exit 1"):
			calls = append(calls, "status")
			if !worker.Locked() {
				return nil, &command.Error{Name: "powershell.exe", Code: 1}
			}
		}
		return nil, nil
	}
	if err := s.Manage(t.Context(), Install); err != nil {
		t.Fatal(err)
	}
	if data, _ := os.ReadFile(s.installed()); string(data) != "second build" || !slices.Equal(calls, []string{"stop", "register"}) {
		t.Fatalf("upgrade installed %q with calls %v", data, calls)
	}
	calls = nil
	if err := s.Manage(t.Context(), Install); err != nil || !slices.Equal(calls, []string{"status"}) {
		t.Fatalf("install over a running current task: %v, calls %v", err, calls)
	}
}
