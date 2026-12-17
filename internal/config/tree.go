package config

import (
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
)

// CommitFile is an entry of a commit's tree as git lists it: its slash path, its git mode, and
// for a link the path the link holds.
type CommitFile struct {
	Path   string
	Mode   string
	Target string
}

// entryKind is what a path of a commit is. A submodule is the empty folder a clone leaves for it.
type entryKind int

const (
	folderEntry entryKind = iota
	fileEntry
	linkEntry
	submoduleEntry
)

type listedEntry struct {
	kind   entryKind
	target string
}

// maxLinks bounds how many links a path may go through, as the operating systems bound it.
const maxLinks = 40

// tree is what a check sees of the repo's files: the disk, or the files a commit lists, for a
// folder that holds only the build's inputs.
type tree struct {
	repo string
	// listed holds every listed path and every folder above one; nil reads the disk.
	listed map[string]listedEntry
}

func listedTree(repo string, files []CommitFile) tree {
	listed := map[string]listedEntry{".": {kind: folderEntry}}
	for _, f := range files {
		listed[f.Path] = listedEntry{kind: kindOf(f.Mode), target: f.Target}
		for dir := path.Dir(f.Path); ; dir = path.Dir(dir) {
			if _, ok := listed[dir]; ok {
				break
			}
			listed[dir] = listedEntry{kind: folderEntry}
		}
	}
	return tree{repo: repo, listed: listed}
}

func kindOf(mode string) entryKind {
	switch mode {
	case "120000":
		return linkEntry
	case "160000":
		return submoduleEntry
	case "040000":
		return folderEntry
	}
	return fileEntry
}

// relative is path as a slash path relative to the repo, and false for one outside it. It applies
// no rules of this OS's names, since git's names are the same on every OS.
func (t tree) relative(p string) (string, bool) {
	rel, err := filepath.Rel(t.repo, p)
	if err != nil {
		return "", false
	}
	rel = filepath.ToSlash(rel)
	return rel, rel != ".." && !strings.HasPrefix(rel, "../")
}

// resolve follows the links in p through the listing one name at a time, as a checkout that
// holds links resolves them, and returns the listed path it ends at. A link to a path outside
// the repo leads nowhere.
func (t tree) resolve(p string) (string, entryKind, bool) {
	rel, ok := t.relative(p)
	if !ok {
		return "", 0, false
	}
	rest := strings.Split(rel, "/")
	at, kind := ".", folderEntry
	for hops := 0; len(rest) > 0; {
		name := rest[0]
		rest = rest[1:]
		folder := kind == folderEntry || kind == submoduleEntry
		switch {
		case !folder:
			return "", 0, false
		case name == "" || name == ".":
			continue
		case name == "..":
			if at == "." {
				return "", 0, false
			}
			at, kind = path.Dir(at), folderEntry
			continue
		}
		next := path.Join(at, name)
		e, found := t.listed[next]
		switch {
		case !found:
			return "", 0, false
		case e.kind == linkEntry:
			hops++
			if hops > maxLinks || e.target == "" || path.IsAbs(e.target) {
				return "", 0, false
			}
			rest = append(strings.Split(e.target, "/"), rest...)
		default:
			at, kind = next, e.kind
		}
	}
	return at, kind, true
}

func (t tree) exists(p string) bool {
	if t.listed == nil {
		_, err := os.Stat(p)
		return err == nil
	}
	_, _, ok := t.resolve(p)
	return ok
}

func (t tree) isDir(p string) bool {
	if t.listed == nil {
		info, err := os.Stat(p)
		return err == nil && info.IsDir()
	}
	_, kind, ok := t.resolve(p)
	return ok && (kind == folderEntry || kind == submoduleEntry)
}

func (t tree) isFile(p string) bool {
	if t.listed == nil {
		return isFile(p)
	}
	_, kind, ok := t.resolve(p)
	return ok && kind == fileEntry
}

// names lists what is in the folder dir.
func (t tree) names(dir string) []string {
	if t.listed == nil {
		entries, err := os.ReadDir(dir)
		if err != nil {
			return nil
		}
		names := make([]string, 0, len(entries))
		for _, e := range entries {
			names = append(names, e.Name())
		}
		return names
	}
	at, kind, ok := t.resolve(dir)
	if !ok || kind != folderEntry {
		return nil
	}
	var names []string
	for p := range t.listed {
		if p != "." && path.Dir(p) == at {
			names = append(names, path.Base(p))
		}
	}
	slices.Sort(names)
	return names
}

// skillFolders is SkillFolders of the folder dir.
func (t tree) skillFolders(dir string) []string {
	var folders []string
	for _, name := range t.names(dir) {
		folder := filepath.Join(dir, name)
		switch {
		case t.isFile(filepath.Join(folder, SkillFile)):
			folders = append(folders, name)
		case t.isDir(folder):
			for _, inner := range t.names(folder) {
				if t.isFile(filepath.Join(folder, inner, SkillFile)) {
					folders = append(folders, name+"/"+inner)
				}
			}
		}
	}
	return folders
}
