// Package git runs git without prompts, without optional locks and with a timeout.
package git

import (
	"bytes"
	"context"
	"crypto/sha1" //nolint:gosec // Git names a blob by its SHA-1.
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"net/url"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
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

// magicPathspecs lets the pathspec magic aqt-rig writes, such as :(literal), take effect, which a
// global pathspec setting of the environment would turn off or refuse. git reads an empty value as
// unset.
var magicPathspecs = []string{
	"GIT_LITERAL_PATHSPECS=",
	"GIT_GLOB_PATHSPECS=",
	"GIT_NOGLOB_PATHSPECS=",
	"GIT_ICASE_PATHSPECS=",
}

type scaffold struct{}

// Scaffold marks the git commands that run with the context it returns as commands in a folder
// new builds in and then renames. They start no core.fsmonitor daemon, which after the rename
// could no longer be stopped through git and would live on until logoff.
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
	return r.runWith(ctx, timeout, nil, nil, args...)
}

func (r Repo) runWith(ctx context.Context, limit time.Duration, extra []string, input io.Reader, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", slices.Concat([]string{"-C", r.Dir, "--no-optional-locks"}, scoped(ctx), args)...)
	cmd.Env = slices.Concat(inherited(), quietEnv, magicPathspecs, r.env, extra)
	cmd.WaitDelay = command.OutputWait
	if ctx.Value(signing{}) != nil {
		withoutTerminal(cmd)
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdin, cmd.Stdout, cmd.Stderr = input, &stdout, &stderr
	err := cmd.Run()
	if succeeded(err) {
		return stdout.Bytes(), nil
	}
	if ctx.Err() != nil {
		err = fmt.Errorf("stopped after %s: %w", limit, ctx.Err())
	}
	return stdout.Bytes(), command.NewError("git", args, stderr.String(), err)
}

// succeeded says whether git did. A program git started, such as one a hook leaves running, may hold
// its output after git exits, which says nothing about git.
func succeeded(err error) bool { return err == nil || errors.Is(err, exec.ErrWaitDelay) }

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

// Head is the commit HEAD points at, or "" outside a repository and before the first commit.
func Head(ctx context.Context, repo string) string {
	head, err := Repo{Dir: repo}.Resolve(ctx, "HEAD")
	if err != nil {
		return ""
	}
	return head
}

// Own is the checkout in repo itself, or false when repo has no .git. Its commands read the git
// dir that .git is or names, never one of a checkout around repo or one the environment points
// at, they take no object that git replace shows in place of the stored one, and they fetch none a
// partial clone left out, so reading changes nothing.
func Own(repo string) (Repo, bool, error) {
	dot := filepath.Join(repo, ".git")
	_, err := os.Lstat(dot)
	if errors.Is(err, fs.ErrNotExist) {
		return Repo{}, false, nil
	}
	if err != nil {
		return Repo{}, false, err
	}
	env := []string{"GIT_DIR=" + dot, "GIT_CEILING_DIRECTORIES=" + filepath.Dir(repo), "GIT_NO_LAZY_FETCH=1", "GIT_NO_REPLACE_OBJECTS=1"}
	return Repo{Dir: repo, env: env}, true, nil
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
	out, err := r.run(ctx, "config", "--null", "--get-regexp", `^branch\..*\.(remote|merge)$`)
	if err != nil && ExitCode(err) != 1 {
		return Upstream{}, false, err
	}
	config := map[string]string{}
	for _, entry := range splitZ(out) {
		key, value, _ := strings.Cut(entry, "\n")
		config[key] = strings.TrimSpace(value)
	}
	remote, merge := config["branch."+branch+".remote"], config["branch."+branch+".merge"]
	if remote == "" || remote == "." || merge == "" {
		return Upstream{}, false, nil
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

// Checkout is what sync reads about a checkout before it touches it.
type Checkout struct {
	// Own says the folder asked is the top folder of a working tree. It is false in a bare repo and
	// in a folder whose .git is missing or broken, where git finds a checkout around it.
	Own bool
	// Operation is the merge, rebase, cherry-pick or revert in progress, or NoOperation.
	Operation Operation
	// Branch is the branch HEAD is on, or "" for a detached HEAD.
	Branch string
	// Head is the commit HEAD points at, or "" before the first commit.
	Head string
}

var markers = []struct {
	file string
	op   Operation
}{
	{"MERGE_HEAD", Merge},
	{"rebase-merge", Rebase},
	{"rebase-apply", Rebase},
	{"CHERRY_PICK_HEAD", CherryPick},
	{"REVERT_HEAD", Revert},
}

// Checkout reads whether the folder is a working tree's top, the operation in progress, HEAD and
// the branch in two calls: one rev-parse, and symbolic-ref, which names the branch before its first
// commit too.
func (r Repo) Checkout(ctx context.Context) (Checkout, error) {
	queries := [][]string{{"--is-inside-work-tree"}, {"--show-prefix"}}
	for _, m := range markers {
		queries = append(queries, []string{"--git-path", m.file})
	}
	paths, head, err := r.gitPaths(ctx, true, queries...)
	if err != nil {
		return Checkout{}, err
	}
	branch, err := r.Branch(ctx)
	if err != nil {
		return Checkout{}, err
	}
	c := Checkout{Own: paths[0] == "true" && paths[1] == "", Branch: branch, Head: head}
	for i, m := range markers {
		if _, err := os.Lstat(paths[i+2]); err == nil {
			c.Operation = m.op
			break
		}
	}
	return c, nil
}

// gitPaths is the line rev-parse gives for each query, an absolute path for one such as --git-path
// hooks or --git-common-dir, and with head the commit HEAD points at, "" before the first commit, asked in
// one call. A checkout path with a line break splits that call's output, and then each is asked on
// its own.
func (r Repo) gitPaths(ctx context.Context, head bool, queries ...[]string) (paths []string, commit string, err error) {
	args := []string{"rev-parse", "--path-format=absolute"}
	for _, query := range queries {
		args = append(args, query...)
	}
	lines := len(queries)
	if head {
		args = append(args, "--verify", "-q", "HEAD^{commit}")
		lines++
	}
	out, err := r.run(ctx, args...)
	switch {
	case head && ExitCode(err) == 1:
		// --verify -q prints nothing and exits 1 for a HEAD without a commit.
		lines--
	case err != nil:
		return nil, "", err
	}
	if got := strings.Split(strings.TrimRight(string(out), "\r\n"), "\n"); len(got) == lines {
		for i := range got {
			got[i] = strings.TrimSuffix(got[i], "\r")
		}
		if lines > len(queries) {
			commit = got[len(queries)]
		}
		return got[:len(queries)], commit, nil
	}
	paths = make([]string, len(queries))
	for i, query := range queries {
		if paths[i], err = r.text(ctx, append([]string{"rev-parse", "--path-format=absolute"}, query...)...); err != nil {
			return nil, "", err
		}
	}
	if head {
		if commit, err = r.Resolve(ctx, "HEAD"); err != nil {
			commit = ""
		}
	}
	return paths, commit, nil
}

// Resolve turns a revision into a full commit hash.
func (r Repo) Resolve(ctx context.Context, rev string) (string, error) {
	return r.text(ctx, "rev-parse", "-q", "--verify", "--end-of-options", rev+"^{commit}")
}

// AheadBehind counts the commits in local and not in upstream, and the other way round, given as
// commit ids.
func (r Repo) AheadBehind(ctx context.Context, local, upstream string) (ahead, behind int, err error) {
	if local == upstream {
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

// Incoming is a commit that the checkout does not hold yet: its id, its parents, the first line
// of its message, and whether a trusted key signed it.
type Incoming struct {
	Hash    string
	Parents []string
	Subject string
	Signed  bool
}

// Incoming lists the commits reachable from to and not from from, each before its parents. A
// commit is signed only when keygen verifies its SSH signature against the allowed signers file
// signers alone. Both are given on the command line, which wins over every config file, so the
// user's git config neither adds a key nor revokes one, and a signature git checks with gpg never
// counts.
func (r Repo) Incoming(ctx context.Context, from, to, signers, keygen string) ([]Incoming, error) {
	out, err := r.run(ctx, "-c", "gpg.ssh.allowedSignersFile="+signers, "-c", "gpg.ssh.program="+keygen, "-c", "gpg.ssh.revocationFile=",
		"rev-list", "--topo-order", "--no-commit-header", "--format=%H%x00%P%x00%G?%x00%s", "--end-of-options", to, "^"+from)
	if err != nil {
		return nil, err
	}
	var commits []Incoming
	var good []string
	for line := range strings.Lines(string(out)) {
		fields := strings.Split(strings.TrimSuffix(line, "\n"), "\x00")
		if len(fields) != 4 {
			return nil, fmt.Errorf("git rev-list printed %q", line)
		}
		// G is a good signature by a key the allowed signers file names; U is a good one by another key.
		commits = append(commits, Incoming{Hash: fields[0], Parents: strings.Fields(fields[1]), Subject: fields[3], Signed: fields[2] == "G"})
		if fields[2] == "G" {
			good = append(good, fields[0])
		}
	}
	objects, err := r.ReadObjects(ctx, good)
	if err != nil {
		return nil, err
	}
	for i, c := range commits {
		commits[i].Signed = c.Signed && sshSigned(objects[c.Hash])
	}
	return commits, nil
}

// sshSigned says whether a commit object is signed and every signature header holds an SSH
// signature. git checks only the header of the repository's object format and ignores the other.
func sshSigned(commit []byte) bool {
	headers, _, _ := bytes.Cut(commit, []byte("\n\n"))
	signed := false
	for line := range strings.Lines(string(headers)) {
		if name, value, _ := strings.Cut(line, " "); name == "gpgsig" || name == "gpgsig-sha256" {
			if !strings.HasPrefix(value, "-----BEGIN SSH SIGNATURE-----") {
				return false
			}
			signed = true
		}
	}
	return signed
}

// ChecksSSHSignatures says whether git can check SSH signatures, which it can from 2.34 on, and
// what git version printed.
func (r Repo) ChecksSSHSignatures(ctx context.Context) (bool, string, error) {
	out, err := r.text(ctx, "version")
	if err != nil {
		return false, "", err
	}
	var major, minor int
	if _, err := fmt.Sscanf(out, "git version %d.%d", &major, &minor); err != nil {
		return false, out, nil //nolint:nilerr // A version git prints in another form is no version that is known to check them.
	}
	return major > 2 || major == 2 && minor >= 34, out, nil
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
	if data, err = r.run(ctx, "cat-file", "blob", object); err == nil {
		return data, true, nil
	}
	if _, missing := r.run(ctx, "rev-parse", "-q", "--verify", "--end-of-options", object); ExitCode(missing) == 1 {
		return nil, false, nil
	}
	return nil, false, err
}

// FoldersWith lists, as slash paths, the folders directly under dirs, or one folder further
// down, that hold a regular file called name at rev, leaving out a folder in a folder that holds
// one. An empty rev, which Head gives before the first commit, has none.
func (r Repo) FoldersWith(ctx context.Context, rev, name string, dirs []string) ([]string, error) {
	if rev == "" || len(dirs) == 0 {
		return nil, nil
	}
	entries, err := r.lsTree(ctx, rev, dirs, "-r", "--full-tree")
	if err != nil {
		return nil, err
	}
	holding := map[string]bool{}
	for _, e := range entries {
		if e.Regular() && path.Base(e.Path) == name {
			holding[path.Dir(e.Path)] = true
		}
	}
	var folders []string
	for folder := range holding {
		parent := path.Dir(folder)
		if slices.Contains(dirs, parent) || slices.Contains(dirs, path.Dir(parent)) && !holding[parent] {
			folders = append(folders, folder)
		}
	}
	slices.Sort(folders)
	return folders, nil
}

// Folders lists, as slash paths, the folders directly under dirs, and those one folder further
// down, that hold a file at rev.
func (r Repo) Folders(ctx context.Context, rev string, dirs []string) ([]string, error) {
	if rev == "" || len(dirs) == 0 {
		return nil, nil
	}
	entries, err := r.lsTree(ctx, rev, dirs, "-r", "--full-tree")
	if err != nil {
		return nil, err
	}
	var folders []string
	for _, e := range entries {
		for _, dir := range dirs {
			rest, inDir := strings.CutPrefix(e.Path, dir+"/")
			if !inDir {
				continue
			}
			folder := dir
			for range 2 {
				name, after, nested := strings.Cut(rest, "/")
				if !nested {
					break
				}
				folder, rest = folder+"/"+name, after
				if !slices.Contains(folders, folder) {
					folders = append(folders, folder)
				}
			}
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
	specs := literal(paths...)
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

// SignsCommits says whether git config here sets commit.gpgSign, read as git reads it, includes
// and an explicit false among them. A value git cannot read as a boolean is an error.
func (r Repo) SignsCommits(ctx context.Context) (bool, error) {
	out, err := r.text(ctx, "config", "--type=bool", "--get", "commit.gpgSign")
	if ExitCode(err) == 1 {
		return false, nil
	}
	return out == "true", err
}

// SigningFormat is the format git signs commits in here when commit.gpgSign is on: gpg.format,
// or openpgp, git's default, without it. It is "" when commit.gpgSign is off.
func (r Repo) SigningFormat(ctx context.Context) (string, error) {
	sign, err := r.SignsCommits(ctx)
	if err != nil || !sign {
		return "", err
	}
	format, err := r.text(ctx, "config", "--get", "gpg.format")
	switch {
	case ExitCode(err) == 1:
		return "openpgp", nil
	case err == nil && format == "":
		return "", errors.New("gpg.format is empty, so git cannot sign")
	}
	return format, err
}

// SignsWithoutPrompt says whether git signs in format with no program able to ask for a
// passphrase: SSH through git's own ssh-keygen, with no gpg.ssh.program and no key command, where
// git runs without a terminal, askpass or agent. gpg asks through gpg-agent, a program that
// gpg.ssh.program names may be a password manager's with a window of its own, and an agent may
// ask to confirm a key.
func (r Repo) SignsWithoutPrompt(ctx context.Context, format string) (bool, error) {
	if format != "ssh" || !signerWithoutTerminal {
		return false, nil
	}
	for _, key := range []string{"gpg.ssh.program", "gpg.ssh.defaultKeyCommand"} {
		_, err := r.text(ctx, "config", "--get", key)
		switch {
		case ExitCode(err) == 1:
		case err != nil:
			return false, err
		default:
			return false, nil
		}
	}
	return true, nil
}

// ErrNotSigned is a commit that commit.gpgSign asks git to sign and that git could not sign.
var ErrNotSigned = errors.New("git could not sign the commit, which commit.gpgSign asks for")

// signing marks a git command that may start the signing program, which must find no terminal
// and no askpass program to ask for a passphrase with.
type signing struct{}

// Sign says whether and how CommitFiles signs.
type Sign int

const (
	// Unsigned makes no signature.
	Unsigned Sign = iota
	// SignQuietly signs where the signing program finds no terminal, no askpass program and no
	// SSH agent, so a key that needs any of them fails to sign.
	SignQuietly
	// SignAtTerminal signs where the signing program may ask for a passphrase at the terminal
	// aqt-rig runs in, for a run a person started there.
	SignAtTerminal
)

// CommitFiles makes a commit on parent of its tree with files, by their slash paths, set to their
// content. It touches no branch, no working tree and not the index. Unless sign is Unsigned, git
// signs it with the key and format its config names, and a signature that fails fails the commit.
func (r Repo) CommitFiles(ctx context.Context, parent, message string, files map[string][]byte, sign Sign) (string, error) {
	tree, err := r.treeFrom(ctx, parent, func(run func(args ...string) error) error {
		for _, path := range slices.Sorted(maps.Keys(files)) {
			blob, err := r.runWith(ctx, timeout, nil, bytes.NewReader(files[path]), "hash-object", "-w", "--stdin")
			if err != nil {
				return err
			}
			if err := run("update-index", "--add", "--cacheinfo", "100644,"+strings.TrimSpace(string(blob))+","+path); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return "", err
	}
	var extra []string
	switch sign {
	case Unsigned:
		return r.CommitTree(ctx, tree, message, parent)
	case SignQuietly:
		ctx, extra = context.WithValue(ctx, signing{}, true), []string{"SSH_ASKPASS_REQUIRE=never", "SSH_AUTH_SOCK="}
	case SignAtTerminal:
	}
	out, err := r.runWith(ctx, timeout, extra, nil, "commit-tree", "-S", "-m", message, "-p", parent, tree)
	if err != nil {
		return "", fmt.Errorf("%w: %w", ErrNotSigned, err)
	}
	return strings.TrimSpace(string(out)), nil
}

// CommitPath makes the commit on parent that Commit would make of path, and moves no branch and
// leaves the index alone.
func (r Repo) CommitPath(ctx context.Context, parent, message, path string) (string, error) {
	tree, err := r.treeFrom(ctx, parent, func(run func(args ...string) error) error {
		return run(append([]string{"add", "-A", "--"}, literal(path)...)...)
	})
	if err != nil {
		return "", err
	}
	return r.CommitTree(ctx, tree, message, parent)
}

// treeFrom writes the tree of parent as change leaves it. run runs git on an index of its own,
// without the owner's hooks and without the shared index file core.splitIndex would leave in .git.
func (r Repo) treeFrom(ctx context.Context, parent string, change func(run func(args ...string) error) error) (tree string, err error) {
	dir, err := os.MkdirTemp("", "aqt-rig-index-")
	if err != nil {
		return "", err
	}
	defer func() { err = errors.Join(err, os.RemoveAll(dir)) }()
	index := []string{"GIT_INDEX_FILE=" + filepath.Join(dir, "index")}
	config := []string{"-c", "core.splitIndex=false", "-c", "core.hooksPath=" + filepath.Join(dir, "no-hooks")}
	var out []byte
	run := func(args ...string) (err error) {
		out, err = r.runWith(ctx, timeout, index, nil, slices.Concat(config, args)...)
		return err
	}
	if err := run("read-tree", parent); err != nil {
		return "", err
	}
	if err := change(run); err != nil {
		return "", err
	}
	if err := run("write-tree"); err != nil {
		return "", err
	}
	return strings.TrimSpace(string(out)), nil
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
// command at another repository, such as the one whose hook or `git rebase --exec` started
// aqt-rig, so every git command aqt-rig starts runs without them, in any case since Windows
// ignores it. GIT_CONFIG_PARAMETERS and GIT_CONFIG_COUNT are on git's list and not on this one:
// they carry settings, and on some machines the credential helper that fetch and push need.
var repoLocation = []string{
	"GIT_ALTERNATE_OBJECT_DIRECTORIES", "GIT_CONFIG",
	"GIT_OBJECT_DIRECTORY", "GIT_DIR", "GIT_WORK_TREE", "GIT_IMPLICIT_WORK_TREE", "GIT_GRAFT_FILE",
	"GIT_INDEX_FILE", "GIT_NO_REPLACE_OBJECTS", "GIT_REPLACE_REF_BASE", "GIT_PREFIX",
	"GIT_INTERNAL_SUPER_PREFIX", "GIT_SHALLOW_FILE", "GIT_COMMON_DIR",
}

// inherited is the environment of a program aqt-rig starts without repoLocation, so the folder a
// command names is the repository git works on.
func inherited() []string {
	return command.WithEnv(slices.DeleteFunc(os.Environ(), func(entry string) bool {
		name, _, _ := strings.Cut(entry, "=")
		return slices.Contains(repoLocation, strings.ToUpper(name))
	}), nil)
}

// Init makes dir a new repository whose first branch is branch, whatever repository the
// environment points at.
func Init(ctx context.Context, dir, branch string) error {
	_, err := Repo{Dir: "."}.run(ctx, "init", "-q", "--initial-branch="+branch, "--end-of-options", dir)
	return err
}

// Clone clones from into dir. With a terminal, git may ask there for a passphrase, a host key
// or a login, and has no timeout. Without one, git never waits for anyone. Its error shows the URL
// as ShownURL does. git clones into a new folder beside dir, which takes its place once it is whole, so
// a clone that is cut off leaves nothing at dir, and the next one starts over. Only what this clone made
// is removed, so what a killed one left stays beside dir. The post-checkout hook runs last, so it sees
// the folder that stays, and a clone whose hook fails stays next to the error.
func Clone(ctx context.Context, from, dir string, terminal io.Reader, progress io.Writer) error {
	env := inherited()
	if terminal == nil {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, networkTimeout)
		defer cancel()
		env = append(env, quietEnv...)
	}
	// As git makes them, since they are the owner's.
	if err := os.MkdirAll(filepath.Dir(dir), 0o777); err != nil { //nolint:gosec // The umask of the owner decides.
		return fmt.Errorf("clone into %s: %w", dir, err)
	}
	beside, err := os.MkdirTemp(filepath.Dir(dir), "."+filepath.Base(dir)+".aqt-rig-clone-*")
	if err != nil {
		return fmt.Errorf("clone into %s: %w", dir, err)
	}
	partial := filepath.Join(beside, "clone")
	// It stays when a filter of the owner's left something there.
	defer func() { _ = os.Remove(beside) }()
	shown := func(text string) string { return command.WithoutLogins(strings.ReplaceAll(text, from, ShownURL(from))) }
	run := func(args ...string) error {
		cmd := exec.CommandContext(ctx, "git", args...)
		cmd.Env, cmd.WaitDelay = env, command.OutputWait
		var stderr bytes.Buffer
		out := &shownWriter{w: progress, shown: shown}
		cmd.Stdin, cmd.Stdout, cmd.Stderr = terminal, out, io.MultiWriter(out, &stderr)
		if err := errors.Join(cmd.Run(), out.finish()); !succeeded(err) {
			return command.NewError("git", []string{"clone", ShownURL(from), dir}, shown(stderr.String()), err)
		}
		return nil
	}
	clone := func() (head string, err error) {
		if err := run("clone", "--no-checkout", "--end-of-options", from, partial); err != nil {
			return "", err
		}
		head, err = Repo{Dir: partial}.text(ctx, "rev-parse", "-q", "--verify", "HEAD")
		if ExitCode(err) == 1 {
			return "", nil
		}
		if err != nil {
			return "", err
		}
		// This writes the files without the hook, and no ref.
		return head, run("-C", partial, "read-tree", "-m", "-u", "HEAD")
	}
	head, err := clone()
	if err != nil {
		return errors.Join(err, os.RemoveAll(partial))
	}
	if err := os.Rename(partial, dir); err != nil {
		return errors.Join(err, os.RemoveAll(partial))
	}
	// The hook does not see it, as it sees none after a clone by git.
	_ = os.Remove(beside)
	if head == "" {
		// git runs no hook for a clone without a commit.
		return nil
	}
	env = append(env, "GIT_DIR="+filepath.ToSlash(filepath.Join(dir, ".git")))
	runHook := []string{"-C", dir, "hook", "run", "--ignore-missing", "post-checkout", "--"}
	if _, err := (Repo{Dir: dir}).run(ctx, "hook", "-h"); ExitCode(err) == 1 {
		// Git before 2.36 has no command for a hook. Its shell knows how to start one on Windows too.
		runHook = []string{"-C", dir, "-c", `alias.run-hook=!f() { hook="$(git rev-parse --git-path hooks)/post-checkout"; [ ! -x "$hook" ] || "$hook" "$@"; }; f`, "run-hook"}
	}
	return run(append(runHook, strings.Repeat("0", len(head)), head, "1")...)
}

// ShownURL is a URL as output may show it: without the login of an http or https URL, where the name
// alone can be a token, and without the password of any other.
func ShownURL(raw string) string {
	scheme, rest, ok := strings.Cut(raw, "://")
	if !ok {
		return raw
	}
	host, _, _ := strings.Cut(rest, "/")
	if _, err := url.Parse(raw); err != nil || strings.Contains(host, ":") && !strings.Contains(host, "@") {
		// A password with a slash in it ends the host too early, and its start may look like a port.
		host = rest
	}
	at := strings.LastIndex(host, "@")
	if at < 0 {
		return raw
	}
	if strings.HasPrefix(strings.ToLower(scheme), "http") {
		return scheme + "://" + rest[at+1:]
	}
	name, _, _ := strings.Cut(host[:at], ":")
	return scheme + "://" + name + rest[at:]
}

// shownWriter passes on what git prints as shown gives it, and lets the two goroutines that copy a
// command's output and errors write to one writer. It holds the last word back while that may be the
// start of a URL, and nothing else, since a hook may ask a question and wait.
type shownWriter struct {
	mu    sync.Mutex
	w     io.Writer
	shown func(string) string
	rest  []byte
}

func (s *shownWriter) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.rest = append(s.rest, p...)
	end := bytes.LastIndexAny(s.rest, " \t\r\n") + 1
	if !startsURL.Match(s.rest[end:]) {
		end = len(s.rest)
	}
	line := string(s.rest[:end])
	s.rest = s.rest[end:]
	if _, err := io.WriteString(s.w, s.shown(line)); err != nil {
		return 0, err
	}
	return len(p), nil
}

// startsURL finds a URL in a word, or the start of a scheme of git's at its end.
var startsURL = regexp.MustCompile(`(?i)://|(h|ht|htt|https?|s|ss|ssh|f|ft|ftps?|g|gi|git)$|(https?|ssh|ftps?|git):/?$`)

// finish passes on what is left.
func (s *shownWriter) finish() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := io.WriteString(s.w, s.shown(string(s.rest)))
	return err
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

// literal makes each path a pathspec that matches that path alone, never as a pattern.
func literal(paths ...string) []string {
	specs := make([]string, len(paths))
	for i, p := range paths {
		specs[i] = ":(literal)" + p
	}
	return specs
}

// readAt reads files as the commit rev has them, by slash path, in one git cat-file --batch. A
// file the commit does not have is missing from the result.
func (r Repo) readAt(ctx context.Context, rev string, paths []string) (map[string][]byte, error) {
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

// ReadObjects reads objects by the names git cat-file --batch takes, such as an object id, in one
// run. An object git does not have is missing from the result.
func (r Repo) ReadObjects(ctx context.Context, names []string) (map[string][]byte, error) {
	objects := map[string][]byte{}
	if len(names) == 0 {
		return objects, nil
	}
	var input strings.Builder
	for _, name := range names {
		input.WriteString(name + "\n")
	}
	out, err := r.runWith(ctx, timeout, nil, strings.NewReader(input.String()), "cat-file", "--batch")
	if err != nil {
		return nil, err
	}
	for _, name := range names {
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
			return nil, fmt.Errorf("git cat-file --batch: unexpected output for %s", name)
		}
		objects[name], out = rest[:size], rest[size+1:]
	}
	return objects, nil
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
	return r.lsTree(ctx, rev, literal(dir), "-r", "--full-tree")
}

// lsTree lists the entries of rev that specs match, as git ls-tree with flags lists them.
func (r Repo) lsTree(ctx context.Context, rev string, specs []string, flags ...string) ([]TreeEntry, error) {
	out, err := r.run(ctx, slices.Concat([]string{"ls-tree", "-z"}, flags, []string{"--end-of-options", rev, "--"}, specs)...)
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
	contents, err := r.readAt(ctx, rev, files)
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

// HooksDir is the absolute folder git takes hooks from, which core.hooksPath moves, and the git
// folder that worktrees share.
func (r Repo) HooksDir(ctx context.Context) (hooks, common string, err error) {
	paths, _, err := r.gitPaths(ctx, false, []string{"--git-path", "hooks"}, []string{"--git-common-dir"})
	if err != nil {
		return "", "", err
	}
	return filepath.Clean(strings.TrimSpace(paths[0])), strings.TrimSpace(paths[1]), nil
}

// IndexFile is the absolute path of the index, which a worktree has in the git folder of its main
// checkout.
func (r Repo) IndexFile(ctx context.Context) (string, error) {
	paths, _, err := r.gitPaths(ctx, false, []string{"--git-path", "index"})
	if err != nil {
		return "", err
	}
	return filepath.Clean(strings.TrimSpace(paths[0])), nil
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

// Ignores says whether git's ignore rules hide path, a slash path relative to Dir that need not
// exist. A tracked path is never hidden.
func (r Repo) Ignores(ctx context.Context, path string) (bool, error) {
	_, err := r.run(ctx, "check-ignore", "-q", "--", path)
	switch {
	case err == nil:
		return true, nil
	case ExitCode(err) == 1:
		return false, nil
	}
	return false, err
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
// neither disk nor HEAD holds, is missing from the result. read holds what some of files held when
// they were read, nil for one that was not there. Such a file departs as well when HEAD does not
// hold that, since the disk may have changed since.
func (r Repo) Departures(ctx context.Context, files []string, read map[string][]byte) ([]Departed, error) {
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
	read = maps.Clone(read)
	maps.DeleteFunc(read, func(file string, _ []byte) bool {
		return slices.ContainsFunc(departed, func(d Departed) bool { return d.File == file })
	})
	since, err := r.departedSince(ctx, read, head)
	if err != nil {
		return nil, err
	}
	departed = append(departed, since...)
	r.nameIgnoreRules(ctx, files, departed)
	return departed, nil
}

// departedSince are the files of read that head, the blob ids HEAD holds, does not hold as they were
// read.
func (r Repo) departedSince(ctx context.Context, read map[string][]byte, head map[string]string) ([]Departed, error) {
	var departed []Departed
	for _, file := range slices.Sorted(maps.Keys(read)) {
		how, err := r.departure(ctx, file, read[file], head)
		if err != nil {
			return nil, err
		}
		if how != "" {
			departed = append(departed, Departed{File: file, How: how})
		}
	}
	return departed, nil
}

// IsBlob says whether id is the blob that holds data as it is, without a filter.
func IsBlob(data []byte, id string) bool {
	hash := sha1.New() //nolint:gosec // Git names a blob by its SHA-1.
	if len(id) == hex.EncodedLen(sha256.Size) {
		hash = sha256.New()
	}
	fmt.Fprintf(hash, "blob %d\x00%s", len(data), data)
	return hex.EncodeToString(hash.Sum(nil)) == id
}

// departure is how data, which file held when it was read or nil when it was not there, departs from
// the blob ids of head, and "" when it does not.
func (r Repo) departure(ctx context.Context, file string, data []byte, head map[string]string) (Departure, error) {
	id, ok := head[file]
	switch {
	case data == nil:
		for held := range head {
			if held == file || strings.HasPrefix(held, file+"/") {
				return NotAsHead, nil
			}
		}
		return "", nil
	case !ok:
		return NotInHead, nil
	case id == "":
		return NotAsHead, nil
	}
	if IsBlob(data, id) {
		return "", nil
	}
	// A filter or a line ending may make another blob of it.
	out, err := r.runWith(ctx, timeout, nil, bytes.NewReader(data), "hash-object", "--stdin", "--path="+file)
	switch {
	case err != nil:
		return "", err
	case strings.TrimSpace(string(out)) != id:
		return NotAsHead, nil
	}
	return "", nil
}

// nameIgnoreRules sets the rule that ignores each file of departed that HEAD does not hold, of
// the files at or under files that git lists as ignored and untracked. The rules only word a
// message, so a git that fails names none.
func (r Repo) nameIgnoreRules(ctx context.Context, files []string, departed []Departed) {
	if !slices.ContainsFunc(departed, func(d Departed) bool { return d.How == NotInHead }) {
		return
	}
	out, err := r.run(ctx, append([]string{"ls-files", "-z", "--others", "--ignored", "--exclude-standard", "--"}, literal(files...)...)...)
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
	// What git replace shows in place of the commit is not what the commit holds.
	stored := r
	stored.env = append(slices.Clone(r.env), "GIT_NO_REPLACE_OBJECTS=1")
	entries, err := stored.lsTree(ctx, "HEAD", literal(files...), "-r")
	if err != nil {
		if _, unborn := r.Resolve(ctx, "HEAD"); unborn != nil {
			return head, nil //nolint:nilerr // A HEAD without a commit holds nothing.
		}
		return nil, err
	}
	for _, e := range entries {
		head[e.Path] = ""
		if e.Regular() {
			head[e.Path] = e.Object
		}
	}
	return head, nil
}

// blobIDs are the ids git would give files on disk if it stored them now, filters included.
func (r Repo) blobIDs(ctx context.Context, files []string) ([]string, error) {
	if len(files) == 0 {
		return nil, nil
	}
	// hash-object reads --stdin-paths relative to the worktree root even with -C.
	dir, err := filepath.Abs(r.Dir)
	if err != nil {
		return nil, fmt.Errorf("locate the config folder: %w", err)
	}
	var input strings.Builder
	for _, file := range files {
		input.WriteString(quoted(filepath.ToSlash(filepath.Join(dir, file))) + "\n")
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

// OutgoingPaths includes even changes reverted by another outgoing commit. Combined
// merge diffs exclude paths simply inherited from the upstream parent.
func (r Repo) OutgoingPaths(ctx context.Context, from, to string) ([]string, error) {
	out, err := r.run(ctx, "log", "--no-show-signature", "--format=", "--name-only", "--no-renames", "-z", "--diff-merges=combined", "--end-of-options", to, "^"+from)
	if err != nil {
		return nil, err
	}
	// A merge keeping one parent's version can silently undo the other.
	net, err := r.ChangedPaths(ctx, from, to)
	if err != nil {
		return nil, err
	}
	paths := slices.Concat(net, splitZ(out))
	slices.Sort(paths)
	return slices.Compact(paths), nil
}
