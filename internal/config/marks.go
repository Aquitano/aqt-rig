package config

import (
	"maps"
	"path"
	"path/filepath"
	"slices"
	"strings"
)

// Mark is a repo file or folder a link marks with sync: true, which sync commits by itself.
type Mark struct {
	// Path is a slash path of the repo.
	Path string
}

// Marks lists the repo files the calls of every profile mark with sync: true, as rig.ts built
// them. A rig.ts that did not build marks nothing, and one that puts a repo path under two marks
// marks neither, as the build refuses it.
func Marks(repo string) []Mark {
	var list Errors
	profiles := readProfiles(repo, tree{repo: repo}, &list)
	var marks []Mark
	for _, name := range slices.Sorted(maps.Keys(profiles.Named)) {
		for _, c := range profiles.Named[name].Calls {
			m, ok := markOf(c)
			if ok && filepath.IsLocal(filepath.FromSlash(m.Path)) && inRepo(repo, m.Path) && !slices.Contains(marks, m) {
				marks = append(marks, m)
			}
		}
	}
	all := slices.Clone(marks)
	return slices.DeleteFunc(marks, func(m Mark) bool { return slices.ContainsFunc(all, m.overlaps) })
}

// markOf is the repo file a call marks with sync: true.
func markOf(c Call) (Mark, bool) {
	if c.Kind == LinkCall && c.Sync {
		return Mark{Path: path.Clean(c.Source)}, true
	}
	return Mark{}, false
}

// overlaps says whether two marks put one repo path under two marks: one path lies inside the
// other. The same path is one mark: two links to one source.
func (m Mark) overlaps(other Mark) bool {
	return m.Path != other.Path && nested(m.Path, other.Path)
}

// nested says whether one slash path of the repo is the other or lies inside it.
func nested(a, b string) bool {
	return a == b || strings.HasPrefix(a, b+"/") || strings.HasPrefix(b, a+"/")
}

// commitFolder is a sync.commit folder as a slash path of the repo.
func commitFolder(dir string) string {
	return path.Clean(strings.Trim(dir, "/"))
}

// checkMarks reports two calls of any profile whose sync: true marks overlap, and a mark that
// overlaps a sync.commit folder, since sync takes the marks of every profile and would commit one
// path under the guards of the other mark, or a skill under none of a skill's.
func checkMarks(repo string, profiles Profiles, list *Errors) {
	var seen []Call
	for _, name := range slices.Sorted(maps.Keys(profiles.Named)) {
		for _, c := range profiles.Named[name].Calls {
			m, ok := markOf(c)
			again := slices.ContainsFunc(seen, func(earlier Call) bool { other, _ := markOf(earlier); return earlier.At == c.At && other == m })
			if !ok || again {
				continue
			}
			for _, dir := range profiles.commit {
				if nested(m.Path, commitFolder(dir)) {
					at(repo, list, c.At, "%s: marks %s with sync: true, and %s is a sync.commit folder, whose skills sync commits by their own rules; a repo path may be under one such mark only", c.What(), m.Path, commitFolder(dir))
				}
			}
			for _, earlier := range seen {
				if other, _ := markOf(earlier); m.overlaps(other) {
					at(repo, list, c.At, "%s: marks %s with sync: true, and %s at %s marks %s; a repo path may be under one such mark only", c.What(), m.Path, earlier.What(), earlier.At.Short(), other.Path)
				}
			}
			seen = append(seen, c)
		}
	}
}

// Within says whether a slash path of the repo is the marked file or inside the marked folder.
func (m Mark) Within(file string) bool {
	return file == m.Path || strings.HasPrefix(file, m.Path+"/")
}
