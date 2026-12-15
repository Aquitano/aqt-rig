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

// quiet is how long a skill or a marked file stays unchanged before sync commits it.
const quiet = 10 * time.Minute

// Sort sorts the uncommitted changes. A skill is ready when it is not copied, nothing of it is
// staged, and no file or folder of it changed within quiet before now. A file a link marks with
// sync: true is ready by the same guards.
func Sort(repo string, changes []git.Change, scope config.Scope, now time.Time) (Pending, error) {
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
	var err error
	pending.Files, err = ready(byMark, func(m config.Mark) string { return m.Path }, &pending.Waiting, func(mark config.Mark, changes []git.Change) (state.WaitReason, error) {
		return waits(repo, mark.Path, changes, now)
	})
	if err != nil {
		return Pending{}, err
	}
	pending.Ready, err = ready(bySkill, func(s config.Skill) string { return s.Folder }, &pending.Waiting, func(skill config.Skill, changes []git.Change) (state.WaitReason, error) {
		if scope.Copied[skill.Name] {
			return state.WaitCopied, nil
		}
		return waits(repo, skill.Folder, changes, now)
	})
	if err != nil {
		return Pending{}, err
	}
	return pending, nil
}

// ready are the keys of groups whose changes why finds nothing to wait for, sorted by key. It adds
// the changes of the other keys to waiting, with the reason why gives.
func ready[K comparable](groups map[K][]git.Change, key func(K) string, waiting *[]state.Waiting, why func(K, []git.Change) (state.WaitReason, error)) ([]K, error) {
	var found []K
	for _, k := range slices.SortedFunc(maps.Keys(groups), func(a, b K) int { return strings.Compare(key(a), key(b)) }) {
		reason, err := why(k, groups[k])
		if err != nil {
			return nil, err
		}
		if reason == "" {
			found = append(found, k)
			continue
		}
		for _, c := range groups[k] {
			*waiting = append(*waiting, state.Waiting{Path: c.Path, Why: reason})
		}
	}
	return found, nil
}

// waits says why the changes of path, the folder of a skill or a marked file in repo, wait.
func waits(repo, path string, changes []git.Change, now time.Time) (state.WaitReason, error) {
	if slices.ContainsFunc(changes, func(c git.Change) bool { return c.Staged }) {
		// Committing would replace the staged version with the working tree's.
		return state.WaitStaged, nil
	}
	changed, nested, err := lastChange(filepath.Join(repo, filepath.FromSlash(path)))
	switch {
	case err != nil:
		return "", err
	case nested:
		return state.WaitNestedRepo, nil
	case now.Sub(changed) < quiet:
		return state.WaitQuiet, nil
	}
	return "", nil
}

// lastChange is the newest modification time of path and everything in it, unless nested says a
// .git is somewhere in it: a cloned skill, or a repository cloned into one. A deleted file leaves
// nothing to date, but it changes the folder that held it, so a deleted path is dated by the
// nearest folder above it that still exists.
func lastChange(path string) (newest time.Time, nested bool, err error) {
	err = filepath.WalkDir(path, func(name string, d fs.DirEntry, err error) error {
		if err == nil && d.Name() == ".git" {
			nested = true
			return fs.SkipAll
		}
		var info fs.FileInfo
		if err == nil {
			info, err = d.Info()
		}
		if errors.Is(err, fs.ErrNotExist) && name != path {
			// It went while the walk ran, and what is left may still hold a .git.
			return nil
		}
		if err != nil {
			return err
		}
		if info.ModTime().After(newest) {
			newest = info.ModTime()
		}
		return nil
	})
	if errors.Is(err, fs.ErrNotExist) {
		parent := filepath.Dir(path)
		if parent == path {
			return time.Time{}, false, err
		}
		if info, statErr := os.Lstat(parent); statErr == nil {
			return info.ModTime(), false, nil
		}
		newest, _, err = lastChange(parent)
		return newest, false, err
	}
	return newest, nested, err
}
