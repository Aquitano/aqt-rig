// Package git runs git without prompts, without optional locks and with a timeout.
package git

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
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

// Repo is a checkout that git commands run in.
type Repo struct {
	Dir string
	// env is added to every command's environment.
	env []string
}

// Scratch is a copy of r whose commands write new objects into dir and read the checkout's
// objects without changing them. A dry run uses it.
func (r Repo) Scratch(ctx context.Context, dir string) (Repo, error) {
	store, err := r.text(ctx, "rev-parse", "--path-format=absolute", "--git-path", "objects")
	if err != nil {
		return Repo{}, err
	}
	env := append([]string{"GIT_OBJECT_DIRECTORY=" + dir, "GIT_ALTERNATE_OBJECT_DIRECTORIES=" + store}, r.env...)
	return Repo{Dir: r.Dir, env: env}, nil
}

func (r Repo) run(ctx context.Context, args ...string) ([]byte, error) {
	return r.runWith(ctx, timeout, nil, args...)
}

func (r Repo) runWith(ctx context.Context, limit time.Duration, extra []string, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", append([]string{"-C", r.Dir, "--no-optional-locks"}, args...)...)
	cmd.Env = append(append(append(os.Environ(), quietEnv...), r.env...), extra...)
	cmd.WaitDelay = command.OutputWait
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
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
	inside, err := Repo{Dir: dir}.text(ctx, "rev-parse", "--is-inside-work-tree")
	return err == nil && inside == "true"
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

// NotCommitted lists the paths that are not tracked files equal to HEAD's, in the order given:
// untracked ones, ignored ones included, and those with changes in the index or the working tree.
func (r Repo) NotCommitted(ctx context.Context, paths []string) ([]string, error) {
	if len(paths) == 0 {
		return nil, nil
	}
	args := []string{"ls-files", "-z", "--cached", "--"}
	for _, p := range paths {
		args = append(args, ":(literal)"+p)
	}
	out, err := r.run(ctx, args...)
	if err != nil {
		return nil, err
	}
	tracked := map[string]bool{}
	for _, p := range splitZ(out) {
		tracked[p] = true
	}
	changed, err := Uncommitted(ctx, r.Dir)
	if err != nil {
		return nil, err
	}
	var differ []string
	for _, p := range paths {
		if (!tracked[p] || changed[p]) && !slices.Contains(differ, p) {
			differ = append(differ, p)
		}
	}
	return differ, nil
}

// Head is the commit HEAD points at, or "" outside a repository and before the first commit.
func Head(ctx context.Context, repo string) string {
	head, err := Repo{Dir: repo}.Resolve(ctx, "HEAD")
	if err != nil {
		return ""
	}
	return head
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
	remote, err := r.config(ctx, "branch."+branch+".remote")
	if err != nil || remote == "" || remote == "." {
		return Upstream{}, false, err
	}
	merge, err := r.config(ctx, "branch."+branch+".merge")
	if err != nil || merge == "" {
		return Upstream{}, false, err
	}
	tracking, err := r.text(ctx, "rev-parse", "--symbolic-full-name", branch+"@{upstream}")
	if ExitCode(err) == 128 {
		return Upstream{}, false, nil
	}
	if err != nil || !strings.HasPrefix(tracking, "refs/remotes/") {
		return Upstream{}, false, err
	}
	return Upstream{Remote: remote, Merge: merge, Tracking: tracking}, true, nil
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

// Operation is a git command left half done in the checkout.
type Operation string

const (
	NoOperation Operation = ""
	Merge       Operation = "merge"
	Rebase      Operation = "rebase"
	CherryPick  Operation = "cherry-pick"
	Revert      Operation = "revert"
)

// InProgress names a merge, rebase, cherry-pick or revert that is in progress.
func (r Repo) InProgress(ctx context.Context) (Operation, error) {
	markers := []struct {
		file string
		op   Operation
	}{
		{"MERGE_HEAD", Merge},
		{"rebase-merge", Rebase},
		{"rebase-apply", Rebase},
		{"CHERRY_PICK_HEAD", CherryPick},
		{"REVERT_HEAD", Revert},
	}
	names := make([]string, len(markers))
	for i, m := range markers {
		names[i] = m.file
	}
	paths, err := r.gitPaths(ctx, names)
	if err != nil {
		return NoOperation, err
	}
	for i, m := range markers {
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

// Show reads a file as it is in a commit or tree. ok is false when there is no such file.
func (r Repo) Show(ctx context.Context, rev, file string) (data []byte, ok bool, err error) {
	object := rev + ":" + file
	if _, err := r.run(ctx, "rev-parse", "-q", "--verify", "--end-of-options", object); err != nil {
		if ExitCode(err) == 1 {
			return nil, false, nil
		}
		return nil, false, err
	}
	data, err = r.run(ctx, "cat-file", "blob", object)
	return data, err == nil, err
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
	_, err = r.runWith(ctx, networkTimeout, extra, "fetch", "-q", "--no-recurse-submodules", "--end-of-options", remote)
	return err
}

// Push sends commit to ref on remote, and no tags.
func (r Repo) Push(ctx context.Context, remote, commit, ref string) error {
	extra, err := r.networkEnv(ctx)
	if err != nil {
		return err
	}
	_, err = r.runWith(ctx, networkTimeout, extra, "push", "-q", "--recurse-submodules=no", "--no-follow-tags", "--end-of-options", remote, commit+":"+ref)
	return err
}

// repoLocation are the variables `git rev-parse --local-env-vars` lists. Each one can point a
// command at another repository, so Init removes them, in any case since Windows ignores it.
var repoLocation = []string{
	"GIT_ALTERNATE_OBJECT_DIRECTORIES", "GIT_CONFIG", "GIT_CONFIG_PARAMETERS", "GIT_CONFIG_COUNT",
	"GIT_OBJECT_DIRECTORY", "GIT_DIR", "GIT_WORK_TREE", "GIT_IMPLICIT_WORK_TREE", "GIT_GRAFT_FILE",
	"GIT_INDEX_FILE", "GIT_NO_REPLACE_OBJECTS", "GIT_REPLACE_REF_BASE", "GIT_PREFIX",
	"GIT_INTERNAL_SUPER_PREFIX", "GIT_SHALLOW_FILE", "GIT_COMMON_DIR",
}

// Init makes dir a new repository whose first branch is branch, whatever repository the
// environment points at.
func Init(ctx context.Context, dir, branch string) error {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	args := []string{"init", "-q", "--initial-branch=" + branch, "--end-of-options", dir}
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Env = slices.DeleteFunc(append(os.Environ(), quietEnv...), func(entry string) bool {
		name, _, _ := strings.Cut(entry, "=")
		return slices.Contains(repoLocation, strings.ToUpper(name))
	})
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
	cmd.Stdin, cmd.Stdout, cmd.Stderr = terminal, progress, io.MultiWriter(progress, &stderr)
	if err := cmd.Run(); err != nil {
		return command.NewError("git", args, stderr.String(), err)
	}
	return nil
}

// networkEnv makes the ssh that git starts fail instead of asking for a passphrase or about a
// host key. The owner's ssh command and its arguments are kept, with BatchMode added, when it
// is OpenSSH; any other program, such as plink, is left as it is and the timeout stops it.
func (r Repo) networkEnv(ctx context.Context) ([]string, error) {
	command := os.Getenv("GIT_SSH_COMMAND")
	if command == "" {
		configured, err := r.config(ctx, "core.sshCommand")
		if err != nil {
			return nil, err
		}
		command = configured
	}
	if program := os.Getenv("GIT_SSH"); command == "" && program != "" {
		command = "'" + strings.ReplaceAll(program, "'", `'\''`) + "'"
	}
	if command == "" {
		command = "ssh"
	}
	if !isOpenSSH(command) {
		return nil, nil
	}
	return []string{"GIT_SSH_COMMAND=" + command + " -o BatchMode=yes"}, nil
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

// IsMerge says whether HEAD is a merge commit.
func IsMerge(ctx context.Context, repo string) bool {
	_, err := Repo{Dir: repo}.run(ctx, "rev-parse", "-q", "--verify", "HEAD^2")
	return err == nil
}

// LockDriver is the merge driver that keeps this side of rig.lock.yaml, which aqt-rig build
// writes again. It is echo, so a merge needs no aqt-rig binary, and its exit 0 keeps the file.
var LockDriver = map[string]string{
	"merge.aqt-rig-lock.name":   "aqt-rig: keep this side of rig.lock.yaml, rebuilt by aqt-rig build",
	"merge.aqt-rig-lock.driver": `echo "aqt-rig: kept this side of %P; run aqt-rig build, then commit it" >&2`,
}

// EnsureLockDriver writes the lock file's merge driver into the clone's own git config where
// it is missing or different, and says whether it wrote anything.
// A key the clone already defines differently is kept, since the owner set it, and named in
// the error.
func EnsureLockDriver(ctx context.Context, repo string) (bool, error) {
	r := Repo{Dir: repo}
	wrote := false
	for _, key := range []string{"merge.aqt-rig-lock.name", "merge.aqt-rig-lock.driver"} {
		value := LockDriver[key]
		current, err := r.run(ctx, "config", "--local", "--get", key)
		switch {
		case err == nil && strings.TrimRight(string(current), "\r\n") == value:
			continue
		case err == nil:
			return wrote, fmt.Errorf("%s is set to something else in this clone, so it stays", key)
		}
		if _, err := r.run(ctx, "config", "--local", key, value); err != nil {
			return wrote, fmt.Errorf("set %s: %w", key, err)
		}
		wrote = true
	}
	return wrote, nil
}

// WithLockDriver is r with the lock file's merge driver set for each command it runs, so a merge
// sync tests or makes keeps one side whatever the clone's own config says.
func (r Repo) WithLockDriver() Repo {
	env := slices.Clone(r.env)
	keys := []string{"merge.aqt-rig-lock.name", "merge.aqt-rig-lock.driver"}
	env = append(env, fmt.Sprintf("GIT_CONFIG_COUNT=%d", len(keys)))
	for i, key := range keys {
		env = append(env, fmt.Sprintf("GIT_CONFIG_KEY_%d=%s", i, key), fmt.Sprintf("GIT_CONFIG_VALUE_%d=%s", i, LockDriver[key]))
	}
	return Repo{Dir: r.Dir, env: env}
}

// ReadAt reads files as the commit rev has them, by slash path, in one git cat-file --batch. A
// file the commit does not have is missing from the result.
func (r Repo) ReadAt(ctx context.Context, rev string, paths []string) (map[string][]byte, error) {
	// The batch reads one name per line, so a path with a newline cannot be asked for and counts
	// as missing.
	paths = slices.DeleteFunc(slices.Clone(paths), func(p string) bool { return strings.Contains(p, "\n") })
	var input strings.Builder
	for _, p := range paths {
		input.WriteString(rev + ":" + p + "\n")
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", "-C", r.Dir, "--no-optional-locks", "cat-file", "--batch")
	cmd.Env = append(append(os.Environ(), quietEnv...), r.env...)
	cmd.Stdin = strings.NewReader(input.String())
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("git cat-file --batch: %w", err)
	}
	files := map[string][]byte{}
	for _, p := range paths {
		header, rest, ok := bytes.Cut(out, []byte("\n"))
		if !ok {
			break
		}
		// "<name> missing" has three fields too when the name holds one space.
		fields := strings.Fields(string(header))
		if len(fields) != 3 || bytes.HasSuffix(header, []byte(" missing")) {
			out = rest
			continue
		}
		size, err := strconv.Atoi(fields[2])
		if err != nil || size+1 > len(rest) {
			return nil, fmt.Errorf("git cat-file --batch: unexpected output for %s", p)
		}
		files[p], out = rest[:size], rest[size+1:]
	}
	return files, nil
}

// TreeEntry is a path in a commit, as a slash path from the repo root, and its git mode, such as
// 100644 for a file and 120000 for a link.
type TreeEntry struct {
	Mode string
	Path string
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
		info, file, ok := strings.Cut(entry, "\t")
		if mode, _, _ := strings.Cut(info, " "); ok {
			entries = append(entries, TreeEntry{Mode: mode, Path: file})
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

// InIndex says whether the index holds path.
func (r Repo) InIndex(ctx context.Context, path string) (bool, error) {
	// The stage is written out, since a path such as 0:foo would be read as a stage and a path.
	index, err := r.text(ctx, "rev-parse", "-q", "--verify", ":0:"+path)
	if ExitCode(err) == 1 {
		return false, nil
	}
	return index != "", err
}

// IndexMatchesHead says whether path is tracked and its index entry is the blob HEAD has.
func (r Repo) IndexMatchesHead(ctx context.Context, path string) bool {
	index, err := r.text(ctx, "rev-parse", "-q", "--verify", ":"+path)
	if err != nil || index == "" {
		return false
	}
	head, err := r.text(ctx, "rev-parse", "-q", "--verify", "HEAD:"+path)
	return err == nil && head == index
}
