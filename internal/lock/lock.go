// Package lock lets one run at a time through, with a lock the operating system releases when
// the process ends, however it ends.
package lock

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/gofrs/flock"
)

// ErrHeld is a lock another run holds.
var ErrHeld = errors.New("another run holds the lock")

// Lock is a held lock.
type Lock struct {
	release func() error
}

// Take takes the lock at path without waiting, creating its folder with mode 0700.
func Take(path string) (*Lock, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, fmt.Errorf("create the lock folder: %w", err)
	}
	file := flock.New(path)
	taken, err := file.TryLock()
	if err != nil {
		return nil, fmt.Errorf("take the lock %s: %w", path, err)
	}
	if !taken {
		return nil, fmt.Errorf("%s: %w", path, ErrHeld)
	}
	return &Lock{file.Unlock}, nil
}

// TakeFolder takes the lock of the folder at path without waiting. It is of the folder itself, so every
// path to it meets the same lock, whatever the home folder of the run, and nothing is written into it.
func TakeFolder(path string) (*Lock, error) {
	release, err := takeFolder(path)
	if err != nil {
		return nil, fmt.Errorf("take the lock of the folder %s: %w", path, err)
	}
	return &Lock{release}, nil
}

// Wait takes the lock at path, waiting while another process holds it.
func Wait(path string) (*Lock, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, fmt.Errorf("create the lock folder: %w", err)
	}
	file := flock.New(path)
	if err := file.Lock(); err != nil {
		return nil, fmt.Errorf("take the lock %s: %w", path, err)
	}
	return &Lock{file.Unlock}, nil
}

// Release lets the next run through.
func (l *Lock) Release() error {
	return l.release()
}
