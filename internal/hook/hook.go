// Package hook installs the clone's git pre-push hook, and is the check that hook runs: a push
// that changes the TypeScript must carry a rig.ts that builds a config without problems.
package hook

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"github.com/Aquitano/aqt-rig/internal/config"
	"github.com/Aquitano/aqt-rig/internal/git"
	"github.com/Aquitano/aqt-rig/internal/links"
	"github.com/Aquitano/aqt-rig/internal/rigdata"
	"github.com/Aquitano/aqt-rig/internal/state"
)

// marker is the line that makes a pre-push hook aqt-rig's own, and earlierMarker the one releases
// before 0.8.0 wrote, whose hook aqt-rig replaces too.
const (
	marker        = "# Written by aqt-rig, which replaces this file; a pre-push hook of your own in its place stays."
	earlierMarker = "# Written by aqt-rig for hooks.pre-push in rig.yaml; aqt-rig replaces or removes this file."
)

// Script is the pre-push hook aqt-rig writes. Without aqt-rig on PATH, or with one too old to know
// the hook command, which is wrong usage, it lets the push through, since a missing tool must not
// stop every push.
const Script = "#!/bin/sh\n" + marker + `
if ! command -v aqt-rig >/dev/null 2>&1; then
  echo "aqt-rig: not on PATH, so this push goes ahead without a check of rig.ts" >&2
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
	// Unchanged is aqt-rig's current hook, already in place.
	Unchanged Outcome = "unchanged"
	Installed Outcome = "installed"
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
		return "installed " + r.Path + ", which refuses a push whose " + config.EntryFile + " does not build"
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

// Ensure writes aqt-rig's pre-push hook into the clone, or replaces an older one of aqt-rig's, and
// leaves a hook someone else wrote alone.
func Ensure(ctx context.Context, repo string) (Result, error) {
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
	case found == oursCurrent:
		return Result{Unchanged, path}, nil
	case found == foreign:
		return Result{Foreign, path}, nil
	case !inside:
		return Result{Outside, path}, nil
	}
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return Result{}, fmt.Errorf("create %s: %w", dir, err)
	}
	err = state.WriteScript(path, []byte(Script), func() error {
		// A hook or a link that appeared meanwhile is someone else's.
		if now, err := inspect(path); err != nil || now != found {
			return errors.Join(err, errHookChanged)
		}
		return nil
	})
	if err != nil {
		return Result{}, fmt.Errorf("write %s: %w", path, err)
	}
	return Result{Installed, path}, nil
}

var errHookChanged = errors.New("it changed while aqt-rig wrote its own")

// existing is what is at the hook's path.
type existing int

const (
	none existing = iota
	// oursOld is a hook aqt-rig wrote with other text, such as an older version's, or one git skips
	// since it is not executable.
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
	var data []byte
	if err == nil {
		data, err = os.ReadFile(path)
	}
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return none, nil
	case err != nil:
		return none, fmt.Errorf("read %s: %w", path, err)
	case !isOurs(data):
		return foreign, nil
	case string(data) == Script && (runtime.GOOS == "windows" || info.Mode().Perm()&0o100 != 0):
		return oursCurrent, nil
	}
	return oursOld, nil
}

func isOurs(data []byte) bool {
	lines := strings.SplitN(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n", 3)
	return len(lines) > 1 && (lines[1] == marker || lines[1] == earlierMarker)
}

// hooksDir is the folder git takes hooks from, core.hooksPath included, and whether it is inside
// the clone's git folder, where aqt-rig may write.
func hooksDir(ctx context.Context, repo string) (dir string, inside bool, err error) {
	dir, gitDir, err := git.Repo{Dir: repo}.HooksDir(ctx)
	if err != nil {
		return "", false, err
	}
	return dir, links.Within(links.Canonical(dir), links.Canonical(gitDir)), nil
}

// zero is the object name git gives a ref that does not exist on one side of a push, in either
// hash format.
func zero(sha string) bool {
	return strings.Trim(sha, "0") == ""
}

// Build builds the repo in dir, which holds only the build's inputs of a commit that holds files,
// and returns the problems of what it built. changed are the paths the push changes, or nil when
// every file counts as changed. It fails when rig.ts does not parse or throws.
type Build func(ctx context.Context, dir string, files []config.CommitFile, changed []string) (problems []string, err error)

// PrePush checks the refs a push sends, as git's pre-push hook gets them on standard input, and
// fails for the first whose rig.ts does not build, or builds a config with problems, while the push
// changes what the build reads.
func PrePush(ctx context.Context, repo, remote string, refs io.Reader, build Build) error {
	r := git.Repo{Dir: repo}
	lines := bufio.NewScanner(refs)
	for lines.Scan() {
		fields := strings.Fields(lines.Text())
		if len(fields) != 4 {
			continue
		}
		if err := checkRef(ctx, r, remote, fields[0], fields[1], fields[3], build); err != nil {
			return err
		}
	}
	return lines.Err()
}

func checkRef(ctx context.Context, r git.Repo, remote, ref, local, remoteSHA string, build Build) error {
	if zero(local) {
		return nil
	}
	base, err := rangeStart(ctx, r, remote, local, remoteSHA)
	if err != nil {
		return err
	}
	entries, err := r.Tree(ctx, local, "")
	if err != nil {
		return err
	}
	changed, paths, err := changesInput(ctx, r, base, local, entries)
	if err != nil || !changed {
		return err
	}
	short := local[:min(7, len(local))]
	notAFile := func(name string) error {
		if kind := kindAt(entries, name); kind != "" {
			return fmt.Errorf("refused the push of %s: %s at %s is %s, where aqt-rig reads a file", ref, name, short, kind)
		}
		return nil
	}
	if err := notAFile("rig.yaml"); err != nil {
		return err
	}
	rig := slices.IndexFunc(entries, func(e git.TreeEntry) bool { return e.Path == "rig.yaml" })
	if rig < 0 {
		return nil
	}
	read, err := r.ReadObjects(ctx, []string{entries[rig].Object})
	if err != nil {
		return err
	}
	data, ok := read[entries[rig].Object]
	if !ok {
		return fmt.Errorf("refused the push of %s: git has no content for rig.yaml at %s, so its config was not checked; git fetch --refetch gets it again", ref, short)
	}
	if err := notAFile(".env.schema"); err != nil {
		return err
	}
	if _, err := config.ParseRig(data); err != nil {
		return fmt.Errorf("refused the push of %s: rig.yaml at %s does not parse: %w", ref, short, err)
	}
	problems, err := buildAt(ctx, r, local, entries, paths, build)
	if err != nil {
		return fmt.Errorf("refused the push of %s: %s at %s does not build: %w", ref, config.EntryFile, short, err)
	}
	if len(problems) > 0 {
		return fmt.Errorf("refused the push of %s: the config at %s has problems:\n%s", ref, short, strings.Join(problems, "\n"))
	}
	return nil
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

// changesInput says whether the trees of base and the pushed commit differ in a build input, or
// in what a link or a template may name: a path deleted or turned into another kind of entry, or
// a link added or pointed elsewhere, and lists the paths that differ. Without a base, every file
// counts as changed, and paths is nil.
func changesInput(ctx context.Context, r git.Repo, base, local string, entries []git.TreeEntry) (changed bool, paths []string, err error) {
	if base == "" {
		return true, nil, nil
	}
	changes, err := r.Changes(ctx, base, local)
	for _, c := range changes {
		paths = append(paths, c.Path)
	}
	return slices.ContainsFunc(changes, func(c git.TreeChange) bool {
		return c.Status == "D" || c.Status == "T" || c.Mode == linkMode || (buildInput(c.Path) && !inSkill(entries, c.Path))
	}), paths, err
}

// kindAt is what the commit holds at name when that is not a file: a link, a submodule or a
// folder. It is "" for a file or nothing.
func kindAt(entries []git.TreeEntry, name string) string {
	for _, e := range entries {
		switch {
		case e.Path == name && e.Mode == linkMode:
			return "a link"
		case e.Path == name && !e.Regular():
			return "a submodule"
		case strings.HasPrefix(e.Path, name+"/"):
			return "a folder"
		}
	}
	return ""
}

// buildInput says whether the build reads file: rig.yaml, a file rig.ts may import, a value
// sync() shares or what is under its path, or what is at .env.schema, whose types the build removes but which fails it when
// it is not a file. A skill is no input, so a push that only adds or edits skills, as sync makes
// one, is not checked. A push that deletes one is, through changesInput, for a link to it, and the
// build leaves out the skill names, which such a push leaves stale, unless it changes a file the
// build reads.
func buildInput(file string) bool {
	return file == "rig.yaml" || strings.HasPrefix(file, "rig.yaml/") || file == ".env.schema" || strings.HasPrefix(file, ".env.schema/") ||
		slices.Contains([]string{".ts", ".mts", ".js", ".mjs"}, path.Ext(file)) || rigdata.Supported(file) ||
		preferenceInput(file)
}

// inSkill says whether file is in the folder of a skill. rig.ts can import it, but a push that only
// adds or edits skills passes without a build.
func inSkill(entries []git.TreeEntry, file string) bool {
	for dir := path.Dir(file); dir != "."; dir = path.Dir(dir) {
		if slices.ContainsFunc(entries, func(e git.TreeEntry) bool { return e.Path == path.Join(dir, config.SkillFile) }) {
			return true
		}
	}
	return false
}

// preferenceInput says whether file is the file of a value sync() shares, or is under its path,
// where a folder fails the build.
func preferenceInput(file string) bool {
	rest, ok := strings.CutPrefix(file, config.PreferencesDir+"/")
	name, _, _ := strings.Cut(rest, "/")
	return ok && path.Ext(name) == ".json"
}

// buildAt builds the inputs of commit rev, whose tree holds entries, never the working tree's, in
// a temporary folder. Its error names files by their paths in the repo.
func buildAt(ctx context.Context, r git.Repo, rev string, entries []git.TreeEntry, changed []string, build Build) (problems []string, err error) {
	listed, err := commitFiles(ctx, r, entries)
	if err != nil {
		return nil, err
	}
	dir, err := os.MkdirTemp("", "aqt-rig-pre-push-*")
	if err != nil {
		return nil, err
	}
	defer func() { err = errors.Join(err, os.RemoveAll(dir)) }()
	// Links and submodules stay out: one rig.ts never imports changes nothing, and an import
	// through one fails as a missing file.
	files := slices.DeleteFunc(slices.Clone(entries), func(e git.TreeEntry) bool { return !e.Regular() || !buildInput(e.Path) })
	if err := r.WriteFiles(ctx, rev, files, dir); err != nil {
		return nil, err
	}
	problems, err = build(ctx, dir, listed, changed)
	if err != nil {
		text := err.Error()
		for _, prefix := range folderSpellings(dir) {
			text = strings.ReplaceAll(text, prefix+string(filepath.Separator), "")
			text = strings.ReplaceAll(text, filepath.ToSlash(prefix)+"/", "")
		}
		return nil, inRepoError{text: text, err: err}
	}
	return problems, nil
}

// linkMode is git's mode for a symbolic link.
const linkMode = "120000"

// commitFiles is a tree with the target of each link, so a check can follow it.
func commitFiles(ctx context.Context, r git.Repo, entries []git.TreeEntry) ([]config.CommitFile, error) {
	var links []string
	for _, e := range entries {
		if e.Mode == linkMode {
			links = append(links, e.Object)
		}
	}
	targets, err := r.ReadObjects(ctx, links)
	if err != nil {
		return nil, err
	}
	files := make([]config.CommitFile, 0, len(entries))
	for _, e := range entries {
		files = append(files, config.CommitFile{Path: e.Path, Mode: e.Mode, Target: string(targets[e.Object])})
	}
	return files, nil
}

// inRepoError is a build error whose text names files by their paths in the repo.
type inRepoError struct {
	text string
	err  error
}

func (e inRepoError) Error() string { return e.text }
func (e inRepoError) Unwrap() error { return e.err }

// folderSpellings are dir and, where they differ, the path its links resolve to.
func folderSpellings(dir string) []string {
	if resolved, err := filepath.EvalSymlinks(dir); err == nil && resolved != dir {
		return []string{resolved, dir}
	}
	return []string{dir}
}
