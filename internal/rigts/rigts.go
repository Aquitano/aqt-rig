// Package rigts turns a repo's rig.ts into rig.lock.yaml. It runs rig.ts in a JavaScript engine
// built into aqt-rig, in a child process of its own, where only the files of the repo can be
// imported and nothing reads the clock, the environment or the network. Every other command
// reads rig.lock.yaml. It also finds the Node that extensions run with, through mise.
package rigts

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/Aquitano/aqt-rig/internal/command"
	"github.com/Aquitano/aqt-rig/internal/config"
)

// Timeout bounds each run of rig.ts, and each run of mise.
const Timeout = 3 * time.Minute

// Runtime runs rig.ts, and finds the Node that extensions run with through mise.
type Runtime struct {
	Home    string
	Getenv  func(string) string
	Environ []string
	// Stderr receives what rig.ts prints, and what mise prints while it installs Node.
	Stderr io.Writer
	// Ask asks a yes or no question. It is nil without a terminal.
	Ask func(question string) (bool, error)
}

// ErrNotTypeScript is a repo whose rig.yaml does not say config: ts.
var ErrNotTypeScript = errors.New("rig.yaml does not say config: ts, so there is no rig.ts to build")

// Build writes the lock file where the repo's lock mode keeps it, and .rig/aqt-rig.ts for an
// editor and tsc, and says whether the lock file changed.
func (rt Runtime) Build(ctx context.Context, repo string) (bool, error) {
	rig, err := typeScript(repo)
	if err != nil {
		return false, err
	}
	if status, err := config.CheckLock(repo); err == nil && status.State == config.LockNewer {
		return false, fmt.Errorf("%s: %s; this aqt-rig will not overwrite it", config.LockFile, status.Why)
	} else if err == nil && status.Helpers > config.LockHelpers {
		return false, fmt.Errorf("%s: it was built by a newer aqt-rig (helpers version %d, this one has %d); upgrade aqt-rig; this aqt-rig will not overwrite it", config.LockFile, status.Helpers, config.LockHelpers)
	}
	if _, err := WriteHelper(ctx, repo); err != nil {
		return false, err
	}
	lock, err := rt.Evaluate(ctx, repo)
	if err != nil {
		return false, err
	}
	if err := insideRepo(repo, filepath.Dir(filepath.FromSlash(rig.LockPath()))); err != nil {
		return false, err
	}
	return writeIfChanged(filepath.Join(repo, filepath.FromSlash(rig.LockPath())), lock)
}

// RemoveLocalLock deletes the .rig/rig.lock.yaml that lock: local left behind once rig.yaml says
// lock: committed, since nothing reads it any more, and says whether there was one.
func RemoveLocalLock(repo string) (bool, error) {
	if rig, err := config.LoadRig(repo); err != nil || rig.Config != config.TypeScript || rig.Lock != config.LockCommitted {
		return false, nil //nolint:nilerr // The command that reads rig.yaml reports its problems.
	}
	path := filepath.Join(repo, filepath.FromSlash(config.LocalLockFile))
	if info, err := os.Lstat(path); err != nil || !info.Mode().IsRegular() {
		return false, nil //nolint:nilerr // Nothing to remove, or something aqt-rig did not write.
	}
	if err := os.Remove(path); err != nil {
		return false, fmt.Errorf("remove %s, which lock: committed no longer reads: %w", config.LocalLockFile, err)
	}
	return true, nil
}

// Evaluate runs rig.ts and returns the rig.lock.yaml it gives, and writes nothing.
func (rt Runtime) Evaluate(ctx context.Context, repo string) ([]byte, error) {
	if _, err := typeScript(repo); err != nil {
		return nil, err
	}
	// An import through a link is one whose real path differs, so the repo is named by its own.
	repo, err := filepath.Abs(repo)
	if err != nil {
		return nil, err
	}
	if resolved, err := filepath.EvalSymlinks(repo); err == nil {
		repo = resolved
	}
	result, err := rt.run(ctx, repo)
	if err != nil {
		return nil, err
	}
	if leak := machinePath(result.Config, repo, rt.Home); leak != "" {
		return nil, fmt.Errorf("rig.ts put %q, a path of this machine, into its result, so the lock file would differ on every machine; write paths relative to the module, or under ~/", leak)
	}
	if err := evaluatedFiles(repo, result.Files); err != nil {
		return nil, err
	}
	return config.RenderLock(result.Files, result.Config)
}

func typeScript(repo string) (config.Rig, error) {
	rig, err := config.LoadRig(repo)
	if err != nil {
		return config.Rig{}, err
	}
	if rig.Config != config.TypeScript {
		return config.Rig{}, ErrNotTypeScript
	}
	return rig, nil
}

func writeIfChanged(path string, data []byte) (bool, error) {
	if old, err := os.ReadFile(path); err == nil && bytes.Equal(old, data) {
		return false, nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		return false, err
	}
	// A sync that reads the file while a build writes it sees the old file or the new one.
	temp, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".*")
	if err != nil {
		return false, err
	}
	_, err = temp.Write(data)
	err = errors.Join(err, temp.Close())
	if err == nil {
		err = os.Rename(temp.Name(), path)
	}
	if err != nil {
		return false, errors.Join(fmt.Errorf("write %s: %w", path, err), os.Remove(temp.Name()))
	}
	return true, nil
}

// node runs one pinned version of Node through mise exec.
type node struct {
	rt         Runtime
	mise       string
	use        string
	env        []string
	mayInstall bool
}

// prepare finds mise, and asks whether to install a runtime that is missing.
func (rt Runtime) prepare(ctx context.Context, want config.Runtime) (node, error) {
	tool, _, _ := strings.Cut(want.Use, "@")
	if tool != "node" {
		return node{}, fmt.Errorf("rig.yaml: runtime: use: %s is not supported; aqt-rig runs extensions with node, such as %s", want.Use, config.DefaultRuntime)
	}
	path := command.ToolPath(rt.Home, rt.Getenv)
	mise, ok := command.Find("mise", path, rt.Getenv)
	if !ok {
		return node{}, errors.New("aqt-rig runs extensions with node through mise, and mise is not on the tool path; install mise from https://mise.jdx.dev")
	}
	n := node{rt: rt, mise: mise, use: want.Use, env: command.WithEnv(rt.Environ, map[string]string{"PATH": path, "NO_COLOR": "1", "MISE_QUIET": "1"})}
	if want.Install == config.InstallAuto {
		n.mayInstall = true
		return n, nil
	}
	installed, err := n.installed(ctx)
	if err != nil || installed {
		return n, err
	}
	yes := false
	if want.Install == config.InstallAsk && rt.Ask != nil {
		if yes, err = rt.Ask(fmt.Sprintf("Extensions run with %s, which is not installed. Install it with mise?", want.Use)); err != nil {
			return node{}, err
		}
	}
	if !yes {
		return node{}, notInstalled(want.Use)
	}
	n.mayInstall = true
	return n, nil
}

// NodeBinary is the path of the node program of the runtime want names, as mise where finds it,
// after mise installs it when want allows. Extensions run it directly: mise exec would fall back
// to the node on PATH when the version is missing.
func (rt Runtime) NodeBinary(ctx context.Context, want config.Runtime) (string, error) {
	n, err := rt.prepare(ctx, want)
	if err != nil {
		return "", err
	}
	out, err := n.call(ctx, nil, "where", n.use)
	if command.Exited(err) {
		if !n.mayInstall {
			return "", notInstalled(n.use)
		}
		if _, err := n.call(ctx, rt.Stderr, "install", n.use); err != nil {
			return "", err
		}
		out, err = n.call(ctx, nil, "where", n.use)
	}
	if err != nil {
		return "", err
	}
	dir := strings.TrimSpace(string(out))
	if runtime.GOOS == "windows" {
		return filepath.Join(dir, "node.exe"), nil
	}
	return filepath.Join(dir, "bin", "node"), nil
}

func notInstalled(use string) error {
	return fmt.Errorf("%s is not installed; run mise install %s, or set runtime: install: auto in rig.yaml", use, use)
}

func (n node) installed(ctx context.Context) (bool, error) {
	_, err := n.call(ctx, nil, "where", n.use)
	if command.Exited(err) {
		return false, nil
	}
	return err == nil, err
}

// call runs mise from the home folder, or the temporary folder when the home folder does not
// exist yet, so a mise.toml in the repo plays no part.
func (n node) call(ctx context.Context, stderr io.Writer, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, Timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, n.mise, args...)
	cmd.Dir = n.rt.Home
	if info, err := os.Stat(cmd.Dir); err != nil || !info.IsDir() {
		cmd.Dir = os.TempDir()
	}
	cmd.Env = n.env
	var stdout, captured bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &captured
	if stderr != nil {
		cmd.Stderr = io.MultiWriter(&captured, stderr)
	}
	if err := command.Exec(ctx, cmd); err != nil {
		if ctx.Err() != nil {
			return nil, fmt.Errorf("mise %s: stopped after %s", strings.Join(args, " "), Timeout)
		}
		return stdout.Bytes(), command.NewError("mise", args, captured.String(), err)
	}
	return stdout.Bytes(), nil
}

// relative shortens the paths and file URLs of the repo in text to slash paths relative to it,
// and those of the home folder to ~/, so no message names a folder of this machine.
func relative(repo, home, text string) string {
	dirs := []struct{ path, short string }{{repo, ""}}
	if home != "" {
		// The resolved home goes first, since it can hold the other: /private/var/x holds /var/x
		// on macOS, where /var is a link.
		if resolved, err := filepath.EvalSymlinks(home); err == nil && resolved != home {
			dirs = append(dirs, struct{ path, short string }{resolved, "~/"})
		}
		dirs = append(dirs, struct{ path, short string }{home, "~/"})
	}
	for _, dir := range dirs {
		text = strings.ReplaceAll(text, repoURL(dir.path), dir.short)
		text = strings.ReplaceAll(text, dir.path+string(filepath.Separator), dir.short)
	}
	return text
}

// repoURL is the file URL of the repo folder, with a slash at the end, as Node writes it.
func repoURL(repo string) string {
	path := filepath.ToSlash(repo)
	if runtime.GOOS == "windows" {
		path = "/" + path
	}
	return (&url.URL{Scheme: "file", Path: strings.TrimSuffix(path, "/") + "/"}).String()
}

// machinePath finds a text in the evaluated config that holds the repo's or the home folder's
// absolute path, as import.meta.dirname or a stack trace would give it, or as import.meta.url
// spells it, with a space as %20.
func machinePath(evaluated json.RawMessage, repo, home string) string {
	var value any
	if json.Unmarshal(evaluated, &value) != nil {
		return ""
	}
	var paths []string
	for _, p := range []string{repo, home} {
		// A folder at the root, such as a home folder of /, spells as nothing and holds no path.
		for _, spelling := range []string{filepath.ToSlash(p), strings.TrimPrefix(repoURL(p), "file://")} {
			if spelling = strings.ToLower(strings.TrimRight(spelling, "/")); spelling != "" {
				paths = append(paths, spelling)
			}
		}
	}
	var found string
	var walk func(any)
	walk = func(v any) {
		switch v := v.(type) {
		case string:
			text := strings.ToLower(strings.ReplaceAll(v, "\\", "/"))
			for _, p := range paths {
				if found == "" && holdsPath(text, p) {
					found = v
				}
			}
		case []any:
			for _, item := range v {
				walk(item)
			}
		case map[string]any:
			for key, item := range v {
				walk(key)
				walk(item)
			}
		}
	}
	walk(value)
	return found
}

// holdsPath says whether text holds path as a whole path or as the start of one, so /tmp/rig
// holds /tmp/rig/base but not /tmp/rig-cache.
func holdsPath(text, path string) bool {
	for rest := text; ; {
		i := strings.Index(rest, path)
		if i < 0 {
			return false
		}
		rest = rest[i+len(path):]
		if next, _ := utf8.DecodeRuneInString(rest); rest == "" || !unicode.IsLetter(next) && !unicode.IsDigit(next) && !strings.ContainsRune("-_.", next) {
			return true
		}
	}
}

// evaluatedFiles fails when a file on disk no longer has the bytes rig.ts ran, since a lock file
// must not pair one version's result with another's hash.
func evaluatedFiles(repo string, files map[string][]byte) error {
	for file, ran := range files {
		disk, err := os.ReadFile(filepath.Join(repo, filepath.FromSlash(file)))
		if err != nil {
			return err
		}
		if !bytes.Equal(normalize(ran), normalize(disk)) {
			return fmt.Errorf("%s changed while rig.ts ran; build again", file)
		}
	}
	return nil
}

func normalize(data []byte) []byte {
	return bytes.ReplaceAll(data, []byte("\r\n"), []byte("\n"))
}
