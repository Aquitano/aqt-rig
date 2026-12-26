// Package extensions installs a TypeScript repo's extensions from the commit its checkout is on
// and runs them after every sync, apply and upgrade. An extension observes a run: it gets the
// status on standard input, and nothing it does changes the run.
package extensions

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Aquitano/aqt-rig/internal/command"
	"github.com/Aquitano/aqt-rig/internal/config"
	"github.com/Aquitano/aqt-rig/internal/git"
	"github.com/Aquitano/aqt-rig/internal/report"
	"github.com/Aquitano/aqt-rig/internal/rigts"
	"github.com/Aquitano/aqt-rig/internal/state"
)

// Timeout ends an extension, and every process it started, that runs longer.
const Timeout = 2 * time.Minute

// EventVariable names the command an extension follows. An aqt-rig started with it set runs
// inside an extension, and installs and runs none itself.
const EventVariable = "AQT_RIG_EVENT"

// Entry is the file aqt-rig runs in each extension's folder.
const Entry = "index.ts"

// namePattern is the name of an extension's folder. Another folder under extensions/, or one
// without index.ts, holds helpers that extensions import.
var namePattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]*$`)

// Dir holds the install: one folder per install, named after the commit it was made from, laid out as the repo is, with
// extensions/ and .rig/aqt-rig.ts, so relative imports resolve as they do in an editor.
func Dir(store state.Store) string {
	return filepath.Join(store.Dir(), "extensions")
}

// LockFile is held while one run installs and runs extensions, so no run removes an install
// another run's extension is running from. It is beside Dir, which an install empties.
func LockFile(store state.Store) string {
	return filepath.Join(store.Dir(), "extensions.lock")
}

// Install makes the install match the commit HEAD of repo is on, read from git objects and never
// from the working tree, and records the commit. It keeps the install while the commit has the same
// extensions and the installed files are still theirs. A commit without extensions removes the
// install. A folder without its own .git, a branch with no commit, a commit without rig.yaml, or
// whose rig.yaml does not load, or a failed install, leaves the previous one as it is. Then the error
// says why, and nothing may run from it, since nobody compared it with the commit. Only a NotRemovedError
// comes with an install that is the commit's.
func Install(ctx context.Context, store state.Store, repo string) error {
	r, head, err := checkedOut(ctx, repo)
	if err != nil {
		return err
	}
	st, err := store.Load()
	if err != nil {
		return err
	}
	if head == "" {
		return unlessNone(st, fmt.Errorf("%s has no commit to install extensions from", repo))
	}
	entries, err := r.Tree(ctx, head, config.ExtensionsDir)
	if err != nil {
		return err
	}
	files := filesOf(entries)
	keep := st.Extensions != nil && (st.Extensions.Commit == head || st.Extensions.Files == files) &&
		isWhole(ctx, filepath.Join(Dir(store), st.Extensions.Folder), entries)
	if keep && st.Extensions.Commit == head {
		return removeOthers(Dir(store), st.Extensions.Folder)
	}
	if err := configLoads(ctx, r, head); err != nil {
		if errors.Is(err, errNoRig) {
			return unlessNone(st, err)
		}
		return err
	}
	if len(entries) == 0 {
		return remove(store, st)
	}
	installed := state.Extensions{Commit: head, Files: files}
	if keep {
		installed.Folder = st.Extensions.Folder
	} else if installed.Folder, err = unpack(ctx, r, head, entries, Dir(store)); err != nil {
		return fmt.Errorf("install the extensions of %s: %w", head, err)
	}
	return record(store, installed)
}

// record saves the install in the state, and then removes every other one.
func record(store state.Store, installed state.Extensions) error {
	err := store.Update(func(st *state.State) {
		if st.Extensions != nil {
			installed.Failed = st.Extensions.Failed
		}
		st.Extensions = &installed
	})
	if err != nil {
		return err
	}
	return removeOthers(Dir(store), installed.Folder)
}

// NotRemovedError is an older install, or what is left of one, that stayed beside the current one.
type NotRemovedError struct{ err error }

func (e NotRemovedError) Error() string { return e.err.Error() }

func (e NotRemovedError) Unwrap() error { return e.err }

// unlessNone is why, or nothing on a machine without an install, which has none to keep from running.
func unlessNone(st state.State, why error) error {
	if st.Extensions == nil {
		return nil
	}
	return why
}

var errNoRig = errors.New("has no rig.yaml")

// configLoads fails for a commit without a rig.yaml, and for one whose rig.yaml does not load.
func configLoads(ctx context.Context, r git.Repo, head string) error {
	data, committed, err := r.Show(ctx, head, "rig.yaml")
	if err != nil {
		return err
	}
	if !committed {
		return fmt.Errorf("commit %s %w", head, errNoRig)
	}
	if _, err := config.ParseRig(data); err != nil {
		return fmt.Errorf("rig.yaml at %s: %w", head, err)
	}
	return nil
}

// filesOf is a hash of the path, mode and git object of each entry.
func filesOf(entries []git.TreeEntry) string {
	sum := sha256.New()
	for _, e := range entries {
		fmt.Fprintf(sum, "%s %s %s\x00", e.Mode, e.Object, e.Path)
	}
	return hex.EncodeToString(sum.Sum(nil))
}

// HasExtension says the commit HEAD of repo is on has an extension, extensions/<name>/index.ts.
// A folder without its own .git, even inside another checkout, and a checkout with no commit yet,
// have none.
func HasExtension(ctx context.Context, repo string) (bool, error) {
	r, head, err := checkedOut(ctx, repo)
	if head == "" || err != nil {
		return false, err
	}
	entries, err := r.Tree(ctx, head, config.ExtensionsDir)
	if err != nil {
		return false, readFailed(repo, err)
	}
	return slices.ContainsFunc(entries, func(e git.TreeEntry) bool {
		name, file, _ := strings.Cut(strings.TrimPrefix(e.Path, config.ExtensionsDir+"/"), "/")
		return file == Entry && namePattern.MatchString(name) && e.Regular()
	}), nil
}

// checkedOut is the checkout in repo itself and the commit HEAD is on there, or "" when repo has
// no .git of its own or its branch no commit yet. A commit HEAD names that is not in the repo is
// an error.
func checkedOut(ctx context.Context, repo string) (git.Repo, string, error) {
	r, own, err := git.Own(repo)
	if !own || err != nil {
		return r, "", readFailed(repo, err)
	}
	head, err := r.HeadCommit(ctx)
	if head == "" || err != nil {
		return r, "", readFailed(repo, err)
	}
	if _, err := r.Resolve(ctx, head); err != nil {
		return r, "", readFailed(repo, fmt.Errorf("commit %s is not in the repo: %w", head, err))
	}
	return r, head, nil
}

func readFailed(repo string, err error) error {
	if err == nil {
		return nil
	}
	return fmt.Errorf("read the commit %s is on: %w", repo, err)
}

// isWhole says whether the install in dir still has each entry as the commit has it, and the helper.
func isWhole(ctx context.Context, dir string, entries []git.TreeEntry) bool {
	want := map[string]bool{rigts.HelperFile: true}
	for _, e := range entries {
		want[e.Path] = true
		data, executable, err := readInstalled(dir, e.Path)
		if err != nil || !git.IsBlob(data, e.Object) {
			return false
		}
		if runtime.GOOS != "windows" && executable != (e.Mode == "100755") {
			return false
		}
	}
	// The editor helper can summarize a whole folder, hiding extra entry points.
	err := fs.WalkDir(os.DirFS(dir), ".", func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !entry.IsDir() {
			if !want[path] {
				return fs.ErrInvalid
			}
			delete(want, path)
		}
		return nil
	})
	return err == nil && len(want) == 0 && helperIsCurrent(ctx, dir)
}

// readInstalled reads a file of the install in dir. An install has no links, so one on the way is an
// error.
func readInstalled(dir, file string) (data []byte, executable bool, err error) {
	at := dir
	for _, name := range strings.Split(file, "/") {
		if info, err := os.Lstat(at); err != nil || !info.IsDir() {
			return nil, false, errors.Join(err, fmt.Errorf("%s is no folder", at))
		}
		at = filepath.Join(at, name)
	}
	info, err := os.Lstat(at)
	if err != nil || !info.Mode().IsRegular() {
		return nil, false, errors.Join(err, fmt.Errorf("%s is no file", at))
	}
	data, err = os.ReadFile(at)
	return data, info.Mode().Perm()&0o100 != 0, err
}

// helperIsCurrent says whether the install in dir holds the helper this aqt-rig writes, so a new
// aqt-rig installs its own helper again.
func helperIsCurrent(ctx context.Context, dir string) bool {
	installed, _, err := readInstalled(dir, rigts.HelperFile)
	if err != nil {
		return false
	}
	fresh, err := rigts.Helper(ctx, dir, rigts.ValueTypes{})
	return err == nil && string(installed) == fresh
}

// unpack writes the entries of commit head, and a helper, into a temporary folder in parent and
// renames it to a new folder parent/<head>-<suffix>, whose name it returns. It never removes a
// folder, so the install the state names stays whole whatever happens here.
func unpack(ctx context.Context, r git.Repo, head string, entries []git.TreeEntry, parent string) (folder string, err error) {
	if err := os.MkdirAll(parent, 0o700); err != nil {
		return "", err
	}
	temp, err := os.MkdirTemp(parent, ".install-*")
	if err != nil {
		return "", err
	}
	defer func() {
		if err != nil {
			err = errors.Join(err, os.RemoveAll(temp))
		}
	}()
	if err := r.WriteFiles(ctx, head, entries, temp); err != nil {
		return "", err
	}
	helper, err := rigts.Helper(ctx, temp, rigts.ValueTypes{})
	if err != nil {
		return "", err
	}
	if err := writeFile(filepath.Join(temp, filepath.FromSlash(rigts.HelperFile)), []byte(helper), 0o600); err != nil {
		return "", err
	}
	folder = head + "-" + strings.TrimPrefix(filepath.Base(temp), ".install-")
	return folder, os.Rename(temp, filepath.Join(parent, folder))
}

func writeFile(path string, data []byte, perm os.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	return os.WriteFile(path, data, perm)
}

func remove(store state.Store, st state.State) error {
	if st.Extensions != nil {
		if err := store.Update(func(st *state.State) { st.Extensions = nil }); err != nil {
			return err
		}
	}
	return os.RemoveAll(Dir(store))
}

// removeOthers removes every install but the one in folder, and what a run that was cut off left
// behind.
func removeOthers(dir, folder string) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return NotRemovedError{err}
	}
	var failed []error
	for _, entry := range entries {
		if entry.Name() != folder {
			failed = append(failed, os.RemoveAll(filepath.Join(dir, entry.Name())))
		}
	}
	if err := errors.Join(failed...); err != nil {
		return NotRemovedError{err}
	}
	return nil
}

// Env is what extensions run with.
type Env struct {
	Store state.Store
	Home  string
	Repo  string
	// Path is the tool path, where node is found and which extensions get as PATH.
	Path string
	// OwnNode is aqt-rig's own Node, which runs the extensions when Path has no node that runs
	// .ts files. It is empty where aqt-rig has no Node to download.
	OwnNode string
	Getenv  func(string) string
	Environ []string
	Stdout  io.Writer
	Stderr  io.Writer
	// Events are the commands the run was, in order: a sync that also upgraded was two.
	Events []report.Event
	// Status is what status --json prints, which an extension reads on standard input.
	Status []byte
	Now    func() time.Time
}

var (
	errInterrupted = errors.New("stopped by an interrupt")
	errNotStarted  = errors.New("interrupted before it started")
)

// Run runs each installed extension in name order, once for each event, saves the ones that
// failed in the state in place of the last run's, and returns them. Once ctx ends, as an
// interrupt ends it, Run stops the extension that runs and starts none after it. Its error is a
// state or an install it could not read.
func Run(ctx context.Context, env Env) ([]state.ExtensionFailure, error) {
	st, err := env.Store.Load()
	if err != nil || st.Extensions == nil {
		return nil, err
	}
	installed := *st.Extensions
	dir := filepath.Join(Dir(env.Store), installed.Folder)
	names, err := extensionNames(dir)
	if err != nil {
		return nil, err
	}
	var failed []state.ExtensionFailure
	if len(names) > 0 {
		node, nodeErr := env.Node(ctx)
		for _, event := range env.Events {
			for _, name := range names {
				err := nodeErr
				switch {
				case ctx.Err() != nil:
					err = errNotStarted
				case err == nil:
					err = env.run(ctx, node, event, filepath.Join(dir, config.ExtensionsDir, name))
				}
				if err != nil {
					failed = append(failed, state.ExtensionFailure{Name: name, Event: event, Error: oneLine(err.Error()), At: env.Now()})
				}
			}
		}
	}
	return failed, env.Store.Update(func(st *state.State) {
		if st.Extensions != nil && st.Extensions.Commit == installed.Commit {
			st.Extensions.Failed = failed
		}
	})
}

// extensionNames are the folders under extensions/ in the install at dir that are extensions,
// sorted by name.
func extensionNames(dir string) ([]string, error) {
	entries, err := os.ReadDir(filepath.Join(dir, config.ExtensionsDir))
	if err != nil {
		return nil, err
	}
	var names []string
	for _, entry := range entries {
		info, err := os.Lstat(filepath.Join(dir, config.ExtensionsDir, entry.Name(), Entry))
		if entry.IsDir() && namePattern.MatchString(entry.Name()) && err == nil && info.Mode().IsRegular() {
			names = append(names, entry.Name())
		}
	}
	return names, nil
}

func (env Env) run(ctx context.Context, node string, event report.Event, dir string) error {
	limited, cancel := context.WithTimeout(ctx, Timeout)
	defer cancel()
	cmd := exec.CommandContext(limited, node, "--disable-warning=ExperimentalWarning", Entry)
	cmd.Dir = dir
	cmd.Stdin = bytes.NewReader(env.Status)
	var stderr bytes.Buffer
	cmd.Stdout = env.Stdout
	cmd.Stderr = io.MultiWriter(env.Stderr, &stderr)
	cmd.Env = env.variables(map[string]string{EventVariable: string(event)})
	err := command.Exec(limited, cmd)
	switch {
	case err == nil:
		return nil
	case ctx.Err() != nil:
		return errInterrupted
	case limited.Err() != nil:
		return fmt.Errorf("stopped after %s", Timeout)
	}
	if why := lastMessage(stderr.String()); why != "" {
		return fmt.Errorf("%w: %s", err, why)
	}
	return err
}

const (
	needNode     = "extensions need node 22.18 or later (23.6 or later on node 23) on the tool path"
	downloadNode = "aqt-rig tools downloads one for this checkout"
)

// ErrNoNode is why Node found no node that runs .ts files, as opposed to an error that kept it
// from looking.
var ErrNoNode = errors.New(needNode)

// nodeVersion is a Node version as node --version prints it: major, minor and patch.
type nodeVersion [3]int

func (v nodeVersion) runsTypeScript() bool {
	if v[0] == 23 {
		return v[1] >= 6
	}
	return slices.Compare(v[:], []int{22, 18, 0}) >= 0
}

func parseNodeVersion(text string) (nodeVersion, bool) {
	fields := strings.Split(strings.TrimPrefix(text, "v"), ".")
	var v nodeVersion
	if len(fields) != len(v) {
		return v, false
	}
	for i, field := range fields {
		n, err := strconv.Atoi(field)
		if err != nil {
			return v, false
		}
		v[i] = n
	}
	return v, true
}

// Node is the node extensions run with: the first node on the tool path when it runs .ts files,
// else aqt-rig's own Node when it does. It asks each for its version in Dir, with the variables
// extensions get, so a version manager's shim answers as it does for the installs there, and init
// asks the same before there is one.
func (env Env) Node(ctx context.Context) (string, error) {
	dir := Dir(env.Store)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	program, err := env.pathNode(ctx, dir)
	if err == nil {
		return program, nil
	}
	if env.OwnNode == "" {
		return "", err
	}
	if env.runsTypeScript(ctx, dir, env.OwnNode) == nil {
		return env.OwnNode, nil
	}
	return "", fmt.Errorf("%w; %s", err, downloadNode)
}

func (env Env) pathNode(ctx context.Context, dir string) (string, error) {
	onPath, ok := command.Find("node", env.Path, env.Getenv)
	if !ok {
		return "", fmt.Errorf("%w; found none", ErrNoNode)
	}
	// A relative folder on the tool path finds a node relative to this folder, not to the
	// extension folders node starts in.
	program, err := filepath.Abs(onPath)
	if err != nil {
		return "", err
	}
	return program, env.runsTypeScript(ctx, dir, program)
}

// runsTypeScript asks program for its version in dir, where no mise auto-install starts, and
// says why it cannot run .ts files.
func (env Env) runsTypeScript(ctx context.Context, dir, program string) error {
	limited, cancel := context.WithTimeout(ctx, Timeout)
	defer cancel()
	cmd := exec.CommandContext(limited, program, "--version")
	cmd.Dir = dir
	cmd.Env = env.variables(map[string]string{"MISE_AUTO_INSTALL": "false", "MISE_NOT_FOUND_AUTO_INSTALL": "false"})
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := command.Exec(limited, cmd); err != nil {
		return fmt.Errorf("%w: %w", ErrNoNode, command.NewError(program, []string{"--version"}, stderr.String(), err))
	}
	found := strings.TrimSpace(stdout.String())
	if version, ok := parseNodeVersion(found); !ok || !version.runsTypeScript() {
		return fmt.Errorf("%w; found %s at %s", ErrNoNode, found, program)
	}
	return nil
}

// variables are the environment node runs with, with set added.
func (env Env) variables(set map[string]string) []string {
	all := map[string]string{"PATH": env.Path, "HOME": env.Home, "DOTFILES": env.Repo}
	maps.Copy(all, set)
	return command.WithEnv(env.Environ, all)
}

// lastMessage is why Node stopped: the last line that is not indented, a lone } or Node's version.
// Node prints an error's stack, its properties and its cause indented below the error's message
// and closes the properties with a }, so for an error, uncaught or logged, this is its message,
// and otherwise what the extension printed last.
func lastMessage(stderr string) string {
	lines := strings.Split(stderr, "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		line := strings.TrimRight(lines[i], " \t\r")
		if line != "" && line != "}" && !strings.HasPrefix(line, " ") && !strings.HasPrefix(line, "\t") && !strings.HasPrefix(line, "Node.js v") {
			return line
		}
	}
	return ""
}

func oneLine(text string) string {
	return strings.Join(strings.Fields(text), " ")
}
