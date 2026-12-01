package sync

import (
	"errors"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/Aquitano/aqt-rig/internal/config"
	"github.com/Aquitano/aqt-rig/internal/git"
	"github.com/Aquitano/aqt-rig/internal/state"
)

// Scope is what sync may commit and push by itself: the files of own skills, which are the
// skill folders under the sync.commit folders that the manifest does not list as copied.
type Scope struct {
	Dirs   []string
	Copied map[string]bool
}

// NewScope reads the manifest in the working tree.
func NewScope(repo string, rig config.Rig) (Scope, error) {
	copied, err := config.CopiedSkills(repo, rig)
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

// Pending is how sync sorts the uncommitted changes: own skills ready to commit, and every
// other changed file with the reason it waits.
type Pending struct {
	Ready   []Skill
	Waiting []state.Waiting
}

// Sort sorts the uncommitted changes. A skill is ready when it is not copied, nothing of it is
// staged, and no file or folder of it changed within quiet before now.
func Sort(repo string, changes []git.Change, scope Scope, quiet time.Duration, now time.Time) (Pending, error) {
	var pending Pending
	bySkill := map[Skill][]git.Change{}
	for _, c := range changes {
		skill, ok := scope.SkillOf(c.Path)
		if !ok {
			pending.Waiting = append(pending.Waiting, state.Waiting{Path: c.Path, Why: state.WaitOutside})
			continue
		}
		bySkill[skill] = append(bySkill[skill], c)
	}
	skills := make([]Skill, 0, len(bySkill))
	for skill := range bySkill {
		skills = append(skills, skill)
	}
	slices.SortFunc(skills, func(a, b Skill) int { return strings.Compare(a.Folder, b.Folder) })
	for _, skill := range skills {
		why, err := waits(repo, skill, bySkill[skill], scope, quiet, now)
		if err != nil {
			return Pending{}, err
		}
		if why == "" {
			pending.Ready = append(pending.Ready, skill)
			continue
		}
		for _, c := range bySkill[skill] {
			pending.Waiting = append(pending.Waiting, state.Waiting{Path: c.Path, Why: why})
		}
	}
	return pending, nil
}

func waits(repo string, skill Skill, changes []git.Change, scope Scope, quiet time.Duration, now time.Time) (state.WaitReason, error) {
	if scope.Copied[skill.Name] {
		return state.WaitCopied, nil
	}
	if slices.ContainsFunc(changes, func(c git.Change) bool { return c.Staged }) {
		// Committing would replace the staged version with the working tree's.
		return state.WaitStaged, nil
	}
	changed, err := lastChange(filepath.Join(repo, filepath.FromSlash(skill.Folder)))
	if err != nil {
		return "", err
	}
	if now.Sub(changed) < quiet {
		return state.WaitQuiet, nil
	}
	return "", nil
}

// lastChange is the newest modification time of a folder and everything in it. A deleted file
// leaves nothing to date, but it changes the folder that held it, so a deleted folder is dated
// by the nearest folder above it that still exists.
func lastChange(folder string) (time.Time, error) {
	var newest time.Time
	err := filepath.WalkDir(folder, func(_ string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		if info.ModTime().After(newest) {
			newest = info.ModTime()
		}
		return nil
	})
	if errors.Is(err, fs.ErrNotExist) {
		parent := filepath.Dir(folder)
		if parent == folder {
			return time.Time{}, err
		}
		if info, statErr := os.Lstat(parent); statErr == nil {
			return info.ModTime(), nil
		}
		return lastChange(parent)
	}
	return newest, err
}
