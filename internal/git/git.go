// Package git runs git without prompts, without optional locks and with a timeout.
package git

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/Aquitano/aqt-rig/internal/command"
)

const (
	timeout        = time.Minute
	networkTimeout = 2 * time.Minute
)

// Message is what git said, or the error when it said nothing.
func Message(err error) string {
	var gitErr *command.Error
	if errors.As(err, &gitErr) && gitErr.Stderr != "" {
		return gitErr.Stderr
	}
	return err.Error()
}

// ExitCode is git's exit code when err is a git command that ran and failed, and -1 otherwise.
func ExitCode(err error) int {
	var gitErr *command.Error
	if errors.As(err, &gitErr) {
		return gitErr.Code
	}
	return -1
}

// quietEnv keeps git from waiting for anyone: no terminal prompt, no askpass program (an empty
// GIT_ASKPASS also skips core.askPass and SSH_ASKPASS), no credential window.
var quietEnv = []string{
	"GIT_TERMINAL_PROMPT=0",
	"GIT_ASKPASS=",
	"GCM_INTERACTIVE=never",
	"GIT_OPTIONAL_LOCKS=0",
}

type scaffold struct{}

// Scaffold marks the git commands that run with the context it returns as commands in a folder
// new builds in and then renames. They read only the repository in that folder, never one the
// environment points at, and start no core.fsmonitor daemon, which after the rename could no
// longer be stopped through git and would live on until logoff.
func Scaffold(ctx context.Context) context.Context {
	return context.WithValue(ctx, scaffold{}, true)
}

// scoped is the config a command run with ctx gets on its command line, where it wins over
// every config file.
func scoped(ctx context.Context) []string {
	if ctx.Value(scaffold{}) != nil {
		return []string{"-c", "core.fsmonitor=false"}
	}
	return nil
}

// Repo is a checkout that git commands run in.
type Repo struct {
	Dir string
	// env is added to every command's environment.
	env []string
	// own drops the variables of the environment that point git at another repository.
	own bool
	// sshSet says sshEnv holds the networkEnv computed from git config for Fetch and Push.
	sshSet bool
	sshEnv []string
}

// Scratch is a copy of r whose commands write new objects into dir and read the checkout's
// objects without changing them. A dry run uses it.
func (r Repo) Scratch(ctx context.Context, dir string) (Repo, error) {
	store, err := r.text(ctx, "rev-parse", "--path-format=absolute", "--git-path", "objects")
	if err != nil {
		return Repo{}, err
	}
	out := r
	out.env = append([]string{"GIT_OBJECT_DIRECTORY=" + dir, "GIT_ALTERNATE_OBJECT_DIRECTORIES=" + store}, r.env...)
	return out, nil
}

func (r Repo) run(ctx context.Context, args ...string) ([]byte, error) {
	return r.runWith(ctx, timeout, nil, nil, args...)
}

func (r Repo) runWith(ctx context.Context, limit time.Duration, extra []string, input io.Reader, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", slices.Concat([]string{"-C", r.Dir, "--no-optional-locks"}, scoped(ctx), args)...)
	inherited := os.Environ()
	if r.own || ctx.Value(scaffold{}) != nil {
		inherited = withoutRepoLocation(inherited)
	}
	cmd.Env = append(append(append(inherited, quietEnv...), r.env...), extra...)
	cmd.WaitDelay = command.OutputWait
	var stdout, stderr bytes.Buffer
	cmd.Stdin, cmd.Stdout, cmd.Stderr = input, &stdout, &stderr
	err := cmd.Run()
	if err == nil {
		return stdout.Bytes(), nil
	}
	if ctx.Err() != nil {
		err = fmt.Errorf("stopped after %s: %w", limit, ctx.Err())
	}
	return stdout.Bytes(), command.NewError("git", args, stderr.String(), err)
}

func (r Repo) text(ctx context.Context, args ...string) (string, error) {
	out, err := r.run(ctx, args...)
	return strings.TrimSpace(string(out)), err
}

// Change is one path with uncommitted changes, as a slash path relative to the repo.
type Change struct {
	Path string
	// Staged says the index differs from HEAD for this path.
	Staged bool
}

// Status lists the paths with uncommitted changes, untracked ones included. It does not touch
// the index.
func (r Repo) Status(ctx context.Context) ([]Change, error) {
	out, err := r.run(ctx, "status", "--porcelain=v1", "-z", "-uall", "--no-renames")
	if err != nil {
		return nil, err
	}
	var changes []Change
	for _, entry := range splitZ(out) {
		if len(entry) < 4 {
			continue
		}
		changes = append(changes, Change{Path: entry[3:], Staged: entry[0] != ' ' && entry[0] != '?'})
	}
	return changes, nil
}

// Ignored lists the untracked files that the ignore rules hide from Status.
func (r Repo) Ignored(ctx context.Context) ([]string, error) {
	out, err := r.run(ctx, "ls-files", "-z", "--others", "--ignored", "--exclude-standard")
	return splitZ(out), err
}

// InWorkTree says whether dir is inside a git working tree.
func InWorkTree(ctx context.Context, dir string) bool {
	if !hasGitUpwards(dir, false) {
		return false
	}
	inside, err := Repo{Dir: dir}.text(ctx, "rev-parse", "--is-inside-work-tree")
	return err == nil && inside == "true"
}

// hasGitUpwards says whether git could find a repository for dir, so a folder outside every
// checkout avoids starting git. When the environment points git at a repository, git decides.
func hasGitUpwards(dir string, allowBare bool) bool {
	if _, ok := os.LookupEnv("GIT_DIR"); ok {
		return true
	}
	if _, ok := os.LookupEnv("GIT_WORK_TREE"); ok {
		return true
	}
	if dir == "" {
		dir = "."
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		return true
	}
	if allowBare {
		if _, err := os.Lstat(filepath.Join(abs, "HEAD")); err == nil {
			return true
		}
	}
	roots := []string{abs}
	if resolved, err := filepath.EvalSymlinks(abs); err == nil && resolved != abs {
		roots = append(roots, resolved)
	}
	for _, root := range roots {
		for p := root; ; p = filepath.Dir(p) {
			if _, err := os.Lstat(filepath.Join(p, ".git")); err == nil {
				return true
			}
			if parent := filepath.Dir(p); parent == p {
				break
			}
		}
	}
	return false
}

// Files lists the files below Dir that git tracks or would track, as slash paths relative to
// Dir: tracked ones that are still in the working tree, and untracked ones the ignore rules do
// not hide.
func (r Repo) Files(ctx context.Context) ([]string, error) {
	out, err := r.run(ctx, "ls-files", "-z", "--cached", "--others", "--exclude-standard")
	if err != nil {
		return nil, err
	}
	var files []string
	for _, file := range splitZ(out) {
		if _, err := os.Lstat(filepath.Join(r.Dir, filepath.FromSlash(file))); err == nil {
			files = append(files, file)
		}
	}
	return files, nil
}

// WorkTreeFiles lists Files when Dir is inside a git working tree, in one git call when it is.
func (r Repo) WorkTreeFiles(ctx context.Context) ([]string, bool, error) {
	if !hasGitUpwards(r.Dir, false) {
		return nil, false, nil
	}
	files, err := r.Files(ctx)
	if err == nil {
		return files, true, nil
	}
	if ExitCode(err) == 128 && !InWorkTree(ctx, r.Dir) {
		return nil, false, nil
	}
	return nil, true, err
}

// Uncommitted lists the files with uncommitted changes, untracked ones included, as slash
// paths relative to the repo. It does not touch the index.
func Uncommitted(ctx context.Context, repo string) (map[string]bool, error) {
	changes, err := Repo{Dir: repo}.Status(ctx)
	if err != nil {
		return nil, err
	}
	paths := make(map[string]bool, len(changes))
	for _, c := range changes {
		paths[c.Path] = true
	}
	return paths, nil
}

// Head is the commit HEAD points at, or "" outside a repository and before the first commit.
func Head(ctx context.Context, repo string) string {
	if !hasGitUpwards(repo, true) {
		return ""
	}
	head, err := Repo{Dir: repo}.Resolve(ctx, "HEAD")
	if err != nil {
		return ""
	}
	return head
}

// Own is the checkout in repo itself, or false when repo has no .git. Its commands read the git
// dir that .git is or names, never one of a checkout around repo or one the environment points
// at, and they fetch no object a partial clone left out, so reading changes nothing.
func Own(repo string) (Repo, bool, error) {
	dot := filepath.Join(repo, ".git")
	_, err := os.Lstat(dot)
	if errors.Is(err, fs.ErrNotExist) {
		return Repo{}, false, nil
	}
	if err != nil {
		return Repo{}, false, err
	}
	env := []string{"GIT_DIR=" + dot, "GIT_CEILING_DIRECTORIES=" + filepath.Dir(repo), "GIT_NO_LAZY_FETCH=1"}
	return Repo{Dir: repo, env: env, own: true}, true, nil
}

// HeadCommit is the commit HEAD names, looked up by the exact name of its branch, or "" on a
// branch with no ref yet. A branch whose commit is missing still names it, and a ref git cannot
// read is an error.
func (r Repo) HeadCommit(ctx context.Context) (string, error) {
	ref, err := r.text(ctx, "symbolic-ref", "-q", "HEAD")
	if ExitCode(err) == 1 {
		out, err := r.text(ctx, "show-ref", "--verify", "HEAD")
		commit, _, _ := strings.Cut(out, " ")
		return commit, err
	}
	if err != nil {
		return "", err
	}
	out, err := r.text(ctx, "for-each-ref", "--format=%(refname) %(objectname)", ref)
	if err != nil {
		return "", err
	}
	for line := range strings.Lines(out) {
		if name, commit, ok := strings.Cut(strings.TrimSpace(line), " "); ok && name == ref {
			return commit, nil
		}
	}
	// for-each-ref passes over a broken ref, so only show-ref --exists tells it from no ref. Git
	// before 2.43 has no --exists and exits 129; refStored answers there.
	_, err = r.run(ctx, "show-ref", "--exists", ref)
	stored := err == nil
	switch {
	case ExitCode(err) == 129:
		if stored, err = r.refStored(ctx, ref); err != nil {
			return "", err
		}
	case err != nil && ExitCode(err) != 2:
		return "", err
	}
	if !stored {
		return "", nil
	}
	return "", fmt.Errorf("git cannot read %s", ref)
}

// refStored says ref is a loose file or a line of packed-refs, which is where git before 2.43,
// which has no reftable, stores refs.
func (r Repo) refStored(ctx context.Context, ref string) (bool, error) {
	common, err := r.text(ctx, "rev-parse", "--git-common-dir")
	if err != nil {
		return false, err
	}
	if !filepath.IsAbs(common) {
		common = filepath.Join(r.Dir, common)
	}
	info, err := os.Lstat(filepath.Join(common, filepath.FromSlash(ref)))
	if err == nil {
		return !info.IsDir(), nil
	}
	if !errors.Is(err, fs.ErrNotExist) {
		return false, err
	}
	packed, err := os.ReadFile(filepath.Join(common, "packed-refs"))
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	for line := range strings.Lines(string(packed)) {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, "#") && !strings.HasPrefix(line, "^") && strings.HasSuffix(line, " "+ref) {
			return true, nil
		}
	}
	return false, nil
}

// Branch is the branch HEAD is on, or "" for a detached HEAD.
func (r Repo) Branch(ctx context.Context) (string, error) {
	branch, err := r.text(ctx, "symbolic-ref", "-q", "--short", "HEAD")
	if ExitCode(err) == 1 {
		return "", nil
	}
	return branch, err
}

// Upstream is where a branch pulls from: the remote, the branch's ref on that remote, and the
// local ref that tracks it.
type Upstream struct {
	Remote   string
	Merge    string
	Tracking string
}

// Upstream reads the upstream of branch. ok is false when it has none, or when it is a local
// branch.
func (r Repo) Upstream(ctx context.Context, branch string) (Upstream, bool, error) {
	u, ok, _, err := r.upstreamWithConfig(ctx, branch, `^branch\..*\.(remote|merge)$`)
	return u, ok, err
}

// UpstreamAndNetwork reads the upstream of branch and caches the repo's SSH configuration for
// later Fetch and Push calls in one git config run.
func (r Repo) UpstreamAndNetwork(ctx context.Context, branch string) (Upstream, bool, Repo, error) {
	u, ok, cfg, err := r.upstreamWithConfig(ctx, branch, `^(core\.sshcommand|branch\..*\.(remote|merge))$`)
	if err != nil {
		return Upstream{}, false, r, err
	}
	r.sshSet = true
	r.sshEnv = sshEnvFrom(cfg["core.sshcommand"])
	return u, ok, r, nil
}

func (r Repo) upstreamWithConfig(ctx context.Context, branch, pattern string) (Upstream, bool, map[string]string, error) {
	cfg, err := r.configMap(ctx, pattern)
	if err != nil {
		return Upstream{}, false, nil, err
	}
	remote := cfg["branch."+branch+".remote"]
	if remote == "" || remote == "." {
		return Upstream{}, false, cfg, nil
	}
	merge := cfg["branch."+branch+".merge"]
	if merge == "" {
		return Upstream{}, false, cfg, nil
	}
	tracking, err := r.text(ctx, "rev-parse", "--symbolic-full-name", branch+"@{upstream}")
	if ExitCode(err) == 128 {
		return Upstream{}, false, cfg, nil
	}
	if err != nil || !strings.HasPrefix(tracking, "refs/remotes/") {
		return Upstream{}, false, cfg, err
	}
	return Upstream{Remote: remote, Merge: merge, Tracking: tracking}, true, cfg, nil
}

// HasRemote says whether the repo has any remote configured.
func (r Repo) HasRemote(ctx context.Context) (bool, error) {
	remotes, err := r.text(ctx, "remote")
	return remotes != "", err
}

func (r Repo) config(ctx context.Context, key string) (string, error) {
	value, err := r.text(ctx, "config", "--get", key)
	if ExitCode(err) == 1 {
		return "", nil
	}
	return value, err
}

func (r Repo) configMap(ctx context.Context, pattern string) (map[string]string, error) {
	out, err := r.run(ctx, "config", "--null", "--get-regexp", pattern)
	if ExitCode(err) == 1 {
		return map[string]string{}, nil
	}
	if err != nil {
		return nil, err
	}
	values := map[string]string{}
	for entry := range bytes.SplitSeq(out, []byte{0}) {
		if len(entry) == 0 {
			continue
		}
		key, value, _ := bytes.Cut(entry, []byte("\n"))
		values[string(key)] = string(value)
	}
	return values, nil
}

// Operation is a git command left half done in the checkout.
type Operation string

const (
	NoOperation Operation = ""
	Merge       Operation = "merge"
	Rebase      Operation = "rebase"
	CherryPick  Operation = "cherry-pick"
	Revert      Operation = "revert"
)

// SyncState holds what sync's step 0 checks about the checkout, collected in as few git calls as
// possible.
type SyncState struct {
	Operation   Operation
	Branch      string
	Head        string
	HooksDir    string
	CommonDir   string
	Upstream    Upstream
	HasUpstream bool
	Repo        Repo
}

var operationMarkers = []struct {
	file string
	op   Operation
}{
	{"MERGE_HEAD", Merge},
	{"rebase-merge", Rebase},
	{"rebase-apply", Rebase},
	{"CHERRY_PICK_HEAD", CherryPick},
	{"REVERT_HEAD", Revert},
}

// SyncReady reads the checkout's in-progress operation, current branch, HEAD commit, hooks folder
// and upstream configuration, batching the common case into one rev-parse and one config call.
func (r Repo) SyncReady(ctx context.Context, wantBranch string) (SyncState, error) {
	if wantBranch != "" && !strings.HasPrefix(wantBranch, "-") && !strings.ContainsAny(wantBranch, "\r\n") {
		if st, ok, err := r.syncReadyFast(ctx, wantBranch); err != nil || ok {
			return st, err
		}
	}
	op, err := r.InProgress(ctx)
	if err != nil || op != NoOperation {
		return SyncState{Operation: op, Repo: r}, err
	}
	branch, err := r.Branch(ctx)
	if err != nil || branch == "" || branch != wantBranch {
		return SyncState{Branch: branch, Repo: r}, err
	}
	upstream, ok, repo, err := r.UpstreamAndNetwork(ctx, branch)
	if err != nil {
		return SyncState{Repo: r}, err
	}
	return SyncState{Branch: branch, Upstream: upstream, HasUpstream: ok, Repo: repo}, nil
}

func (r Repo) syncReadyFast(ctx context.Context, wantBranch string) (SyncState, bool, error) {
	args := make([]string, 0, 2+2*len(operationMarkers)+7)
	args = append(args, "rev-parse", "--path-format=absolute")
	for _, m := range operationMarkers {
		args = append(args, "--git-path", m.file)
	}
	args = append(args,
		"--git-path", "hooks",
		"--git-common-dir",
		"HEAD^{commit}",
		"--symbolic-full-name", "HEAD", wantBranch+"@{upstream}",
	)
	out, err := r.run(ctx, args...)
	if err != nil {
		return SyncState{}, false, nil //nolint:nilerr // Unborn HEAD or missing upstream falls back to individual checks.
	}
	wantLines := len(operationMarkers) + 5
	lines := strings.Split(strings.TrimRight(string(out), "\r\n"), "\n")
	if len(lines) != wantLines {
		return SyncState{}, false, nil
	}
	for i := range lines {
		lines[i] = strings.TrimSuffix(lines[i], "\r")
	}
	for i, m := range operationMarkers {
		if _, err := os.Lstat(lines[i]); err == nil {
			return SyncState{Operation: m.op, Repo: r}, true, nil
		}
	}
	base := len(operationMarkers)
	hooksDir := filepath.Clean(lines[base])
	commonDir := lines[base+1]
	head := lines[base+2]
	headRef := lines[base+3]
	tracking := lines[base+4]
	if headRef == "HEAD" {
		return SyncState{Head: head, HooksDir: hooksDir, CommonDir: commonDir, Repo: r}, true, nil
	}
	branch, ok := strings.CutPrefix(headRef, "refs/heads/")
	if !ok {
		return SyncState{}, false, nil
	}
	if branch != wantBranch {
		return SyncState{Branch: branch, Head: head, HooksDir: hooksDir, CommonDir: commonDir, Repo: r}, true, nil
	}
	cfg, err := r.configMap(ctx, `^(core\.sshcommand|branch\..*\.(remote|merge))$`)
	if err != nil {
		return SyncState{}, false, err
	}
	r.sshSet = true
	r.sshEnv = sshEnvFrom(cfg["core.sshcommand"])
	remote := cfg["branch."+branch+".remote"]
	merge := cfg["branch."+branch+".merge"]
	hasUpstream := remote != "" && remote != "." && merge != "" && strings.HasPrefix(tracking, "refs/remotes/")
	var upstream Upstream
	if hasUpstream {
		upstream = Upstream{Remote: remote, Merge: merge, Tracking: tracking}
	}
	return SyncState{
		Branch:      branch,
		Head:        head,
		HooksDir:    hooksDir,
		CommonDir:   commonDir,
		Upstream:    upstream,
		HasUpstream: hasUpstream,
		Repo:        r,
	}, true, nil
}

// InProgress names a merge, rebase, cherry-pick or revert that is in progress.
func (r Repo) InProgress(ctx context.Context) (Operation, error) {
	names := make([]string, len(operationMarkers))
	for i, m := range operationMarkers {
		names[i] = m.file
	}
	paths, err := r.gitPaths(ctx, names)
	if err != nil {
		return NoOperation, err
	}
	for i, m := range operationMarkers {
		if _, err := os.Lstat(paths[i]); err == nil {
			return m.op, nil
		}
	}
	return NoOperation, nil
}

// gitPaths is the absolute path git uses for each name, asked in one call. A checkout path with a
// line break splits that call's output, and then each name is asked on its own.
func (r Repo) gitPaths(ctx context.Context, names []string) ([]string, error) {
	args := []string{"rev-parse", "--path-format=absolute"}
	for _, name := range names {
		args = append(args, "--git-path", name)
	}
	out, err := r.run(ctx, args...)
	if err != nil {
		return nil, err
	}
	if paths := strings.Split(strings.TrimRight(string(out), "\r\n"), "\n"); len(paths) == len(names) {
		for i := range paths {
			paths[i] = strings.TrimSuffix(paths[i], "\r")
		}
		return paths, nil
	}
	paths := make([]string, len(names))
	for i, name := range names {
		if paths[i], err = r.text(ctx, "rev-parse", "--path-format=absolute", "--git-path", name); err != nil {
			return nil, err
		}
	}
	return paths, nil
}

// Resolve turns a revision into a full commit hash.
func (r Repo) Resolve(ctx context.Context, rev string) (string, error) {
	return r.text(ctx, "rev-parse", "-q", "--verify", "--end-of-options", rev+"^{commit}")
}

// AheadBehind counts the commits in local and not in upstream, and the other way round.
func (r Repo) AheadBehind(ctx context.Context, local, upstream string) (ahead, behind int, err error) {
	if local == upstream && isObjectID(local) {
		return 0, 0, nil
	}
	out, err := r.text(ctx, "rev-list", "--left-right", "--count", "--end-of-options", local+"..."+upstream)
	if err != nil {
		return 0, 0, err
	}
	left, right, ok := strings.Cut(out, "\t")
	if !ok {
		return 0, 0, fmt.Errorf("git rev-list --count printed %q", out)
	}
	if ahead, err = strconv.Atoi(left); err != nil {
		return 0, 0, err
	}
	behind, err = strconv.Atoi(right)
	return ahead, behind, err
}

// ChangedPaths lists every file whose content differs between two commits. A rename counts as
// a deletion and an addition, so both paths are listed.
func (r Repo) ChangedPaths(ctx context.Context, from, to string) ([]string, error) {
	out, err := r.run(ctx, "diff-tree", "-r", "-z", "--no-renames", "--name-only", "--no-commit-id", "--end-of-options", from, to)
	if err != nil {
		return nil, err
	}
	return splitZ(out), nil
}

// TreeChange is a path that differs between two commits: git's status letter, such as M, A, D or T
// for a change of kind, and the mode the second commit gives it.
type TreeChange struct {
	Status string
	Mode   string
	Path   string
}

// Changes lists every path that differs between two commits. A rename counts as a deletion and an
// addition.
func (r Repo) Changes(ctx context.Context, from, to string) ([]TreeChange, error) {
	out, err := r.run(ctx, "diff-tree", "-r", "-z", "--no-renames", "--raw", "--no-commit-id", "--end-of-options", from, to)
	if err != nil {
		return nil, err
	}
	fields := splitZ(out)
	changes := make([]TreeChange, 0, len(fields)/2)
	for i := 0; i+1 < len(fields); i += 2 {
		// :<old mode> <new mode> <old object> <new object> <status>
		raw := strings.Fields(fields[i])
		if len(raw) != 5 {
			return nil, fmt.Errorf("git diff-tree: %q is not a raw diff line", fields[i])
		}
		changes = append(changes, TreeChange{Status: raw[4], Mode: raw[1], Path: fields[i+1]})
	}
	return changes, nil
}

// Show reads a file as it is in a commit or tree. ok is false when there is no such file.
func (r Repo) Show(ctx context.Context, rev, file string) (data []byte, ok bool, err error) {
	object := rev + ":" + file
	if strings.Contains(file, "\n") {
		if _, err := r.run(ctx, "rev-parse", "-q", "--verify", "--end-of-options", object); err != nil {
			if ExitCode(err) == 1 {
				return nil, false, nil
			}
			return nil, false, err
		}
		data, err = r.run(ctx, "cat-file", "blob", object)
		return data, err == nil, err
	}
	out, err := r.runWith(ctx, timeout, nil, strings.NewReader(object+"\n"), "cat-file", "--batch")
	if err != nil {
		return nil, false, err
	}
	header, rest, hasHeader := bytes.Cut(out, []byte("\n"))
	if !hasHeader {
		return nil, false, fmt.Errorf("git cat-file --batch: unexpected output for %s", object)
	}
	fields := strings.Fields(string(header))
	if len(fields) != 3 || bytes.HasSuffix(header, []byte(" missing")) {
		return nil, false, nil
	}
	if fields[1] != "blob" {
		return nil, false, fmt.Errorf("git cat-file blob %s: not a blob (%s)", object, fields[1])
	}
	size, err := strconv.Atoi(fields[2])
	if err != nil || size > len(rest) {
		return nil, false, fmt.Errorf("git cat-file --batch: unexpected output for %s", object)
	}
	return rest[:size], true, nil
}

// FoldersWith lists, as slash paths, the folders directly under dirs that hold a regular file
// called name at rev. An empty rev, which Head gives before the first commit, has none.
func (r Repo) FoldersWith(ctx context.Context, rev, name string, dirs []string) ([]string, error) {
	if rev == "" || len(dirs) == 0 {
		return nil, nil
	}
	out, err := r.run(ctx, append([]string{"ls-tree", "-r", "-z", "--full-tree", "--end-of-options", rev, "--"}, dirs...)...)
	if err != nil {
		return nil, err
	}
	var folders []string
	for _, entry := range splitZ(out) {
		info, file, ok := strings.Cut(entry, "\t")
		mode, _, _ := strings.Cut(info, " ")
		if !ok || (mode != "100644" && mode != "100755") || path.Base(file) != name {
			continue
		}
		folder := path.Dir(file)
		if slices.Contains(dirs, path.Dir(folder)) {
			folders = append(folders, folder)
		}
	}
	return folders, nil
}

// Commit commits paths as they are in the working tree, and nothing else, without signing:
// a run nobody watches cannot answer a key prompt. When the commit fails, the paths are
// unstaged again, so a later run does not take them for the owner's staging. An interrupt does
// not stop it: git killed while it holds the index lock leaves the lock behind, and the reset
// and every later git command would fail on it. Each call keeps its timeout.
func (r Repo) Commit(ctx context.Context, message string, paths ...string) (string, error) {
	ctx = context.WithoutCancel(ctx)
	// Literal pathspecs keep a skill name from acting as a pattern.
	specs := make([]string, 0, len(paths))
	for _, p := range paths {
		specs = append(specs, ":(literal)"+p)
	}
	if _, err := r.run(ctx, append([]string{"add", "-A", "--"}, specs...)...); err != nil {
		return "", err
	}
	if _, err := r.run(ctx, append([]string{"commit", "-q", "--no-gpg-sign", "-m", message, "--only", "--"}, specs...)...); err != nil {
		if _, resetErr := r.run(ctx, append([]string{"reset", "-q", "--"}, specs...)...); resetErr != nil {
			return "", errors.Join(err, resetErr)
		}
		return "", err
	}
	return r.Resolve(ctx, "HEAD")
}

// Busy says whether another git command holds the index.
func (r Repo) Busy(ctx context.Context) bool {
	lock, err := r.text(ctx, "rev-parse", "--path-format=absolute", "--git-path", "index.lock")
	if err != nil {
		return false
	}
	_, err = os.Lstat(lock)
	return err == nil
}

// TestMerge merges two commits without touching the working tree or the index. It returns the
// merged tree, or the files in conflict.
func (r Repo) TestMerge(ctx context.Context, ours, theirs string) (tree string, conflicts []string, err error) {
	out, err := r.run(ctx, "merge-tree", "--write-tree", "--name-only", "-z", "--no-messages", "--end-of-options", ours, theirs)
	fields := splitZ(out)
	switch {
	case len(fields) == 0 && err == nil:
		return "", nil, errors.New("git merge-tree printed no tree")
	case err == nil:
		return fields[0], nil, nil
	case ExitCode(err) == 1 && len(fields) > 1:
		return "", fields[1:], nil
	}
	return "", nil, err
}

// CommitTree makes a commit of tree with the given parents, without signing it.
func (r Repo) CommitTree(ctx context.Context, tree, message string, parents ...string) (string, error) {
	args := []string{"commit-tree", "--no-gpg-sign", "-m", message}
	for _, p := range parents {
		args = append(args, "-p", p)
	}
	return r.text(ctx, append(args, tree)...)
}

// FastForward moves the branch and the working tree to commit, which must descend from HEAD.
// Git refuses when a local change or an ignored file is in the way; nothing is stashed and no
// merge is opened.
func (r Repo) FastForward(ctx context.Context, commit string) error {
	_, err := r.run(ctx, "merge", "-q", "--ff-only", "--no-autostash", "--no-overwrite-ignore", "--no-stat", commit)
	return err
}

// Fetch updates the remote-tracking refs of remote.
func (r Repo) Fetch(ctx context.Context, remote string) error {
	extra, err := r.networkEnv(ctx)
	if err != nil {
		return err
	}
	_, err = r.runWith(ctx, networkTimeout, extra, nil, "fetch", "-q", "--no-recurse-submodules", "--end-of-options", remote)
	return err
}

// Push sends commit to ref on remote, and no tags.
func (r Repo) Push(ctx context.Context, remote, commit, ref string) error {
	extra, err := r.networkEnv(ctx)
	if err != nil {
		return err
	}
	_, err = r.runWith(ctx, networkTimeout, extra, nil, "push", "-q", "--recurse-submodules=no", "--no-follow-tags", "--end-of-options", remote, commit+":"+ref)
	return err
}

// repoLocation are the variables `git rev-parse --local-env-vars` lists. Each one can point a
// command at another repository, so Init, Own and the commands in a Scaffold remove them, in any
// case since Windows ignores it.
var repoLocation = []string{
	"GIT_ALTERNATE_OBJECT_DIRECTORIES", "GIT_CONFIG", "GIT_CONFIG_PARAMETERS", "GIT_CONFIG_COUNT",
	"GIT_OBJECT_DIRECTORY", "GIT_DIR", "GIT_WORK_TREE", "GIT_IMPLICIT_WORK_TREE", "GIT_GRAFT_FILE",
	"GIT_INDEX_FILE", "GIT_NO_REPLACE_OBJECTS", "GIT_REPLACE_REF_BASE", "GIT_PREFIX",
	"GIT_INTERNAL_SUPER_PREFIX", "GIT_SHALLOW_FILE", "GIT_COMMON_DIR",
}

func withoutRepoLocation(env []string) []string {
	return slices.DeleteFunc(env, func(entry string) bool {
		name, _, _ := strings.Cut(entry, "=")
		return slices.Contains(repoLocation, strings.ToUpper(name))
	})
}

// Init makes dir a new repository whose first branch is branch, whatever repository the
// environment points at.
func Init(ctx context.Context, dir, branch string) error {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	args := []string{"init", "-q", "--initial-branch=" + branch, "--end-of-options", dir}
	cmd := exec.CommandContext(ctx, "git", append(scoped(ctx), args...)...)
	cmd.Env = withoutRepoLocation(append(os.Environ(), quietEnv...))
	cmd.WaitDelay = command.OutputWait
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return command.NewError("git", args, stderr.String(), err)
	}
	return nil
}

// Clone clones url into dir. With a terminal, git may ask there for a passphrase, a host key
// or a login, and has no timeout. Without one, git never waits for anyone.
func Clone(ctx context.Context, url, dir string, terminal io.Reader, progress io.Writer) error {
	env := os.Environ()
	if terminal == nil {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, networkTimeout)
		defer cancel()
		env = append(env, quietEnv...)
	}
	args := []string{"clone", "--end-of-options", url, dir}
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Env = env
	cmd.WaitDelay = command.OutputWait
	var stderr bytes.Buffer
	var stdout, stderrOut io.Writer
	if progress != nil {
		w := &syncWriter{w: progress}
		stdout, stderrOut = w, io.MultiWriter(w, &stderr)
	} else {
		stderrOut = &stderr
	}
	cmd.Stdin, cmd.Stdout, cmd.Stderr = terminal, stdout, stderrOut
	if err := cmd.Run(); err != nil {
		return command.NewError("git", args, stderr.String(), err)
	}
	return nil
}

type syncWriter struct {
	mu sync.Mutex
	w  io.Writer
}

func (s *syncWriter) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.w.Write(p)
}

// networkEnv makes the ssh that git starts fail instead of asking for a passphrase or about a
// host key. The owner's ssh command and its arguments are kept, with BatchMode added, when it
// is OpenSSH; any other program, such as plink, is left as it is and the timeout stops it.
func (r Repo) networkEnv(ctx context.Context) ([]string, error) {
	if r.sshSet {
		return r.sshEnv, nil
	}
	configured := ""
	if os.Getenv("GIT_SSH_COMMAND") == "" {
		var err error
		if configured, err = r.config(ctx, "core.sshCommand"); err != nil {
			return nil, err
		}
	}
	return sshEnvFrom(configured), nil
}

func sshEnvFrom(configured string) []string {
	command := os.Getenv("GIT_SSH_COMMAND")
	if command == "" {
		command = configured
	}
	if program := os.Getenv("GIT_SSH"); command == "" && program != "" {
		command = "'" + strings.ReplaceAll(program, "'", `'\''`) + "'"
	}
	if command == "" {
		command = "ssh"
	}
	if !isOpenSSH(command) {
		return nil
	}
	return []string{"GIT_SSH_COMMAND=" + command + " -o BatchMode=yes"}
}

// isOpenSSH says whether a shell command starts with a program called ssh.
func isOpenSSH(command string) bool {
	command = strings.TrimSpace(command)
	program, _, _ := strings.Cut(command, " ")
	for _, quote := range []string{`"`, "'"} {
		if rest, quoted := strings.CutPrefix(command, quote); quoted {
			program, _, _ = strings.Cut(rest, quote)
		}
	}
	name := strings.ToLower(path.Base(filepath.ToSlash(program)))
	return name == "ssh" || name == "ssh.exe"
}

func splitZ(out []byte) []string {
	var fields []string
	for field := range strings.SplitSeq(string(out), "\x00") {
		if field != "" {
			fields = append(fields, field)
		}
	}
	return fields
}

// ReadAt reads files as the commit rev has them, by slash path, in one git cat-file --batch. A
// file the commit does not have is missing from the result.
func (r Repo) ReadAt(ctx context.Context, rev string, paths []string) (map[string][]byte, error) {
	// The batch reads one name per line, so a path with a newline cannot be asked for and counts
	// as missing.
	paths = slices.DeleteFunc(slices.Clone(paths), func(p string) bool { return strings.Contains(p, "\n") })
	names := make([]string, len(paths))
	for i, p := range paths {
		names[i] = rev + ":" + p
	}
	read, err := r.ReadObjects(ctx, names)
	if err != nil {
		return nil, err
	}
	files := map[string][]byte{}
	for i, p := range paths {
		if data, ok := read[names[i]]; ok {
			files[p] = data
		}
	}
	return files, nil
}

type batchObject struct {
	oid  string
	kind string
	data []byte
}

func (r Repo) readBatch(ctx context.Context, names []string) (map[string]batchObject, error) {
	if len(names) == 0 {
		return map[string]batchObject{}, nil
	}
	var input strings.Builder
	for _, name := range names {
		input.WriteString(name + "\n")
	}
	out, err := r.runWith(ctx, timeout, nil, strings.NewReader(input.String()), "cat-file", "--batch")
	if err != nil {
		return nil, fmt.Errorf("git cat-file --batch: %w", err)
	}
	objects := make(map[string]batchObject, len(names))
	for _, name := range names {
		header, rest, ok := bytes.Cut(out, []byte("\n"))
		if !ok {
			break
		}
		// "<name> missing" has three fields too when the name holds one space.
		fields := strings.Fields(string(header))
		if len(fields) != 3 || bytes.HasSuffix(header, []byte(" missing")) || bytes.HasSuffix(header, []byte(" ambiguous")) {
			out = rest
			continue
		}
		size, err := strconv.Atoi(fields[2])
		if err != nil || size+1 > len(rest) {
			return nil, fmt.Errorf("git cat-file --batch: unexpected output for %s", name)
		}
		objects[name], out = batchObject{oid: fields[0], kind: fields[1], data: rest[:size]}, rest[size+1:]
	}
	return objects, nil
}

// ReadObjects reads objects by the names git cat-file --batch takes, such as an object id, in one
// run. An object git does not have is missing from the result.
func (r Repo) ReadObjects(ctx context.Context, names []string) (map[string][]byte, error) {
	batch, err := r.readBatch(ctx, names)
	if err != nil {
		return nil, err
	}
	objects := make(map[string][]byte, len(batch))
	for name, obj := range batch {
		objects[name] = obj.data
	}
	return objects, nil
}

func isObjectID(s string) bool {
	if len(s) != 40 && len(s) != 64 {
		return false
	}
	for i := range len(s) {
		c := s[i]
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

func isRootFileName(p string) bool {
	return p != "" && !strings.ContainsAny(p, "/:\r\n")
}

// treeEntryModes parses a raw git tree object into a map from entry name to octal mode string.
func treeEntryModes(treeOID string, raw []byte) (map[string]string, bool) {
	hashBytes := len(treeOID) / 2
	if len(treeOID)%2 != 0 || (hashBytes != 20 && hashBytes != 32) {
		return nil, false
	}
	modes := map[string]string{}
	for len(raw) > 0 {
		sp := bytes.IndexByte(raw, ' ')
		if sp <= 0 {
			return nil, false
		}
		mode := string(raw[:sp])
		rest := raw[sp+1:]
		nul := bytes.IndexByte(rest, 0)
		if nul <= 0 {
			return nil, false
		}
		name := string(rest[:nul])
		after := rest[nul+1:]
		if len(after) < hashBytes {
			return nil, false
		}
		modes[name] = mode
		raw = after[hashBytes:]
	}
	return modes, true
}

// TreeEntry is a path in a commit, as a slash path from the repo root, its git mode, such as
// 100644 for a file and 120000 for a link, and the id of its object.
type TreeEntry struct {
	Mode   string
	Object string
	Path   string
}

// Regular says whether the entry is a file, executable or not.
func (e TreeEntry) Regular() bool {
	return e.Mode == "100644" || e.Mode == "100755"
}

// Tree lists everything but folders under dir at rev. A dir the commit does not have lists
// nothing.
func (r Repo) Tree(ctx context.Context, rev, dir string) ([]TreeEntry, error) {
	out, err := r.run(ctx, "ls-tree", "-r", "-z", "--full-tree", "--end-of-options", rev, "--", ":(literal)"+dir)
	if err != nil {
		return nil, err
	}
	var entries []TreeEntry
	for _, entry := range splitZ(out) {
		// <mode> <type> <object>\t<path>
		info, file, ok := strings.Cut(entry, "\t")
		if fields := strings.Fields(info); ok && len(fields) == 3 {
			entries = append(entries, TreeEntry{Mode: fields[0], Object: fields[2], Path: file})
		}
	}
	return entries, nil
}

// WriteFiles writes the entries of rev into dir with their bytes, executable ones executable. It
// fails, having written only some, on an entry that is not a file, such as a link or a submodule,
// or whose path is not a plain relative one.
func (r Repo) WriteFiles(ctx context.Context, rev string, entries []TreeEntry, dir string) error {
	var files []string
	executable := map[string]bool{}
	for _, e := range entries {
		switch {
		case !e.Regular():
			return fmt.Errorf("%s is %s, not a file", e.Path, e.kind())
		case strings.ContainsAny(e.Path, "\n\r"):
			return fmt.Errorf("%q has a line break in its name", e.Path)
		case !filepath.IsLocal(filepath.FromSlash(e.Path)):
			return fmt.Errorf("%q is not a path inside the repo", e.Path)
		}
		files = append(files, e.Path)
		executable[e.Path] = e.Mode == "100755"
	}
	contents, err := r.ReadAt(ctx, rev, files)
	if err != nil {
		return err
	}
	if len(contents) != len(files) {
		return fmt.Errorf("read %d of the %d files of %s", len(contents), len(files), rev)
	}
	for file, data := range contents {
		perm := os.FileMode(0o600)
		if executable[file] {
			perm = 0o700
		}
		path := filepath.Join(dir, filepath.FromSlash(file))
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			return err
		}
		if err := os.WriteFile(path, data, perm); err != nil {
			return err
		}
	}
	return nil
}

func (e TreeEntry) kind() string {
	switch e.Mode {
	case "120000":
		return "a link"
	case "160000":
		return "a submodule"
	}
	return "git mode " + e.Mode
}

// GitPath is the absolute path git uses for name in the clone's git folder, such as hooks, which
// core.hooksPath moves. The name "." is the git folder that worktrees share.
func (r Repo) GitPath(ctx context.Context, name string) (string, error) {
	if name == "." {
		return r.text(ctx, "rev-parse", "--path-format=absolute", "--git-common-dir")
	}
	path, err := r.text(ctx, "rev-parse", "--path-format=absolute", "--git-path", name)
	return filepath.Clean(path), err
}

// HooksDir is the absolute hooks folder git uses (core.hooksPath included) and the clone's shared
// git folder, asked in one call unless a path holds a line break.
func (r Repo) HooksDir(ctx context.Context) (hooks, common string, err error) {
	out, err := r.run(ctx, "rev-parse", "--path-format=absolute", "--git-path", "hooks", "--git-common-dir")
	if err != nil {
		return "", "", err
	}
	if lines := strings.Split(strings.TrimRight(string(out), "\r\n"), "\n"); len(lines) == 2 {
		return filepath.Clean(strings.TrimSuffix(lines[0], "\r")), strings.TrimSuffix(lines[1], "\r"), nil
	}
	if hooks, err = r.GitPath(ctx, "hooks"); err != nil {
		return "", "", err
	}
	common, err = r.GitPath(ctx, ".")
	return hooks, common, err
}

// MergeBase is the best common ancestor of two commits, or "" when either does not exist or they
// share none.
func (r Repo) MergeBase(ctx context.Context, a, b string) (string, error) {
	for _, rev := range []string{a, b} {
		if _, err := r.Resolve(ctx, rev); err != nil {
			return "", nil //nolint:nilerr // A missing commit or ref has no common ancestor.
		}
	}
	base, err := r.text(ctx, "merge-base", "--end-of-options", a, b)
	if ExitCode(err) == 1 {
		return "", nil
	}
	return base, err
}

// ReadFilesAt is ReadAt for regular files only: an entry the commit has as a link or a submodule
// is missing from the result, as a file the commit does not have is.
func (r Repo) ReadFilesAt(ctx context.Context, rev string, paths []string) (map[string][]byte, error) {
	if len(paths) == 0 {
		return map[string][]byte{}, nil
	}
	if !strings.ContainsAny(rev, "\r\n") && !slices.ContainsFunc(paths, func(p string) bool { return !isRootFileName(p) }) {
		if files, ok, err := r.readRootFilesAt(ctx, rev, paths); err != nil || ok {
			return files, err
		}
	}
	args := []string{"ls-tree", "-z", "--full-tree", "--end-of-options", rev, "--"}
	for _, p := range paths {
		args = append(args, ":(literal)"+p)
	}
	out, err := r.run(ctx, args...)
	if err != nil {
		return nil, err
	}
	var regular []string
	for _, entry := range splitZ(out) {
		info, path, ok := strings.Cut(entry, "\t")
		if mode, _, _ := strings.Cut(info, " "); ok && (mode == "100644" || mode == "100755") {
			regular = append(regular, path)
		}
	}
	return r.ReadAt(ctx, rev, regular)
}

func (r Repo) readRootFilesAt(ctx context.Context, rev string, paths []string) (map[string][]byte, bool, error) {
	treeQuery := rev + "^{tree}"
	queries := make([]string, 0, len(paths)+1)
	queries = append(queries, treeQuery)
	for _, p := range paths {
		queries = append(queries, rev+":"+p)
	}
	batch, err := r.readBatch(ctx, queries)
	if err != nil {
		return nil, false, err
	}
	treeObj, ok := batch[treeQuery]
	if !ok || treeObj.kind != "tree" {
		return nil, false, nil
	}
	modes, ok := treeEntryModes(treeObj.oid, treeObj.data)
	if !ok {
		return nil, false, nil
	}
	files := map[string][]byte{}
	for _, p := range paths {
		if mode := modes[p]; mode == "100644" || mode == "100755" {
			if blob, ok := batch[rev+":"+p]; ok && blob.kind == "blob" {
				files[p] = blob.data
			}
		}
	}
	return files, true, nil
}

// ResolveAndReadFile resolves commitRev to a commit hash and reads the regular root file fileName
// at fileRev in one git cat-file --batch call. fileChecked is false when fileRev's tree could not
// be read directly and the caller should fall back to ReadFilesAt.
func (r Repo) ResolveAndReadFile(ctx context.Context, commitRev, fileRev, fileName string) (commitOID string, data []byte, fileChecked bool, err error) {
	if strings.ContainsAny(commitRev, "\r\n") || fileRev == "" || strings.ContainsAny(fileRev, "\r\n") || !isRootFileName(fileName) {
		oid, err := r.Resolve(ctx, commitRev)
		return oid, nil, false, err
	}
	commitQuery := commitRev + "^{commit}"
	treeQuery := fileRev + "^{tree}"
	blobQuery := fileRev + ":" + fileName
	batch, err := r.readBatch(ctx, []string{commitQuery, treeQuery, blobQuery})
	if err != nil {
		return "", nil, false, err
	}
	commitObj, ok := batch[commitQuery]
	if !ok || commitObj.kind != "commit" {
		oid, err := r.Resolve(ctx, commitRev)
		return oid, nil, false, err
	}
	treeObj, ok := batch[treeQuery]
	if !ok || treeObj.kind != "tree" {
		return commitObj.oid, nil, false, nil
	}
	modes, ok := treeEntryModes(treeObj.oid, treeObj.data)
	if !ok {
		return commitObj.oid, nil, false, nil
	}
	if mode := modes[fileName]; mode == "100644" || mode == "100755" {
		if blob, ok := batch[blobQuery]; ok && blob.kind == "blob" {
			return commitObj.oid, blob.data, true, nil
		}
		return commitObj.oid, nil, false, nil
	}
	return commitObj.oid, nil, true, nil
}

// InIndex says whether the index holds path.
func (r Repo) InIndex(ctx context.Context, path string) (bool, error) {
	// The stage is written out, since a path such as 0:foo would be read as a stage and a path.
	index, err := r.text(ctx, "rev-parse", "-q", "--verify", ":0:"+path)
	if ExitCode(err) == 1 {
		return false, nil
	}
	return index != "", err
}

// Departure is how a file in the working tree departs from what HEAD holds at its path.
type Departure string

const (
	NotInHead  Departure = "is not in HEAD"
	NotAsHead  Departure = "differs from HEAD"
	NotRegular Departure = "is not a regular file"
)

// Departed is an input, or a file under an input that is a folder, that is not what HEAD holds.
// IgnoredBy is the rule that hides a file HEAD does not hold from git add, else nil.
type Departed struct {
	File      string
	How       Departure
	IgnoredBy *Ignore
}

// Ignore is the rule that makes git ignore a path: the file that holds it, as git names it, its
// line and its pattern.
type Ignore struct {
	Source  string
	Line    int
	Pattern string
}

func (i Ignore) String() string {
	return fmt.Sprintf("%s:%d (%s)", i.Source, i.Line, i.Pattern)
}

// Unignored is a file on disk that git tracks, named as the index spells it, or that the ignore
// rules do not hide from git add.
type Unignored struct {
	Path    string
	Tracked bool
}

// Unignored lists the files on disk that are one of paths, slash paths relative to Dir compared
// without regard to case, and that git tracks or would add.
func (r Repo) Unignored(ctx context.Context, paths []string) ([]Unignored, error) {
	if len(paths) == 0 {
		return nil, nil
	}
	args := []string{"ls-files", "-z", "-t", "--cached", "--others", "--exclude-standard", "--"}
	for _, path := range paths {
		args = append(args, ":(literal,icase)"+path)
	}
	out, err := r.run(ctx, args...)
	if err != nil {
		return nil, err
	}
	var found []Unignored
	for _, entry := range splitZ(out) {
		tag, path, _ := strings.Cut(entry, " ")
		// An unmerged file is listed once per stage, and a folder of that name by its files.
		named := slices.ContainsFunc(paths, func(p string) bool { return strings.EqualFold(p, path) })
		listed := slices.ContainsFunc(found, func(u Unignored) bool { return u.Path == path })
		if _, err := os.Lstat(filepath.Join(r.Dir, filepath.FromSlash(path))); named && !listed && err == nil {
			found = append(found, Unignored{Path: path, Tracked: tag != "?"})
		}
	}
	return found, nil
}

// ignoreRules maps each of paths, slash paths relative to Dir, that the ignore rules hide from git
// add to the rule that hides it. A tracked path is never ignored.
func (r Repo) ignoreRules(ctx context.Context, paths []string) (map[string]Ignore, error) {
	ignores := map[string]Ignore{}
	if len(paths) == 0 {
		return ignores, nil
	}
	input := strings.Join(paths, "\x00") + "\x00"
	out, err := r.runWith(ctx, timeout, nil, strings.NewReader(input), "check-ignore", "--verbose", "-z", "--stdin")
	if err != nil && ExitCode(err) != 1 {
		return nil, err
	}
	fields := splitZ(out)
	for i := 0; i+3 < len(fields); i += 4 {
		line, err := strconv.Atoi(fields[i+1])
		if err != nil {
			return nil, fmt.Errorf("git check-ignore: line %q: %w", fields[i+1], err)
		}
		if pattern := fields[i+2]; !strings.HasPrefix(pattern, "!") {
			ignores[fields[i+3]] = Ignore{Source: fields[i], Line: line, Pattern: pattern}
		}
	}
	return ignores, nil
}

// Departures compares each file, a slash path relative to Dir, with HEAD by content: git's blob id
// of the file on disk against the one in HEAD's tree. A folder is compared file by file: the
// regular files under it on disk against those HEAD's tree holds under it. Ignore rules, index
// flags and a repo nested in Dir do not change the answer. A file that equals HEAD, or that
// neither disk nor HEAD holds, is missing from the result.
func (r Repo) Departures(ctx context.Context, files []string) ([]Departed, error) {
	var departed []Departed
	var regular []string
	onDisk := map[string]bool{}
	for _, file := range files {
		found, other, err := r.onDisk(file)
		if err != nil {
			return nil, err
		}
		for _, path := range other {
			departed = append(departed, Departed{File: path, How: NotRegular})
		}
		regular = append(regular, found...)
		for _, path := range slices.Concat(found, other) {
			onDisk[path] = true
		}
	}
	head, err := r.headBlobs(ctx, files)
	if err != nil {
		return nil, err
	}
	ids, err := r.blobIDs(ctx, regular)
	if err != nil {
		return nil, err
	}
	for i, file := range regular {
		switch id, ok := head[file]; {
		case !ok:
			departed = append(departed, Departed{File: file, How: NotInHead})
		case id != ids[i]:
			departed = append(departed, Departed{File: file, How: NotAsHead})
		}
	}
	for _, file := range slices.Sorted(maps.Keys(head)) {
		if !onDisk[file] {
			departed = append(departed, Departed{File: file, How: NotAsHead})
		}
	}
	r.nameIgnoreRules(ctx, files, departed)
	return departed, nil
}

// nameIgnoreRules sets the rule that ignores each file of departed that HEAD does not hold, of
// the files at or under files that git lists as ignored and untracked. The rules only word a
// message, so a git that fails names none.
func (r Repo) nameIgnoreRules(ctx context.Context, files []string, departed []Departed) {
	if !slices.ContainsFunc(departed, func(d Departed) bool { return d.How == NotInHead }) {
		return
	}
	args := []string{"ls-files", "-z", "--others", "--ignored", "--exclude-standard", "--"}
	for _, file := range files {
		args = append(args, ":(literal)"+file)
	}
	out, err := r.run(ctx, args...)
	if err != nil {
		return
	}
	rules, err := r.ignoreRules(ctx, splitZ(out))
	if err != nil {
		return
	}
	for i, d := range departed {
		if rule, ok := rules[d.File]; ok && d.How == NotInHead {
			departed[i].IgnoredBy = &rule
		}
	}
}

// onDisk lists what file, a slash path relative to Dir, holds on disk: the regular files at or
// under it, and the paths there that are neither a regular file nor a folder. A file that does
// not exist, also because a folder on its way is a file, holds nothing.
func (r Repo) onDisk(file string) (regular, other []string, err error) {
	err = filepath.WalkDir(filepath.Join(r.Dir, filepath.FromSlash(file)), func(path string, entry fs.DirEntry, err error) error {
		rel, relErr := filepath.Rel(r.Dir, path)
		switch rel = filepath.ToSlash(rel); {
		case (errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR)) && rel == file:
		case err != nil:
			return err
		case relErr != nil:
			return relErr
		case entry.IsDir():
		case !entry.Type().IsRegular():
			other = append(other, rel)
		default:
			regular = append(regular, rel)
		}
		return nil
	})
	return regular, other, err
}

// headBlobs maps each of files that HEAD holds, and each file HEAD holds under one that is a
// folder, to its blob id, or to "" when HEAD holds it as something other than a regular file.
// Before the first commit HEAD holds nothing.
func (r Repo) headBlobs(ctx context.Context, files []string) (map[string]string, error) {
	head := map[string]string{}
	if len(files) == 0 {
		return head, nil
	}
	args := []string{"ls-tree", "-r", "-z", "--full-tree", "--end-of-options", "HEAD", "--"}
	for _, file := range files {
		args = append(args, ":(literal)"+file)
	}
	out, err := r.run(ctx, args...)
	if err != nil {
		if Head(ctx, r.Dir) == "" {
			return head, nil
		}
		return nil, err
	}
	for _, entry := range splitZ(out) {
		info, file, _ := strings.Cut(entry, "\t")
		head[file] = ""
		if fields := strings.Fields(info); len(fields) == 3 && (fields[0] == "100644" || fields[0] == "100755") {
			head[file] = fields[2]
		}
	}
	return head, nil
}

// blobIDs are the ids git would give files on disk if it stored them now, filters included.
func (r Repo) blobIDs(ctx context.Context, files []string) ([]string, error) {
	if len(files) == 0 {
		return nil, nil
	}
	// The paths go in on standard input: a folder input may hold more of them than one command
	// line takes.
	var input strings.Builder
	for _, file := range files {
		input.WriteString(quoted(file) + "\n")
	}
	out, err := r.runWith(ctx, timeout, nil, strings.NewReader(input.String()), "hash-object", "--stdin-paths")
	if err != nil {
		return nil, err
	}
	ids := strings.Fields(string(out))
	if len(ids) != len(files) {
		return nil, fmt.Errorf("git hash-object: %d ids for %d files", len(ids), len(files))
	}
	return ids, nil
}

// quoted is a path in the quoting git reads from standard input. Left bare, a path that starts
// with a double quote is read as a quoted one and a path that ends in a carriage return loses it.
func quoted(path string) string {
	var b strings.Builder
	b.WriteByte('"')
	for i := range len(path) {
		switch c := path[i]; {
		case c == '"' || c == '\\':
			b.WriteByte('\\')
			b.WriteByte(c)
		case c < 0x20 || c >= 0x7f:
			fmt.Fprintf(&b, "\\%03o", c)
		default:
			b.WriteByte(c)
		}
	}
	b.WriteByte('"')
	return b.String()
}
