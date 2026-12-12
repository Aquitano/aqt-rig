package worker

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/gofrs/flock"

	"github.com/Aquitano/aqt-rig/internal/command"
	"github.com/Aquitano/aqt-rig/internal/lock"
)

// Service registers the current executable for one config under the current user.
type Service struct {
	Home, File, Binary, Version string
	Managed                     bool
	Run                         command.Runner
}

func (s Service) name() string {
	sum := sha256.Sum256([]byte(s.File))
	return fmt.Sprintf("argus-worker-%x", sum[:6])
}

func (s Service) owner() string {
	if s.Managed {
		return s.name() + " installed by aqt-rig"
	}
	return s.name() + " installed manually"
}

// A scheduler can still be running the previous executable after the definition changed.
func (s Service) running() error {
	data, err := os.ReadFile(s.File + ".running")
	if err != nil {
		return fmt.Errorf("read running worker version: %w", err)
	}
	held, err := lock.Take(s.File + ".lock")
	if err == nil {
		_ = held.Release()
		return errors.New("worker is not running")
	}
	if !errors.Is(err, lock.ErrHeld) {
		return err
	}
	version, binary, _ := strings.Cut(string(data), "\n")
	if version != s.Version || binary != s.Binary {
		return fmt.Errorf("running worker %s at %s differs from %s at %s", version, binary, s.Version, s.Binary)
	}
	return nil
}

func (s Service) Manage(ctx context.Context, action string) error {
	if strings.ContainsAny(s.File+s.Binary, "\n\r") {
		return errors.New("service paths cannot contain line breaks")
	}
	switch action {
	case "status":
		if err := s.manage(ctx, action); err != nil {
			return err
		}
		return s.running()
	case "install":
		raw, err := os.ReadFile(s.File)
		if err != nil {
			return err
		}
		if _, err := parse(raw, s.File, s.Home); err != nil {
			return err
		}
	case "uninstall":
	default:
		return errors.New("use service install, status or uninstall")
	}
	// The worker takes busy before testing drain. Once both are ours there is
	// no assignment in flight, including one still waiting for its claim reply.
	drain, err := lock.Take(s.File + ".drain")
	if err != nil {
		return fmt.Errorf("start draining: %w", err)
	}
	defer func() { _ = drain.Release() }()
	busy := flock.New(s.File + ".busy")
	wait, cancel := context.WithTimeout(ctx, 25*time.Minute)
	defer cancel()
	ok, err := busy.TryLockContext(wait, 250*time.Millisecond)
	if err != nil || !ok {
		return fmt.Errorf("worker still busy, leaving the service unchanged: %w", err)
	}
	defer func() { _ = busy.Unlock() }()
	return s.manage(ctx, action)
}

func (s Service) call(ctx context.Context, program string, args ...string) error {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	_, err := s.Run(ctx, program, args...)
	return err
}
