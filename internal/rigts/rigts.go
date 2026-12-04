// Package rigts turns a repo's rig.ts into rig.lock.yaml. It runs rig.ts with Node, started
// through mise exec, with an empty environment and Node's permission model: no network, no
// other programs, no workers, no writing, and reading only inside the repo. Nothing else in
// aqt-rig runs JavaScript: every other command reads rig.lock.yaml.
package rigts

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/Aquitano/aqt-rig/internal/command"
	"github.com/Aquitano/aqt-rig/internal/config"
)

//go:embed loader.js
var loader []byte

// Timeout bounds each start of the runtime, an install by mise exec included.
const Timeout = 3 * time.Minute

// Runtime starts Node through mise exec, and finds it with mise where for extensions.
type Runtime struct {
	Home   string
	Getenv func(string) string
	// Stderr receives what rig.ts prints and Node's errors.
	Stderr io.Writer
	// Ask asks a yes or no question. It is nil without a terminal.
	Ask func(question string) (bool, error)
	// Starting, when set, hears the runtime before it starts.
	Starting func(use string)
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
	rig, err := typeScript(repo)
	if err != nil {
		return nil, err
	}
	// Node names modules by their real path, so the repo must be named that way too.
	if repo, err = filepath.Abs(repo); err != nil {
		return nil, err
	}
	if resolved, err := filepath.EvalSymlinks(repo); err == nil {
		repo = resolved
	}
	n, err := rt.prepare(ctx, rig.Runtime, "rig.ts runs")
	if err != nil {
		return nil, err
	}
	if rt.Starting != nil {
		rt.Starting(rig.Runtime.Use)
	}
	out, err := n.evaluate(ctx, repo)
	if err != nil {
		return nil, err
	}
	var result struct {
		Files  map[string]*string `json:"files"`
		Config json.RawMessage    `json:"config"`
	}
	if err := json.Unmarshal(out, &result); err != nil {
		return nil, fmt.Errorf("read what rig.ts evaluated to: %w", err)
	}
	if leak := machinePath(result.Config, repo, rt.Home); leak != "" {
		return nil, fmt.Errorf("rig.ts put %q, a path of this machine, into its result, so the lock file would differ on every machine; write paths relative to the module, or under ~/", leak)
	}
	contents, err := evaluatedFiles(repo, result.Files)
	if err != nil {
		return nil, err
	}
	return config.RenderLock(rig.Runtime.Use, contents, result.Config)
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

// prepare finds mise, and asks whether to install a runtime that is missing; runsWith says what
// runs with it.
func (rt Runtime) prepare(ctx context.Context, want config.Runtime, runsWith string) (node, error) {
	tool, _, _ := strings.Cut(want.Use, "@")
	if tool != "node" {
		return node{}, fmt.Errorf("rig.yaml: runtime: use: %s is not supported; aqt-rig runs rig.ts with node, such as %s", want.Use, config.DefaultRuntime)
	}
	path := command.ToolPath(rt.Home, rt.Getenv)
	mise, ok := command.Find("mise", path, rt.Getenv)
	if !ok {
		return node{}, errors.New("aqt-rig runs rig.ts with node through mise, and mise is not on the tool path; install mise from https://mise.jdx.dev")
	}
	n := node{rt: rt, mise: mise, use: want.Use, env: environment(rt.Getenv, path)}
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
		if yes, err = rt.Ask(fmt.Sprintf("%s with %s, which is not installed. Install it with mise?", runsWith, want.Use)); err != nil {
			return node{}, err
		}
	}
	if !yes {
		return node{}, notInstalled(want.Use)
	}
	n.mayInstall = true
	return n, nil
}

// passed are the variables mise needs to find itself, its installs and its settings, and that
// Windows needs to start a program. Node gets them too, since mise exec passes its environment
// on, but rig.ts cannot read them: the loader takes process away.
var passed = []string{
	"HOME", "USERPROFILE", "LOCALAPPDATA", "APPDATA", "SYSTEMROOT", "PATHEXT",
	"XDG_DATA_HOME", "XDG_CACHE_HOME", "XDG_CONFIG_HOME", "XDG_STATE_HOME",
	"MISE_DATA_DIR", "MISE_CACHE_DIR", "MISE_CONFIG_DIR", "MISE_STATE_DIR",
}

// environment is all Node and mise start with. TZ is fixed, so dates that rig.ts formats read
// the same on every machine.
func environment(getenv func(string) string, path string) []string {
	env := []string{"PATH=" + path, "TZ=UTC", "NO_COLOR=1", "MISE_QUIET=1"}
	for _, name := range passed {
		if value := getenv(name); value != "" {
			env = append(env, name+"="+value)
		}
	}
	return env
}

// NodeBinary is the path of the node program of the runtime want names, as mise where finds it,
// after mise installs it when want allows. Extensions run it directly: mise exec would fall back
// to the node on PATH when the version is missing.
func (rt Runtime) NodeBinary(ctx context.Context, want config.Runtime) (string, error) {
	n, err := rt.prepare(ctx, want, "Extensions run")
	if err != nil {
		return "", err
	}
	out, err := n.call(ctx, nil, nil, "where", n.use)
	if command.Exited(err) {
		if !n.mayInstall {
			return "", notInstalled(n.use)
		}
		if _, err := n.call(ctx, nil, rt.Stderr, "install", n.use); err != nil {
			return "", err
		}
		out, err = n.call(ctx, nil, nil, "where", n.use)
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
	_, err := n.call(ctx, nil, nil, "where", n.use)
	if command.Exited(err) {
		return false, nil
	}
	return err == nil, err
}

// call runs mise from the home folder, or the temporary folder when the home folder does not
// exist yet, so a mise.toml in the repo plays no part.
func (n node) call(ctx context.Context, stdin []byte, stderr io.Writer, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, Timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, n.mise, args...)
	cmd.Dir = n.rt.Home
	if info, err := os.Stat(cmd.Dir); err != nil || !info.IsDir() {
		cmd.Dir = os.TempDir()
	}
	cmd.Env = n.env
	if stdin != nil {
		cmd.Stdin = bytes.NewReader(stdin)
	}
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

// Flags are how aqt-rig starts Node for a repo: the permission model on, reading only inside
// the repo, and every warning off so that standard error holds only what rig.ts prints.
func Flags(repo string) []string {
	return []string{
		"--permission", "--allow-fs-read=" + filepath.Join(repo, "*"),
		"--disable-warning=ExperimentalWarning", "--no-addons", "--input-type=module", "-",
	}
}

// evaluate runs rig.ts through the loader, which reads standard input.
func (n node) evaluate(ctx context.Context, repo string) ([]byte, error) {
	root := repoURL(repo)
	args := slices.Concat([]string{"exec", n.use, "--", "node"}, Flags(repo), []string{root, root + config.EntryFile})
	helperText, err := Helper(repo)
	if err != nil {
		return nil, err
	}
	quoted, err := json.Marshal(helperText)
	if err != nil {
		return nil, err
	}
	script := slices.Concat([]byte("const HELPER = "), quoted, []byte(";\n"), loader)
	var printed bytes.Buffer
	out, err := n.call(ctx, script, &printed, args...)
	if text := strings.TrimSpace(relative(repo, printed.String())); text != "" && err == nil {
		fmt.Fprintln(n.rt.Stderr, text)
	}
	if err != nil {
		var failed *command.Error
		if errors.As(err, &failed) && failed.Stderr != "" {
			return nil, fmt.Errorf("could not run rig.ts:\n%s", relative(repo, failed.Stderr))
		}
		return nil, fmt.Errorf("could not run rig.ts: %w", err)
	}
	return out, nil
}

// relative shortens file URLs and paths of the repo to slash paths relative to it.
func relative(repo, text string) string {
	text = strings.ReplaceAll(text, repoURL(repo), "")
	return strings.ReplaceAll(text, repo+string(filepath.Separator), "")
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
// absolute path, as import.meta.dirname or a stack trace would give it.
func machinePath(evaluated json.RawMessage, repo, home string) string {
	var value any
	if json.Unmarshal(evaluated, &value) != nil {
		return ""
	}
	var paths []string
	for _, p := range []string{repo, home} {
		if p != "" {
			paths = append(paths, strings.ToLower(filepath.ToSlash(p)))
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

// evaluatedFiles decodes the bytes Node evaluated, and fails when a file on disk no longer has
// them, since a lock file must not pair one version's result with another's hash.
func evaluatedFiles(repo string, files map[string]*string) (map[string][]byte, error) {
	contents := map[string][]byte{}
	for file, encoded := range files {
		disk, err := os.ReadFile(filepath.Join(repo, filepath.FromSlash(file)))
		if err != nil {
			return nil, err
		}
		if encoded == nil {
			contents[file] = disk
			continue
		}
		ran, err := base64.StdEncoding.DecodeString(*encoded)
		if err != nil {
			return nil, fmt.Errorf("read what rig.ts loaded: %w", err)
		}
		if !bytes.Equal(normalize(ran), normalize(disk)) {
			return nil, fmt.Errorf("%s changed while rig.ts ran; build again", file)
		}
		contents[file] = ran
	}
	return contents, nil
}

func normalize(data []byte) []byte {
	return bytes.ReplaceAll(data, []byte("\r\n"), []byte("\n"))
}
