package config

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
)

// Scope is what sync may commit and push by itself: the files of own skills, which are the
// skill folders under the sync.commit folders that the manifest does not list as copied.
type Scope struct {
	Dirs   []string
	Copied map[string]bool
}

// NewScope reads the manifest in the working tree.
func NewScope(repo string, rig Rig) (Scope, error) {
	copied, err := CopiedSkills(repo, rig)
	if err != nil {
		return Scope{}, err
	}
	dirs := make([]string, 0, len(rig.Sync.Commit))
	for _, dir := range rig.Sync.Commit {
		dirs = append(dirs, path.Clean(strings.Trim(dir, "/")))
	}
	return Scope{Dirs: dirs, Copied: copied}, nil
}

// Skill is a skill folder: its name and its slash path in the repo.
type Skill struct {
	Name   string
	Folder string
}

// SkillOf finds the skill folder a slash path is in. ok is false for a path outside every
// sync.commit folder, or directly inside one rather than in a skill folder.
func (s Scope) SkillOf(file string) (Skill, bool) {
	for _, dir := range s.Dirs {
		rest, inDir := strings.CutPrefix(file, dir+"/")
		name, _, inSkill := strings.Cut(rest, "/")
		if inDir && inSkill && name != "" {
			return Skill{Name: name, Folder: dir + "/" + name}, true
		}
	}
	return Skill{}, false
}

// Own says whether a slash path is a file of an own skill.
func (s Scope) Own(file string) bool {
	skill, ok := s.SkillOf(file)
	return ok && !s.Copied[skill.Name]
}

// Outside lists the paths that are not files of own skills.
func (s Scope) Outside(files []string) []string {
	var outside []string
	for _, f := range files {
		if !s.Own(f) {
			outside = append(outside, f)
		}
	}
	return outside
}

// CopiedSkills reads the manifest of skills copied from other repos and returns their names.
// A missing manifest lists none.
func CopiedSkills(repo string, rig Rig) (map[string]bool, error) {
	path := filepath.Join(repo, filepath.FromSlash(rig.Sync.Manifest))
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return map[string]bool{}, nil
	}
	if err != nil {
		return nil, err
	}
	return ParseCopiedSkills(path, data)
}

// ParseCopiedSkills reads the names of copied skills from a manifest's content. Path names the
// manifest in errors.
func ParseCopiedSkills(path string, data []byte) (map[string]bool, error) {
	var manifest struct {
		Sources []struct {
			Skills map[string]string `json:"skills"`
		} `json:"sources"`
	}
	if err := json.Unmarshal(data, &manifest); err != nil {
		return nil, &Error{path, err}
	}
	names := map[string]bool{}
	for _, source := range manifest.Sources {
		for name := range source.Skills {
			names[name] = true
		}
	}
	return names, nil
}
