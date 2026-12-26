//go:build !windows

package lock

import (
	"os"

	"github.com/gofrs/flock"
)

func takeFolder(path string) (func() error, error) {
	folder := flock.New(path, flock.SetFlag(os.O_RDONLY))
	taken, err := folder.TryLock()
	if err != nil {
		return nil, err
	}
	if !taken {
		return nil, ErrHeld
	}
	return folder.Unlock, nil
}
