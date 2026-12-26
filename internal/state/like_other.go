//go:build !windows

package state

import (
	"os"
	"path/filepath"
)

// createTemp creates the temporary file for a new version of path, for this user alone.
func createTemp(path string) (temp *os.File, keep func() error, err error) {
	temp, err = os.CreateTemp(filepath.Dir(path), tempPrefix+"*")
	return temp, func() error { return nil }, err
}

// CreateLike creates the file at path, for this user alone. On Windows it can be opened by those who
// may open like. keep has to run once the content is written.
func CreateLike(path string, _ *os.File) (file *os.File, keep func() error, err error) {
	file, err = os.OpenFile(path, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0o600)
	return file, func() error { return nil }, err
}
