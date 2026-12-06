package sync

import (
	"errors"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/Aquitano/aqt-rig/internal/config"
	"github.com/Aquitano/aqt-rig/internal/git"
	"github.com/Aquitano/aqt-rig/internal/state"
)

// Pending is how sync sorts the uncommitted changes: own skills and marked files ready to
// commit, and every other changed file with the reason it waits.
type Pending struct {
	Ready   []config.Skill
	Files   []config.Mark
	Waiting []state.Waiting
}

// Sort sorts the uncommitted changes. A skill is ready when it is not copied, nothing of it is
// staged, and no file or folder of it changed within quiet before now. A file a link marks with
// sync: true is ready by the same guards.
func Sort(repo string, changes []git.Change, scope config.Scope, quiet time.Duration, now time.Time) (Pending, error) {
	var pending Pending
	bySkill := map[config.Skill][]git.Change{}
	byMark := map[config.Mark][]git.Change{}
	for _, c := range changes {
		if skill, ok := scope.SkillOf(c.Path); ok {
			bySkill[skill] = append(bySkill[skill], c)
			continue
		}
		if mark, ok := scope.MarkOf(c.Path); ok {
			byMark[mark] = append(byMark[mark], c)
			continue
		}
		pending.Waiting = append(pending.Waiting, state.Waiting{Path: c.Path, Why: state.WaitOutside})
	}
	for _, mark := range slices.SortedFunc(maps.Keys(byMark), func(a, b config.Mark) int { return strings.Compare(a.Path, b.Path) }) {
		why, err := markWaits(repo, mark, byMark[mark], quiet, now)
		if err != nil {
			return Pending{}, err
		}
		if why == "" {
			pending.Files = append(pending.Files, mark)
			continue
		}
		for _, c := range byMark[mark] {
			pending.Waiting = append(pending.Waiting, state.Waiting{Path: c.Path, Why: why})
		}
	}
	skills := make([]config.Skill, 0, len(bySkill))
	for skill := range bySkill {
		skills = append(skills, skill)
	}
	slices.SortFunc(skills, func(a, b config.Skill) int { return strings.Compare(a.Folder, b.Folder) })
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

// markWaits says why a marked file waits, as a skill does.
func markWaits(repo string, mark config.Mark, changes []git.Change, quiet time.Duration, now time.Time) (state.WaitReason, error) {
	if slices.ContainsFunc(changes, func(c git.Change) bool { return c.Staged }) {
		return state.WaitStaged, nil
	}
	path := filepath.Join(repo, filepath.FromSlash(mark.Path))
	nested, err := holdsRepo(path)
	if err != nil {
		return "", err
	}
	if nested {
		return state.WaitNestedRepo, nil
	}
	changed, err := lastChange(path)
	if err != nil {
		return "", err
	}
	if now.Sub(changed) < quiet {
		return state.WaitQuiet, nil
	}
	return "", nil
}

func waits(repo string, skill config.Skill, changes []git.Change, scope config.Scope, quiet time.Duration, now time.Time) (state.WaitReason, error) {
	if scope.Copied[skill.Name] {
		return state.WaitCopied, nil
	}
	if slices.ContainsFunc(changes, func(c git.Change) bool { return c.Staged }) {
		// Committing would replace the staged version with the working tree's.
		return state.WaitStaged, nil
	}
	folder := filepath.Join(repo, filepath.FromSlash(skill.Folder))
	nested, err := holdsRepo(folder)
	if err != nil {
		return "", err
	}
	if nested {
		return state.WaitNestedRepo, nil
	}
	changed, err := lastChange(folder)
	if err != nil {
		return "", err
	}
	if now.Sub(changed) < quiet {
		return state.WaitQuiet, nil
	}
	return "", nil
}

// holdsRepo says whether a .git is anywhere in folder: a cloned skill, or a repository cloned
// into one.
func holdsRepo(folder string) (bool, error) {
	found := false
	err := filepath.WalkDir(folder, func(_ string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.Name() == ".git" {
			found = true
			return fs.SkipAll
		}
		return nil
	})
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	return found, err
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
