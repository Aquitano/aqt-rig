//go:build !windows

package links

import "path/filepath"

func makeFolderLink(path, source string) error {
	return makeSymlink(path, source)
}

// Resolve follows every link in a path that exists.
func Resolve(path string) (string, error) {
	return filepath.EvalSymlinks(path)
}

func linkable(string) error {
	return nil
}

func noPrivilege(error) bool {
	return false
}
