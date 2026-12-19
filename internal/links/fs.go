package links

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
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
		target = filepath.Join(readFrom(filepath.Dir(path)), target)
	}
	// Resolving the parent makes targets comparable with resolved repo paths, also when the
	// target itself is gone.
	return Located(target), true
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
// that does not exist yet.
func physicalFolder(path string) string {
	at, names := split(absolute(path))
	if len(names) > 0 {
		names = names[:len(names)-1]
	}
	at, _ = follow(at, names)
	return at
}

// Canonical resolves the links and junctions in the longest part of path that exists and keeps
// the rest as written, as Python's realpath does.
func Canonical(path string) string {
	at, rest := follow(split(absolute(path)))
	if resolved, err := Resolve(at); err == nil {
		at = resolved
	}
	return filepath.Join(append([]string{at}, rest...)...)
}

// follow walks names from the folder at, following each link and junction where it meets one and
// applying .. after it, as the system does, where cleaning the path first would apply .. to the
// link's own name. It stops at the first name that does not exist and returns the names left.
func follow(at string, names []string) (string, []string) {
	// reached is the folder as the system reaches it to read a relative link in it, which on
	// Windows keeps the junctions on the way.
	reached := at
	for hops := 0; len(names) > 0; {
		name := names[0]
		switch name {
		case ".":
			names = names[1:]
			continue
		case "..":
			at, reached, names = filepath.Dir(at), filepath.Dir(reached), names[1:]
			continue
		}
		next := filepath.Join(at, name)
		info, err := os.Lstat(next)
		if err != nil {
			return at, names
		}
		names = names[1:]
		if !IsLink(info) {
			at, reached = next, filepath.Join(reached, name)
			continue
		}
		if info.Mode()&fs.ModeSymlink == 0 {
			resolved, err := Resolve(next)
			if err != nil {
				return next, names
			}
			at, reached = resolved, filepath.Join(reached, name)
			continue
		}
		text, ok := linkText(next)
		if !ok {
			resolved, err := Resolve(next)
			if err != nil {
				return next, names
			}
			at, reached = resolved, resolved
			continue
		}
		if hops == 64 {
			return next, names
		}
		hops++
		if !filepath.IsAbs(text) {
			text = reached + string(filepath.Separator) + text
		}
		root, rest := split(text)
		at, reached, names = root, root, append(rest, names...)
	}
	return at, nil
}

// linkText is the path the symbolic link at path holds, and false when it holds none a path can be
// built on, such as a device path to a volume without a drive letter, which only Windows follows.
func linkText(path string) (string, bool) {
	text, err := os.Readlink(path)
	if err != nil {
		return "", false
	}
	for _, prefix := range []string{`\\?\`, `\??\`} {
		if rest, ok := strings.CutPrefix(text, prefix); ok {
			return rest, filepath.IsAbs(rest)
		}
	}
	return text, true
}

// readFrom is the folder a relative link in dir is read from: dir with its symbolic links
// followed. filepath.EvalSymlinks leaves junctions as they are, as Windows does here.
func readFrom(dir string) string {
	if resolved, err := filepath.EvalSymlinks(dir); err == nil {
		return resolved
	}
	if abs, err := filepath.Abs(dir); err == nil {
		return abs
	}
	return filepath.Clean(dir)
}

func absolute(path string) string {
	if !filepath.IsAbs(path) {
		if wd, err := os.Getwd(); err == nil {
			return wd + string(filepath.Separator) + path
		}
	}
	return path
}

func split(path string) (string, []string) {
	volume := filepath.VolumeName(path)
	return volume + string(filepath.Separator), strings.FieldsFunc(path[len(volume):], func(r rune) bool { return r == '/' || r == filepath.Separator })
}

// Located is path with the links in its folder resolved, the spelling Target gives where a link
// points, so a recorded source compares with it however the checkout was reached then.
func Located(path string) string {
	return filepath.Join(Canonical(filepath.Dir(path)), filepath.Base(path))
}

// Real is the path of what path leads to with every link resolved. Unlike Canonical it never
// falls back to the path as written, so it can name what a path is.
func Real(path string) (string, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	return Resolve(abs)
}

// Absolute is path made absolute against the current folder without resolving links, and empty
// when path is.
func Absolute(path string) string {
	if path == "" {
		return ""
	}
	if abs, err := filepath.Abs(path); err == nil {
		return abs
	}
	return path
}

// Make links path to source, creating the folder. On Windows a folder link is a junction, which
// needs no privilege. Any other link is a symbolic link with a path relative to the link's folder.
func Make(path, source string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		return err
	}
	at := filepath.Join(readFrom(filepath.Dir(path)), filepath.Base(path))
	if info, err := os.Stat(source); err == nil && info.IsDir() {
		return makeFolderLink(at, source)
	}
	return makeSymlink(at, source)
}

// ErrNetworkFolder is a folder source on a network share, which Windows links to only through a
// junction, and a junction reaches only local drives.
var ErrNetworkFolder = errors.New("its source is a folder on a network drive, and Windows links folders as junctions, which reach only local drives; keep the repo on a local drive")

// errNoFileLinks is Windows refusing a symbolic link to an account without the privilege for it.
var errNoFileLinks = errors.New("this Windows account may not make file links; turn on Developer Mode in Settings, System, For developers, or run aqt-rig as an administrator")

func makeSymlink(path, source string) error {
	target := source
	if rel, err := filepath.Rel(filepath.Dir(path), source); err == nil {
		target = rel
	}
	err := symlink(target, path)
	if noPrivilege(err) {
		return fmt.Errorf("link %s: %w", path, errNoFileLinks)
	}
	return err
}

// Missing says whether err means a path does not exist, also because a folder on its way is a
// file. A path that cannot be read for lack of permission is not missing.
func Missing(err error) bool {
	return errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR)
}

// symlink makes a link, and removeAside removes the old link a relink moved aside; tests make
// them fail.
var symlink, removeAside = os.Symlink, os.Remove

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

// InHome says whether path lies in home, as written or with the links on the way to both resolved.
// The last name of path is not followed, since a record's path is often a link itself. A record of
// a path outside home was made for another home, such as the one this home was copied or restored
// from, and aqt-rig never acts on it.
func InHome(path, home string) bool {
	path, home = filepath.Clean(path), filepath.Clean(home)
	resolved := filepath.Join(Canonical(filepath.Dir(path)), filepath.Base(path))
	return withinHome(path, home) || withinHome(resolved, Canonical(home))
}

// withinHome says whether the cleaned path is home or below it, comparing names exactly, and on
// Windows and macOS also a path whose folder at home's depth differs from home only in case, when
// that folder is home itself on disk. filepath.Rel ignores case on Windows, so it is not used. A case-sensitive volume can hold
// two homes whose names differ only in case.
func withinHome(path, home string) bool {
	sep := string(filepath.Separator)
	if path == home || strings.HasPrefix(path, strings.TrimSuffix(home, sep)+sep) {
		return true
	}
	if runtime.GOOS != "windows" && runtime.GOOS != "darwin" {
		return false
	}
	if !Within(strings.ToLower(path), strings.ToLower(home)) {
		return false
	}
	depth := len(strings.Split(home, string(filepath.Separator)))
	parts := strings.Split(path, string(filepath.Separator))
	if len(parts) < depth {
		return false
	}
	// The path itself is not followed: a link spelled like home in another case is not home.
	stat := os.Stat
	if len(parts) == depth {
		stat = os.Lstat
	}
	ancestor, err := stat(strings.Join(parts[:depth], string(filepath.Separator)))
	if err != nil {
		return false
	}
	at, err := os.Stat(home)
	return err == nil && os.SameFile(ancestor, at)
}

// ErrWayChanged is a copy aqt-rig moved aside that it no longer moves back, since the way to it
// or to where it goes back is not the one it was moved along.
var ErrWayChanged = errors.New("a link now lies on the way to it, or it goes back into the repo, so it stays; move it back by hand")

// movesBack says whether the copy aqt-rig moved aside from path may move back: the copy is no
// link, no folder between from and it is one now, and aqt-rig may act on path (see Reach).
func movesBack(copied, path, from, repo string) error {
	if info, err := os.Lstat(copied); err == nil && IsLink(info) || OnTheWay(copied, from) != nil || Reach(path, from, repo) != nil {
		return fmt.Errorf("%s: %w", copied, ErrWayChanged)
	}
	return nil
}

// GiveBack moves the copy aqt-rig moved aside from path back, once the line that moved it is gone.
// First the way to path and to the copy must be the one the copy was moved along, or nothing seen
// through it decides anything. While path holds anything, the owner's, nothing moves and the copy
// stays; so does a copy outside home (see InHome). The copy is gone only when looking for it found
// nothing. Any other error, a way that changed included, is returned, and the caller keeps its
// record of the copy.
func GiveBack(copied, path, home, repo string) (restored, gone bool, err error) {
	return giveBack(copied, path, home, home, repo)
}

// giveBack is GiveBack with the way to path and to the copy checked from from, inside home.
func giveBack(copied, path, home, from, repo string) (restored, gone bool, err error) {
	if !InHome(copied, home) {
		return false, false, nil
	}
	if OnTheWay(copied, from) != nil || Reach(path, from, repo) != nil {
		return false, false, fmt.Errorf("%s: %w", copied, ErrWayChanged)
	}
	switch _, err := os.Lstat(path); {
	case err == nil || errors.Is(err, syscall.ENOTDIR):
		return false, false, nil
	case !errors.Is(err, fs.ErrNotExist):
		return false, false, err
	}
	switch _, err := os.Lstat(copied); {
	case Missing(err):
		return false, true, nil
	case err != nil:
		return false, false, err
	}
	if err := movesBack(copied, path, from, repo); err != nil {
		return false, false, err
	}
	if err := os.Rename(copied, path); err != nil {
		return false, false, fmt.Errorf("move %s back: %w", copied, err)
	}
	return true, false, nil
}

// LinkOnTheWayError is why aqt-rig does not act on a target: Folder, between the home folder and the
// target, is a link, so what lies behind it is not where the target's path shows.
type LinkOnTheWayError struct{ Folder string }

func (e *LinkOnTheWayError) Error() string {
	return "in the way: " + e.Folder + " is a link, and aqt-rig acts on no target behind one"
}

// Reach says why aqt-rig may not act on path: it lies in the repo (see InRepo), or a folder on
// its way is a link (see OnTheWay).
func Reach(path, from, repo string) error {
	return reach(path, from, from, repo)
}

// reach is Reach that names a link on the way as seen from home.
func reach(path, from, home, repo string) error {
	if InRepo(path, repo) {
		return ErrInRepo
	}
	return onTheWay(path, from, home)
}

// OnTheWay is a *LinkOnTheWayError when a folder between from and path is a link. The folders that
// lead to from itself do not count, and neither do those of a path outside from.
func OnTheWay(path, from string) error {
	return onTheWay(path, from, from)
}

func onTheWay(path, from, home string) error {
	if !Within(path, from) {
		return nil
	}
	for dir := filepath.Dir(path); !SamePath(dir, from) && filepath.Dir(dir) != dir; dir = filepath.Dir(dir) {
		if info, err := os.Lstat(dir); err == nil && IsLink(info) {
			return &LinkOnTheWayError{Folder: Display(dir, home)}
		}
	}
	return nil
}
