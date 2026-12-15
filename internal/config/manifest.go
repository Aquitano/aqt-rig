package config

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// SkillFile is the file that makes a folder directly under a folder of skills a skill.
const SkillFile = "SKILL.md"

// ManifestFile lists the skills copied from other repos, which sync never commits.
const ManifestFile = "common/agents/upstream-skills.json"

// Scope is what sync may commit and push by itself: the files of own skills, which are the
// skill folders under the folders the m.skills calls take skills from that the manifest does not
// list as copied.
type Scope struct {
	// Dirs are the folders the m.skills calls of every profile take skills from.
	Dirs   []string
	Copied map[string]bool
	// Skills are the slash paths of the folders that hold SkillFile in the working tree, or at a
	// revision whose folders were added with AddSkills.
	Skills map[string]bool
	// Marks are the repo files calls mark with sync: true, which sync commits and pushes too.
	Marks []Mark
}

// NewScope reads the folders of skills and the marks from what rig.ts built, the manifest, and the
// skill folders in the working tree. A rig.ts that did not build is its error, since nothing else
// tells an own skill from config.
func NewScope(repo string) (Scope, error) {
	var list Errors
	profiles := readProfiles(repo, tree{repo: repo}, &list)
	if !profiles.built && len(list) > 0 {
		return Scope{}, list.InRepo(repo)
	}
	copied, err := CopiedSkills(repo)
	if err != nil {
		return Scope{}, err
	}
	scope := Scope{Dirs: profiles.skillSources(repo), Copied: copied, Skills: map[string]bool{}, Marks: profiles.marks(repo)}
	for _, dir := range scope.Dirs {
		if err := scope.addWorkingTreeSkills(repo, dir); err != nil {
			return Scope{}, err
		}
	}
	// The build refuses a mark that overlaps a folder of skills, so a plan that holds one anyway
	// marks nothing there.
	scope.Marks = slices.DeleteFunc(scope.Marks, func(m Mark) bool {
		return slices.ContainsFunc(scope.Dirs, func(dir string) bool { return nested(m.Path, dir) })
	})
	return scope, nil
}

func (s Scope) addWorkingTreeSkills(repo, dir string) error {
	folder := filepath.Join(repo, filepath.FromSlash(dir))
	info, err := os.Stat(folder)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return nil
	case err != nil:
		return err
	case !info.IsDir():
		return &Error{Path: dir, Message: "is a file, where an m.skills call names a folder of skills; aqt-rig validate names the call"}
	}
	entries, err := os.ReadDir(folder)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		folder := dir + "/" + entry.Name()
		ok, err := holdsSkillFile(filepath.Join(repo, filepath.FromSlash(folder)))
		if err != nil {
			return err
		}
		if ok {
			s.Skills[folder] = true
		}
	}
	return nil
}

// holdsSkillFile looks for an entry named exactly SKILL.md, as git does, since a stat on Windows
// or macOS would also find skill.md.
func holdsSkillFile(folder string) (bool, error) {
	entries, err := os.ReadDir(folder)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	for _, entry := range entries {
		if entry.Name() == SkillFile {
			return entry.Type().IsRegular(), nil
		}
	}
	return false, nil
}

// AddSkills adds the skill folders found at a revision, so that a skill deleted from the
// working tree still counts.
func (s Scope) AddSkills(folders []string) {
	for _, folder := range folders {
		s.Skills[folder] = true
	}
}

// Skill is a skill folder: its name and its slash path in the repo.
type Skill struct {
	Name   string
	Folder string
}

// SkillOf finds the skill folder a slash path is in. ok is false for a path outside every
// skill folder, which includes a folder under a folder of skills that holds no SkillFile.
func (s Scope) SkillOf(file string) (Skill, bool) {
	for _, dir := range s.Dirs {
		rest, inDir := strings.CutPrefix(file, dir+"/")
		name, _, inFolder := strings.Cut(rest, "/")
		folder := dir + "/" + name
		if inDir && inFolder && s.Skills[folder] {
			return Skill{Name: name, Folder: folder}, true
		}
	}
	return Skill{}, false
}

// MarkOf finds the marked file or folder a slash path is.
func (s Scope) MarkOf(file string) (Mark, bool) {
	i := slices.IndexFunc(s.Marks, func(m Mark) bool { return m.Within(file) })
	if i < 0 {
		return Mark{}, false
	}
	return s.Marks[i], true
}

// Own says whether a slash path is a file of an own skill, or one a call marks with sync: true.
func (s Scope) Own(file string) bool {
	if skill, ok := s.SkillOf(file); ok {
		return !s.Copied[skill.Name]
	}
	_, marked := s.MarkOf(strings.TrimSuffix(file, "/"))
	return marked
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
func CopiedSkills(repo string) (map[string]bool, error) {
	data, err := os.ReadFile(filepath.Join(repo, filepath.FromSlash(ManifestFile)))
	if errors.Is(err, fs.ErrNotExist) {
		return map[string]bool{}, nil
	}
	if err != nil {
		return nil, err
	}
	return ParseCopiedSkills(ManifestFile, data)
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
		return nil, &Error{Path: path, Message: err.Error()}
	}
	names := map[string]bool{}
	for _, source := range manifest.Sources {
		for name := range source.Skills {
			names[name] = true
		}
	}
	return names, nil
}
