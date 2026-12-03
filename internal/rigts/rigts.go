// Package rigts turns a repo's rig.ts into rig.lock.yaml. It runs rig.ts with Deno, started
// through mise exec, with no access to the environment, the network, other programs, or files
// other than those rig.ts imports. Nothing else in aqt-rig runs JavaScript: every other command
// reads rig.lock.yaml.
package rigts

import (
	"bytes"
	"context"
	_ "embed"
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

	"github.com/Aquitano/aqt-rig/internal/command"
	"github.com/Aquitano/aqt-rig/internal/config"
)

//go:embed loader.js
var loader []byte

// Timeout bounds each start of the runtime, an install by mise exec included.
const Timeout = 3 * time.Minute

// Runtime starts Deno through mise exec.
type Runtime struct {
	Home   string
	Getenv func(string) string
	// Stderr receives mise's progress, what rig.ts prints, and Deno's errors.
	Stderr io.Writer
	// Ask asks a yes or no question. It is nil without a terminal.
	Ask func(question string) (bool, error)
	// Starting, when set, hears the runtime before it starts.
	Starting func(use string)
}

// ErrNotTypeScript is a repo whose rig.yaml does not say config: ts.
var ErrNotTypeScript = errors.New("rig.yaml does not say config: ts, so there is no rig.ts to build")

// Build writes .rig/aqt-rig.ts and rig.lock.yaml for the repo, and says whether either changed.
func (rt Runtime) Build(ctx context.Context, repo string) (bool, error) {
	rig, err := config.LoadRig(repo)
	if err != nil {
		return false, err
	}
	if rig.Config != config.TypeScript {
		return false, ErrNotTypeScript
	}
	helperChanged, err := WriteHelper(repo)
	if err != nil {
		return false, err
	}
	deno, err := rt.prepare(ctx, rig.Runtime)
	if err != nil {
		return false, err
	}
	if rt.Starting != nil {
		rt.Starting(rig.Runtime.Use)
	}
	files, err := deno.graph(ctx, repo)
	if err != nil {
		return false, err
	}
	if err := deno.check(ctx, repo); err != nil {
		return false, err
	}
	evaluated, err := deno.evaluate(ctx, repo, files)
	if err != nil {
		return false, err
	}
	contents := map[string][]byte{}
	for _, file := range files {
		if contents[file], err = os.ReadFile(filepath.Join(repo, filepath.FromSlash(file))); err != nil {
			return false, err
		}
	}
	lock, err := config.RenderLock(rig.Runtime.Use, contents, evaluated)
	if err != nil {
		return false, err
	}
	lockChanged, err := writeIfChanged(filepath.Join(repo, config.LockFile), lock)
	return helperChanged || lockChanged, err
}

func writeIfChanged(path string, data []byte) (bool, error) {
	if old, err := os.ReadFile(path); err == nil && bytes.Equal(old, data) {
		return false, nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		return false, err
	}
	return true, os.WriteFile(path, data, 0o600)
}

// deno runs one pinned version of Deno through mise exec.
type deno struct {
	rt   Runtime
	mise string
	use  string
	env  []string
}

func (rt Runtime) prepare(ctx context.Context, want config.Runtime) (deno, error) {
	tool, _, _ := strings.Cut(want.Use, "@")
	if tool != "deno" {
		return deno{}, fmt.Errorf("rig.yaml: runtime: use: %s is not supported; aqt-rig runs rig.ts with deno, such as %s", want.Use, config.DefaultRuntime)
	}
	path := command.ToolPath(rt.Home, rt.Getenv)
	mise, ok := command.Find("mise", path, rt.Getenv)
	if !ok {
		return deno{}, errors.New("aqt-rig runs rig.ts with deno through mise, and mise is not on the tool path; install mise from https://mise.jdx.dev")
	}
	d := deno{rt: rt, mise: mise, use: want.Use, env: scrubbed(rt.Getenv, path)}
	install := want.Install
	if install == config.InstallAsk {
		installed, err := d.installed(ctx)
		if err != nil {
			return deno{}, err
		}
		install = config.InstallAuto
		if !installed {
			yes := false
			if rt.Ask != nil {
				if yes, err = rt.Ask(fmt.Sprintf("rig.ts runs with %s, which is not installed. Install it with mise?", want.Use)); err != nil {
					return deno{}, err
				}
			}
			if !yes {
				return deno{}, fmt.Errorf("%s is not installed; run mise install %s, or set runtime: install: auto in rig.yaml", want.Use, want.Use)
			}
		}
	}
	if install == config.InstallNever {
		d.env = append(d.env, "MISE_EXEC_AUTO_INSTALL=false")
	}
	return d, nil
}

// passed are the variables mise and Deno need to start and to find their own folders. rig.ts
// can read none of them, since Deno runs it without access to the environment.
var passed = []string{
	"HOME", "USERPROFILE", "LOCALAPPDATA", "APPDATA", "SYSTEMROOT", "PATHEXT", "TEMP", "TMP", "TMPDIR",
	"XDG_DATA_HOME", "XDG_CACHE_HOME", "XDG_CONFIG_HOME", "XDG_STATE_HOME", "DENO_DIR",
}

func scrubbed(getenv func(string) string, path string) []string {
	env := []string{"PATH=" + path, "NO_COLOR=1", "DENO_NO_UPDATE_CHECK=1", "MISE_QUIET=1"}
	for _, name := range passed {
		if value := getenv(name); value != "" {
			env = append(env, name+"="+value)
		}
	}
	for _, name := range []string{"MISE_DATA_DIR", "MISE_CACHE_DIR", "MISE_CONFIG_DIR", "MISE_STATE_DIR"} {
		if value := getenv(name); value != "" {
			env = append(env, name+"="+value)
		}
	}
	return env
}

func (d deno) installed(ctx context.Context) (bool, error) {
	_, err := d.call(ctx, nil, nil, "where", d.use)
	if command.Exited(err) {
		return false, nil
	}
	return err == nil, err
}

// run starts deno with args through mise exec, from the home folder, so a mise.toml in the
// repo plays no part.
func (d deno) run(ctx context.Context, stdin []byte, stderr io.Writer, args ...string) ([]byte, error) {
	return d.call(ctx, stdin, stderr, slices.Concat([]string{"exec", d.use, "--", "deno"}, args)...)
}

func (d deno) call(ctx context.Context, stdin []byte, stderr io.Writer, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, Timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, d.mise, args...)
	cmd.Dir = d.rt.Home
	cmd.Env = d.env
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

var common = []string{"--no-config", "--no-npm", "--no-remote", "--no-lock", "--quiet"}

// graph lists the files rig.ts imports, itself and .rig/aqt-rig.ts included, as slash paths
// relative to the repo. Anything that is not a TypeScript or JavaScript file inside the repo is
// refused before rig.ts runs.
func (d deno) graph(ctx context.Context, repo string) ([]string, error) {
	out, err := d.run(ctx, nil, nil, slices.Concat([]string{"info", "--json"}, common, []string{repoURL(repo) + config.EntryFile})...)
	if err != nil {
		return nil, d.explain(repo, "list the files rig.ts imports", err)
	}
	var info struct {
		Modules []struct {
			Specifier string `json:"specifier"`
			Kind      string `json:"kind"`
			Error     string `json:"error"`
		} `json:"modules"`
	}
	if err := json.Unmarshal(out, &info); err != nil {
		return nil, fmt.Errorf("read deno info: %w", err)
	}
	root := repoURL(repo)
	var files, refused []string
	for _, m := range info.Modules {
		rel, inside := strings.CutPrefix(m.Specifier, root)
		switch {
		case m.Error != "":
			refused = append(refused, d.relative(repo, m.Error))
		case !inside || m.Kind != "esm":
			refused = append(refused, m.Specifier+" is not a file in the repo; rig.ts may import only files inside the repo")
		case strings.Contains(rel, "/node_modules/") || strings.HasPrefix(rel, "node_modules/"):
			refused = append(refused, rel+" is in node_modules; rig.ts may import no packages")
		default:
			unescaped, err := url.PathUnescape(rel)
			if err != nil {
				return nil, err
			}
			files = append(files, unescaped)
		}
	}
	if len(refused) > 0 {
		return nil, errors.New(strings.Join(refused, "\n"))
	}
	slices.Sort(files)
	return files, nil
}

// check type-checks rig.ts and everything it imports.
func (d deno) check(ctx context.Context, repo string) error {
	_, err := d.run(ctx, nil, nil, slices.Concat([]string{"check"}, common, []string{repoURL(repo) + config.EntryFile})...)
	if err != nil {
		return d.explain(repo, "type-check rig.ts", err)
	}
	return nil
}

// evaluate runs rig.ts through the loader. Deno may read the files the graph listed and nothing
// else: a computed import of another file fails, and so does any use of the environment, the
// network, other programs or writing.
func (d deno) evaluate(ctx context.Context, repo string, files []string) ([]byte, error) {
	allowed := make([]string, len(files))
	urls := make([]string, 0, len(files))
	root := repoURL(repo)
	urls = append(urls, root+config.EntryFile)
	for i, file := range files {
		allowed[i] = filepath.Join(repo, filepath.FromSlash(file))
		if file != config.EntryFile {
			urls = append(urls, root+(&url.URL{Path: file}).EscapedPath())
		}
	}
	args := slices.Concat([]string{"run"}, common, []string{
		"--no-prompt", "--deny-env", "--deny-net", "--deny-run", "--deny-write", "--deny-ffi", "--deny-sys",
		"--allow-read=" + strings.Join(allowed, ","), "-", root,
	}, urls)
	var printed bytes.Buffer
	out, err := d.run(ctx, loader, &printed, args...)
	if text := strings.TrimSpace(d.relative(repo, printed.String())); text != "" && err == nil {
		fmt.Fprintln(d.rt.Stderr, text)
	}
	if err != nil {
		return nil, d.explain(repo, "run rig.ts", err)
	}
	return out, nil
}

// explain turns a failed start of Deno into an error that names files relative to the repo.
func (d deno) explain(repo, what string, err error) error {
	var failed *command.Error
	if errors.As(err, &failed) && failed.Stderr != "" {
		return fmt.Errorf("could not %s:\n%s", what, d.relative(repo, failed.Stderr))
	}
	return fmt.Errorf("could not %s: %w", what, err)
}

// relative shortens Deno's file URLs and paths of the repo to slash paths relative to it.
func (d deno) relative(repo, text string) string {
	text = strings.ReplaceAll(text, repoURL(repo), "")
	return strings.ReplaceAll(text, repo+string(filepath.Separator), "")
}

// repoURL is the file URL of the repo folder, with a slash at the end, as Deno writes it.
func repoURL(repo string) string {
	path := filepath.ToSlash(repo)
	if runtime.GOOS == "windows" {
		path = "/" + path
	}
	return (&url.URL{Scheme: "file", Path: strings.TrimSuffix(path, "/") + "/"}).String()
}
