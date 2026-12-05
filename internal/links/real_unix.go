//go:build unix

package links

import "path/filepath"

func realPath(abs string) (string, error) {
	return filepath.EvalSymlinks(abs)
}
