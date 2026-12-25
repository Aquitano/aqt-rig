package worker

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/Aquitano/aqt-rig/internal/command"
	"github.com/Aquitano/aqt-rig/internal/state"
)

// Action is what service does with the worker's registration.
type Action string

const (
	Install   Action = "install"
	Status    Action = "status"
	Uninstall Action = "uninstall"
)

const serviceName = "argus-worker"

// Service registers the installed worker for one config under the current user. Binary is
// the running executable, which install copies to the installed path.
type Service struct {
	Home, File, Binary string
	Run                command.Runner
}

func (s Service) installed() string {
	name := serviceName
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	return filepath.Join(s.Home, ".local", "share", "argus", name)
}

func (s Service) Manage(ctx context.Context, action Action) error {
	if strings.ContainsAny(s.File+s.installed(), "\n\r") {
		return errors.New("service paths cannot contain line breaks")
	}
	if action == Install || action == Status {
		if err := standalone(s.File); err != nil {
			return err
		}
	}
	switch action {
	case Status:
		update, err := s.update()
		if err != nil {
			return err
		}
		if update != nil {
			return fmt.Errorf("%s differs from the running worker %s", s.installed(), s.Binary)
		}
		return s.status(ctx)
	case Install:
		raw, err := os.ReadFile(s.File)
		if err != nil {
			return fmt.Errorf("read worker config: %w", err)
		}
		if expected, fromRig := os.LookupEnv("ARGUS_POLICY"); fromRig && string(raw) != expected {
			return errors.New("the Argus policy differs from the profile")
		}
		if _, err := parse(raw, s.File, s.Home); err != nil {
			return err
		}
		return s.install(ctx)
	case Uninstall:
		return s.uninstall(ctx)
	}
	return fmt.Errorf("unknown service action %q: use install, status or uninstall", action)
}

// update is the running executable's content when the installed file differs from it, and nil
// when the installed file already matches.
func (s Service) update() ([]byte, error) {
	target := s.installed()
	running, err := os.Stat(s.Binary)
	if err != nil {
		return nil, fmt.Errorf("inspect the running worker: %w", err)
	}
	if placed, err := os.Stat(target); err == nil && os.SameFile(running, placed) {
		return nil, nil
	}
	want, err := os.ReadFile(s.Binary)
	if err != nil {
		return nil, fmt.Errorf("read the running worker: %w", err)
	}
	got, err := os.ReadFile(target)
	if err == nil && bytes.Equal(got, want) {
		return nil, nil
	}
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("read the installed worker: %w", err)
	}
	return want, nil
}

func (s Service) staged() string {
	return s.installed() + ".new"
}

func (s Service) stage(data []byte) error {
	next := s.staged()
	if err := state.WriteFile(next, data); err != nil {
		return fmt.Errorf("write %s: %w", next, err)
	}
	if err := os.Chmod(next, 0o700); err != nil { //nolint:gosec // The service runs this file.
		return fmt.Errorf("make %s executable: %w", next, err)
	}
	return nil
}

// place renames the staged file into the installed path, so a worker running the old file keeps
// running it and sees a different file at its path.
func (s Service) place() error {
	if err := os.Rename(s.staged(), s.installed()); err != nil {
		return fmt.Errorf("install %s: %w", s.installed(), err)
	}
	return nil
}
