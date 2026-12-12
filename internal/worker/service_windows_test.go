package worker

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
)

func TestFailedTaskStartRestoresPreviousRegistration(t *testing.T) {
	for _, previous := range []string{"", `--headless "C:\old worker.exe" --config "C:\worker.json" service run`} {
		task := previous
		failed := errors.New("task failed to start")
		s := Service{File: filepath.Join(t.TempDir(), "worker.json"), Binary: `C:\new worker.exe`, Managed: true}
		s.Run = func(_ context.Context, _ string, args ...string) ([]byte, error) {
			script := args[len(args)-1]
			switch {
			case strings.Contains(script, "$op='stop'"):
				return []byte(task), nil
			case strings.Contains(script, "$op='uninstall'"):
				task = ""
			case strings.Contains(script, "$op='install'"):
				_, value, _ := strings.Cut(script, "$arguments='")
				task, _, _ = strings.Cut(value, "'\n")
				if strings.Contains(task, s.Binary) {
					return nil, failed
				}
			}
			return nil, nil
		}
		if err := s.manage(t.Context(), "install"); !errors.Is(err, failed) || task != previous {
			t.Fatalf("after a failed start got %q, want %q (%v)", task, previous, err)
		}
	}
}
