//go:build !windows

package links

import (
	"os"
	"path/filepath"
)

func makeFolderLink(path, source string) error {
	return makeSymlink(path, source, os.Symlink)
}

// Resolve follows every link in a path that exists.
func Resolve(path string) (string, error) {
	return filepath.EvalSymlinks(path)
}

func noPrivilege(error) bool {
	return false
}
