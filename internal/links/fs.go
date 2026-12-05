package links

import (
	"errors"
	"fmt"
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

// ErrInRepo is a path in the repo, most often one a link in a folder above it leads there, which
// the config check misses when targets are written differently, such as one with ~ and one as an
// absolute path. aqt-rig makes nothing there, since it would change the repo.
var ErrInRepo = errors.New("it is in the repo or holds it, so aqt-rig skips it; link a folder or the files in it, not both")

// InRepo says whether the folder path is made in lies in repo, or path itself is the repo or a
// folder above it, which replacing would move aside. Folders are compared as files rather than as
// spellings, so case and the links on the way to either do not matter.
func InRepo(path, repo string) bool {
	repoInfo, err := os.Stat(repo)
	if err != nil {
		return false
	}
	if info, err := os.Lstat(path); err == nil && info.IsDir() {
		for dir := Canonical(repo); ; dir = filepath.Dir(dir) {
			if above, err := os.Stat(dir); err == nil && os.SameFile(info, above) {
				return true
			}
			if filepath.Dir(dir) == dir {
				break
			}
		}
	}
	for dir := physicalFolder(path); ; dir = filepath.Dir(dir) {
		if info, err := os.Stat(dir); err == nil && os.SameFile(info, repoInfo) {
			return true
		}
		if filepath.Dir(dir) == dir {
			return false
		}
	}
}

// physicalFolder is the folder that opening path reaches for its last name, up to the first name
// that does not exist yet. It follows each link and junction name by name and applies .. after
// it, as the system does, where cleaning path first would apply .. to the link's own name.
func physicalFolder(path string) string {
	if !filepath.IsAbs(path) {
		if wd, err := os.Getwd(); err == nil {
			path = wd + string(filepath.Separator) + path
		}
	}
	split := func(p string) (string, []string) {
		volume := filepath.VolumeName(p)
		return volume + string(filepath.Separator), strings.FieldsFunc(p[len(volume):], func(r rune) bool { return r == '/' || r == filepath.Separator })
	}
	at, names := split(path)
	if len(names) > 0 {
		names = names[:len(names)-1]
	}
	for hops := 0; len(names) > 0 && hops <= 64; {
		name := names[0]
		names = names[1:]
		switch name {
		case ".":
			continue
		case "..":
			at = filepath.Dir(at)
			continue
		}
		next := filepath.Join(at, name)
		info, err := os.Lstat(next)
		if err != nil {
			return at
		}
		if !IsLink(info) {
			at = next
			continue
		}
		text, err := os.Readlink(next)
		if err != nil {
			return at
		}
		for _, prefix := range []string{`\\?\`, `\??\`} {
			text = strings.TrimPrefix(text, prefix)
		}
		if !filepath.IsAbs(text) {
			text = at + string(filepath.Separator) + text
		}
		hops++
		root, rest := split(text)
		at, names = root, append(rest, names...)
	}
	return at
}

// Canonical resolves the links and junctions in a path that exists, as Python's realpath does.
func Canonical(path string) string {
	abs, err := filepath.Abs(path)
	if err != nil {
		return filepath.Clean(path)
	}
	if resolved, err := Resolve(abs); err == nil {
		return resolved
	}
	return abs
}

// Make links path to source, creating the folder. On Windows a folder link is a junction, which
// needs no privilege. Any other link is a symbolic link with a path relative to the link's folder.
func Make(path, source string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		return err
	}
	// A relative link resolves from the link's real folder, so the path is computed from there.
	at := filepath.Join(Canonical(filepath.Dir(path)), filepath.Base(path))
	if info, err := os.Stat(source); err == nil && info.IsDir() {
		return makeFolderLink(at, source)
	}
	return makeSymlink(at, source, symlink)
}

// errNoFileLinks is Windows refusing a symbolic link to an account without the privilege for it.
var errNoFileLinks = errors.New("this Windows account may not make file links; turn on Developer Mode in Settings, System, For developers, or run aqt-rig as an administrator")

// symlink is os.Symlink, which tests replace to refuse file links as Windows does.
var symlink = os.Symlink

func makeSymlink(path, source string, link func(oldname, newname string) error) error {
	target := source
	if rel, err := filepath.Rel(filepath.Dir(path), source); err == nil {
		target = rel
	}
	err := link(target, path)
	if noPrivilege(err) {
		return fmt.Errorf("link %s: %w", path, errNoFileLinks)
	}
	return err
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
