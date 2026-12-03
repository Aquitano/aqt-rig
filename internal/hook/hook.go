// Package hook keeps the clone's git pre-push hook in step with hooks.pre-push in rig.yaml, and
// is the check that hook runs: a push that changes the TypeScript must carry a lock file that is
// fresh for it.
package hook

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/Aquitano/aqt-rig/internal/config"
	"github.com/Aquitano/aqt-rig/internal/git"
)

// marker is the line that makes a pre-push hook aqt-rig's own.
const marker = "# Written by aqt-rig for hooks.pre-push in rig.yaml; aqt-rig replaces or removes this file."

// Script is the pre-push hook aqt-rig writes. Without aqt-rig on PATH, or with one too old to know
// the hook command, which is wrong usage, it lets the push through, since a missing tool must not
// stop every push.
const Script = "#!/bin/sh\n" + marker + `
if ! command -v aqt-rig >/dev/null 2>&1; then
  echo "aqt-rig: not on PATH, so this push goes ahead without a check of rig.lock.yaml" >&2
  exit 0
fi
aqt-rig hook pre-push "$@"
code=$?
if [ "$code" -eq 2 ]; then
  echo "aqt-rig: this aqt-rig cannot check pushes, so this push goes ahead; upgrade aqt-rig" >&2
  exit 0
fi
exit "$code"
`

// Line is what an owner's own pre-push hook needs to check pushes too.
const Line = `aqt-rig hook pre-push "$@" || exit 1`

// Outcome is what Ensure did with the clone's pre-push hook.
type Outcome string

const (
	// Unchanged is a hook that already matched the setting.
	Unchanged Outcome = "unchanged"
	Installed Outcome = "installed"
	Removed   Outcome = "removed"
	// Foreign is a pre-push hook aqt-rig did not write, which stays.
	Foreign Outcome = "foreign"
	// Outside is a core.hooksPath outside the clone's git folder, where aqt-rig writes nothing.
	Outside Outcome = "outside"
)

// Result is the outcome and the hook file it is about.
type Result struct {
	Outcome Outcome
	Path    string
}

// Message is the line a command prints for the result, or "" when there is nothing to say.
func (r Result) Message() string {
	switch r.Outcome {
	case Installed:
		return "installed " + r.Path + ", which refuses a push whose " + config.LockFile + " is stale"
	case Removed:
		return "removed aqt-rig's " + r.Path + ", since rig.yaml does not ask for it"
	case Foreign:
		return r.Path + " is not aqt-rig's, so it stays; to check pushes, add this line to it before anything reads standard input: " + Line
	case Outside:
		return "core.hooksPath is outside the clone's git folder, so aqt-rig writes no hook there; to check pushes, add this line to " + r.Path + " before anything reads standard input: " + Line
	case Unchanged:
	}
	return ""
}

// NeedsOwner says whether the owner has to act: their own hook, or a hooks folder aqt-rig does not
// write, keeps pushes unchecked.
func (r Result) NeedsOwner() bool {
	return r.Outcome == Foreign || r.Outcome == Outside
}

// Wanted says whether rig.yaml asks for the hook: a TypeScript repo that commits its lock file and
// turns hooks.pre-push on.
func Wanted(rig config.Rig) bool {
	return rig.Config == config.TypeScript && rig.Lock == config.LockCommitted && rig.Hooks.PrePush
}

// Ensure makes the clone's pre-push hook match want: it writes aqt-rig's hook, or removes it, and
// leaves a hook someone else wrote alone.
func Ensure(ctx context.Context, repo string, want bool) (Result, error) {
	dir, inside, err := hooksDir(ctx, repo)
	if err != nil {
		return Result{}, err
	}
	path := filepath.Join(dir, "pre-push")
	found, err := inspect(path)
	if err != nil {
		return Result{}, err
	}
	switch {
	case !want && found == oursOld || !want && found == oursCurrent:
		if err := os.Remove(path); err != nil {
			return Result{}, fmt.Errorf("remove %s: %w", path, err)
		}
		return Result{Removed, path}, nil
	case !want || found == oursCurrent:
		return Result{Unchanged, path}, nil
	case found == foreign:
		return Result{Foreign, path}, nil
	case !inside:
		return Result{Outside, path}, nil
	}
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return Result{}, fmt.Errorf("create %s: %w", dir, err)
	}
	if err := write(path, found == none); err != nil {
		return Result{}, fmt.Errorf("write %s: %w", path, err)
	}
	return Result{Installed, path}, nil
}

// write writes the hook. A new one is created only where nothing is, so it never follows a link
// that appeared meanwhile; an older hook of aqt-rig's is a regular file it replaces.
func write(path string, create bool) error {
	flags := os.O_WRONLY | os.O_TRUNC
	if create {
		flags = os.O_WRONLY | os.O_CREATE | os.O_EXCL
	}
	//nolint:gosec // git runs a hook only when it is executable.
	file, err := os.OpenFile(path, flags, 0o755)
	if err != nil {
		return err
	}
	_, err = file.WriteString(Script)
	return errors.Join(err, file.Close())
}

// existing is what is at the hook's path.
type existing int

const (
	none existing = iota
	// oursOld is a hook aqt-rig wrote with other text, such as an older version's.
	oursOld
	oursCurrent
	foreign
)

// inspect never follows a link: a pre-push that is a link, even to aqt-rig's own text or to
// nothing, is someone else's.
func inspect(path string) (existing, error) {
	info, err := os.Lstat(path)
	if err == nil && !info.Mode().IsRegular() {
		return foreign, nil
	}
	data, err := os.ReadFile(path)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return none, nil
	case err != nil:
		return none, fmt.Errorf("read %s: %w", path, err)
	case !isOurs(data):
		return foreign, nil
	case string(data) == Script:
		return oursCurrent, nil
	}
	return oursOld, nil
}

func isOurs(data []byte) bool {
	lines := strings.SplitN(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n", 3)
	return len(lines) > 1 && lines[1] == marker
}

// hooksDir is the folder git takes hooks from, core.hooksPath included, and whether it is inside
// the clone's git folder, where aqt-rig may write.
func hooksDir(ctx context.Context, repo string) (dir string, inside bool, err error) {
	r := git.Repo{Dir: repo}
	dir, err = r.GitPath(ctx, "hooks")
	if err != nil {
		return "", false, err
	}
	gitDir, err := r.GitPath(ctx, ".")
	if err != nil {
		return "", false, err
	}
	realDir, err := resolve(dir)
	if err != nil {
		return "", false, err
	}
	realGitDir, err := resolve(gitDir)
	if err != nil {
		return "", false, err
	}
	rel, err := filepath.Rel(realGitDir, realDir)
	inside = err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
	return dir, inside, nil
}

// resolve follows the links in path, also when its last parts do not exist yet.
func resolve(path string) (string, error) {
	resolved, err := filepath.EvalSymlinks(path)
	if !errors.Is(err, fs.ErrNotExist) {
		return resolved, err
	}
	parent := filepath.Dir(path)
	if parent == path {
		return path, nil
	}
	realParent, err := resolve(parent)
	return filepath.Join(realParent, filepath.Base(path)), err
}

// zero is the object name git gives a ref that does not exist on one side of a push, in either
// hash format.
func zero(sha string) bool {
	return strings.Trim(sha, "0") == ""
}

// PrePush checks the refs a push sends, as git's pre-push hook gets them on standard input, and
// fails for the first that carries a stale lock file while changing what the lock file is built
// from.
func PrePush(ctx context.Context, repo, remote string, refs io.Reader, out io.Writer) error {
	r := git.Repo{Dir: repo}
	lines := bufio.NewScanner(refs)
	for lines.Scan() {
		fields := strings.Fields(lines.Text())
		if len(fields) != 4 {
			continue
		}
		if err := checkRef(ctx, r, remote, fields[0], fields[1], fields[3], out); err != nil {
			return err
		}
	}
	return lines.Err()
}

func checkRef(ctx context.Context, r git.Repo, remote, ref, local, remoteSHA string, out io.Writer) error {
	if zero(local) {
		return nil
	}
	pushed, err := lockAt(ctx, r, local)
	if err != nil {
		return err
	}
	if pushed.Rig.Config != config.TypeScript || pushed.Rig.Lock != config.LockCommitted {
		return nil
	}
	base, err := rangeStart(ctx, r, remote, local, remoteSHA)
	if err != nil {
		return err
	}
	changed, err := changedInputs(ctx, r, base, local, pushed)
	if err != nil || len(changed) == 0 {
		return err
	}
	short := local[:min(7, len(local))]
	switch pushed.Status.State {
	case config.LockFresh:
		return nil
	case config.LockNewer:
		fmt.Fprintf(out, "aqt-rig: %s at %s %s, so this push goes ahead unchecked\n", config.LockFile, short, pushed.Status.Why)
		return nil
	case config.LockStale, config.LockMissing, config.LockEdited:
	}
	return fmt.Errorf("refused the push of %s: %s at %s is %s (%s), and the push changes %s; run aqt-rig build, commit %s, and push again",
		ref, config.LockFile, short, pushed.Status.State, pushed.Status.Why, strings.Join(changed, ", "), config.LockFile)
}

func lockAt(ctx context.Context, r git.Repo, rev string) (config.CommitLock, error) {
	return config.LockAt(func(paths []string) (map[string][]byte, error) { return r.ReadFilesAt(ctx, rev, paths) })
}

// rangeStart is the commit the push starts from: the remote's, or for a new branch or one this
// clone does not have, the merge base with the remote's default branch. It is "" when there is
// none, and every file of the pushed commit counts as changed.
func rangeStart(ctx context.Context, r git.Repo, remote, local, remoteSHA string) (string, error) {
	if !zero(remoteSHA) {
		if _, err := r.Resolve(ctx, remoteSHA); err == nil {
			return remoteSHA, nil
		}
	}
	return r.MergeBase(ctx, local, "refs/remotes/"+remote+"/HEAD")
}

// changedInputs lists what the lock file is built from that differs between base and the pushed
// commit: rig.ts, the lock file, a file the lock file at either end lists, and rig.yaml when its
// runtime differs. Without a base, every one of them that the pushed commit has counts.
func changedInputs(ctx context.Context, r git.Repo, base, local string, pushed config.CommitLock) ([]string, error) {
	inputs := slices.Concat([]string{config.EntryFile, config.LockFile}, pushed.Inputs)
	if base == "" {
		present, err := r.ReadAt(ctx, local, inputs)
		return slices.Sorted(maps.Keys(present)), err
	}
	start, err := lockAt(ctx, r, base)
	if err != nil {
		return nil, err
	}
	inputs = append(inputs, start.Inputs...)
	paths, err := r.ChangedPaths(ctx, base, local)
	if err != nil {
		return nil, err
	}
	changed := slices.DeleteFunc(paths, func(path string) bool { return !slices.Contains(inputs, path) })
	if config.RuntimeIn(start.Files["rig.yaml"]) != config.RuntimeIn(pushed.Files["rig.yaml"]) {
		changed = append(changed, "rig.yaml")
	}
	slices.Sort(changed)
	return slices.Compact(changed), nil
}
