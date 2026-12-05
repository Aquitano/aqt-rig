package config

import (
	"os"
	"path"
	"path/filepath"
	"slices"

	"github.com/Aquitano/aqt-rig/internal/template"
)

// tree is what a check sees of the repo's files: the disk, or the files a commit lists, for a
// folder that holds only the build's inputs.
type tree struct {
	repo string
	// listed holds every listed file as true and every folder above one as false; nil reads the
	// disk.
	listed map[string]bool
}

func listedTree(repo string, files []string) tree {
	listed := map[string]bool{}
	for _, file := range files {
		listed[file] = true
		for dir := path.Dir(file); dir != "."; dir = path.Dir(dir) {
			if _, ok := listed[dir]; !ok {
				listed[dir] = false
			}
		}
	}
	return tree{repo: repo, listed: listed}
}

// relative is path as a slash path relative to the repo, and false for one outside it.
func (t tree) relative(p string) (string, bool) {
	rel, err := filepath.Rel(t.repo, p)
	if err != nil || !filepath.IsLocal(rel) {
		return "", false
	}
	return filepath.ToSlash(rel), true
}

func (t tree) exists(p string) bool {
	if t.listed == nil {
		_, err := os.Stat(p)
		return err == nil
	}
	rel, ok := t.relative(p)
	_, found := t.listed[rel]
	return ok && found
}

func (t tree) isFile(p string) bool {
	if t.listed == nil {
		return isFile(p)
	}
	rel, ok := t.relative(p)
	return ok && t.listed[rel]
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
	rel, ok := t.relative(dir)
	if !ok {
		return nil
	}
	var names []string
	for p := range t.listed {
		if path.Dir(p) == rel {
			names = append(names, path.Base(p))
		}
	}
	slices.Sort(names)
	return names
}

// skillNames is SkillNames of the folder dir.
func (t tree) skillNames(dir string) []string {
	if t.listed == nil {
		return SkillNames(dir)
	}
	var names []string
	for _, name := range t.names(dir) {
		if t.isFile(filepath.Join(dir, name, SkillFile)) {
			names = append(names, name)
		}
	}
	return names
}

// template reads a template, and is false where only the listing is known.
func (t tree) template(p string) (string, bool) {
	if t.listed != nil {
		return "", false
	}
	text, err := template.ReadFile(p)
	return text, err == nil
}
