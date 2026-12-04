// Package extensions installs a TypeScript repo's extensions from the commit its checkout is on
// and runs them after every sync, apply and upgrade. An extension observes a run: it gets the
// status on standard input, and nothing it does changes the run.
package extensions

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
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

// Dir holds the install: one folder per install, named after its commit, laid out as the repo is, with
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
// from the working tree, and records the commit and the runtime its rig.yaml names. A commit whose
// rig.yaml does not say config: ts, or without extensions, removes the install. A failed install
// leaves the previous one whole.
func Install(ctx context.Context, store state.Store, repo string) error {
	head := git.Head(ctx, repo)
	if head == "" {
		return nil
	}
	st, err := store.Load()
	if err != nil {
		return err
	}
	if st.Extensions != nil && st.Extensions.Commit == head && helperIsCurrent(filepath.Join(Dir(store), st.Extensions.Folder)) {
		return nil
	}
	r := git.Repo{Dir: repo}
	data, _, err := r.Show(ctx, head, "rig.yaml")
	if err != nil {
		return err
	}
	rig, err := config.ParseRig(data)
	if err != nil {
		return fmt.Errorf("rig.yaml at %s: %w", head, err)
	}
	var entries []git.TreeEntry
	if rig.Config == config.TypeScript {
		if entries, err = r.Tree(ctx, head, config.ExtensionsDir); err != nil {
			return err
		}
	}
	if len(entries) == 0 {
		return remove(store, st)
	}
	folder, err := unpack(ctx, r, head, entries, Dir(store))
	if err != nil {
		return fmt.Errorf("install the extensions of %s: %w", head, err)
	}
	err = store.Update(func(st *state.State) {
		installed := &state.Extensions{Commit: head, Folder: folder, Runtime: rig.Runtime}
		if st.Extensions != nil {
			installed.Failed = st.Extensions.Failed
		}
		st.Extensions = installed
	})
	if err != nil {
		return err
	}
	return removeOthers(Dir(store), folder)
}

// helperIsCurrent says whether the install in dir holds the helper this aqt-rig writes, so a new
// aqt-rig installs its own helper again.
func helperIsCurrent(dir string) bool {
	installed, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(rigts.HelperFile)))
	if err != nil {
		return false
	}
	fresh, err := rigts.Helper(dir)
	return err == nil && string(installed) == fresh
}

// unpack writes the entries of commit head, and a helper, into a temporary folder in parent and
// renames it to a new folder parent/<head>-<suffix>, whose name it returns. It never removes a
// folder, so the install the state names stays whole whatever happens here.
func unpack(ctx context.Context, r git.Repo, head string, entries []git.TreeEntry, parent string) (folder string, err error) {
	var files []string
	executable := map[string]bool{}
	for _, e := range entries {
		switch {
		case !e.Regular() || !filepath.IsLocal(filepath.FromSlash(e.Path)):
			return "", fmt.Errorf("%s is not a file but git mode %s; an extension holds only files", e.Path, e.Mode)
		case strings.ContainsAny(e.Path, "\n\r"):
			return "", fmt.Errorf("%q has a line break in its name, which an extension's file may not", e.Path)
		}
		files = append(files, e.Path)
		executable[e.Path] = e.Mode == "100755"
	}
	contents, err := r.ReadAt(ctx, head, files)
	if err != nil {
		return "", err
	}
	if len(contents) != len(files) {
		return "", fmt.Errorf("read %d of the %d files of %s", len(contents), len(files), config.ExtensionsDir)
	}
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
	for file, data := range contents {
		perm := os.FileMode(0o600)
		if executable[file] {
			perm = 0o700
		}
		if err := writeFile(filepath.Join(temp, filepath.FromSlash(file)), data, perm); err != nil {
			return "", err
		}
	}
	helper, err := rigts.Helper(temp)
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
		return err
	}
	var failed []error
	for _, entry := range entries {
		if entry.Name() != folder {
			failed = append(failed, os.RemoveAll(filepath.Join(dir, entry.Name())))
		}
	}
	return errors.Join(failed...)
}

// Env is what extensions run with.
type Env struct {
	Store   state.Store
	Home    string
	Repo    string
	Getenv  func(string) string
	Environ []string
	Stdout  io.Writer
	Stderr  io.Writer
	// Events are the commands the run was, in order: a sync that also upgraded was two.
	Events []report.Event
	// Status is what status --json prints, which an extension reads on standard input.
	Status []byte
	Now    func() time.Time
	// Node finds the node program of a runtime, after installing it when the runtime allows.
	Node func(context.Context, config.Runtime) (string, error)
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
		node, nodeErr := env.Node(ctx, installed.Runtime)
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
	cmd.Env = command.WithEnv(env.Environ, map[string]string{
		"PATH":        command.ToolPath(env.Home, env.Getenv),
		"HOME":        env.Home,
		"DOTFILES":    env.Repo,
		EventVariable: string(event),
	})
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

// lastMessage is why Node stopped: the last line that is not indented, a lone } or Node's version.
// Node prints an error's stack, its properties and its cause indented below the error's message
// and closes the properties with a }, so for an error, uncaught or logged, this is its message,
// and otherwise what the extension printed last.
func lastMessage(stderr string) string {
	lines := strings.Split(strings.TrimSpace(stderr), "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		line := strings.TrimRight(lines[i], "\r")
		if line != "" && line != "}" && !strings.HasPrefix(line, " ") && !strings.HasPrefix(line, "\t") && !strings.HasPrefix(line, "Node.js v") {
			return line
		}
	}
	return ""
}

func oneLine(text string) string {
	return strings.Join(strings.Fields(text), " ")
}
