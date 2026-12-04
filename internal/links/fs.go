package links

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// IsLink says whether a path is a symlink or, on Windows, a junction. Skill installers on
// Windows make junctions, which Go reports as irregular files rather than symlinks.
func IsLink(info fs.FileInfo) bool {
	if info.Mode()&fs.ModeSymlink != 0 {
		return true
	}
	return runtime.GOOS == "windows" && info.Mode()&fs.ModeIrregular != 0
}

// Target is where the link at path points, as an absolute path with its folder resolved, and
// whether path is a link.
func Target(path string) (string, bool) {
	info, err := os.Lstat(path)
	if err != nil || !IsLink(info) {
		return "", false
	}
	target, err := os.Readlink(path)
	if err != nil {
		return "", false
	}
	for _, prefix := range []string{`\\?\`, `\??\`} {
		target = strings.TrimPrefix(target, prefix)
	}
	if !filepath.IsAbs(target) {
		target = filepath.Join(Canonical(filepath.Dir(path)), target)
	}
	// Resolving the parent makes targets comparable with resolved repo paths, also when the
	// target itself is gone.
	return filepath.Join(Canonical(filepath.Dir(target)), filepath.Base(target)), true
}

// SamePath compares two clean absolute paths, ignoring case where the file system does.
func SamePath(a, b string) bool {
	a, b = filepath.Clean(a), filepath.Clean(b)
	if runtime.GOOS == "windows" || runtime.GOOS == "darwin" {
		return strings.EqualFold(a, b)
	}
	return a == b
}

// ErrInRepo is a path that a link in a folder above it leads into the repo, so whatever aqt-rig
// makes there would change the repo. The config check misses it when the targets are written
// differently, such as one with ~ and one as an absolute path.
var ErrInRepo = errors.New("a link in a folder above it leads into the repo, so it would be made in the repo; link the folder or the files in it, not both")

// InRepo says whether the nearest folder of path that exists resolves into repo.
func InRepo(path, repo string) bool {
	repo = Canonical(repo)
	for dir := filepath.Dir(filepath.Clean(path)); ; dir = filepath.Dir(dir) {
		if resolved, err := filepath.EvalSymlinks(dir); err == nil {
			rel, err := filepath.Rel(repo, resolved)
			return err == nil && (rel == "." || filepath.IsLocal(rel))
		}
		if filepath.Dir(dir) == dir {
			return false
		}
	}
}

// Canonical resolves the links in a path that exists, as Python's realpath does.
func Canonical(path string) string {
	abs, err := filepath.Abs(path)
	if err != nil {
		return filepath.Clean(path)
	}
	if resolved, err := filepath.EvalSymlinks(abs); err == nil {
		return resolved
	}
	return abs
}

// Make links path to source with a path relative to the link's folder, creating the folder.
func Make(path, source string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		return err
	}
	dir := Canonical(filepath.Dir(path))
	target := source
	if rel, err := filepath.Rel(dir, source); err == nil {
		target = rel
	}
	// Naming the link through its real folder lets os.Symlink on Windows find the source and
	// make a folder link for a folder; through a linked folder it would make a broken file link.
	return os.Symlink(target, filepath.Join(dir, filepath.Base(path)))
}

// Exists says whether something, a dead link included, is at path.
func Exists(path string) bool {
	_, err := os.Lstat(path)
	return err == nil
}

// Within says whether path is dir or inside it.
func Within(path, dir string) bool {
	rel, err := filepath.Rel(dir, path)
	if err != nil {
		return false
	}
	return rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)))
}
