package cli_test

import (
	"bytes"
	"cmp"
	"context"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Aquitano/aqt-rig/internal/cli"
	"github.com/Aquitano/aqt-rig/internal/command"
	"github.com/Aquitano/aqt-rig/internal/config"
	"github.com/Aquitano/aqt-rig/internal/rigtest"
)

type fixture struct {
	t    *testing.T
	home string
	repo string
	// dir is the folder aqt-rig runs in, an empty one unless a test says otherwise.
	dir string
	env map[string]string
	out bytes.Buffer
	err bytes.Buffer
	// machine stands in for the scheduler and the package managers. It is nil unless a test
	// sets it, so no test reaches the real ones.
	machine *fakeMachine
	// executable is where the running aqt-rig is.
	executable string
	// lingerDir stands in for /var/lib/systemd/linger. Without it, nothing says whether
	// lingering is on.
	lingerDir string
	// terminal makes standard input a terminal, and version is the version the run reports.
	terminal bool
	version  string
	// ctx ends a run as an interrupt does. Without it, nothing interrupts a run.
	ctx       context.Context
	configure func(*cli.System)
	// once says why a run cannot be made a second time by the Rust program.
	once string
	// config is what the repo's rig.ts declares.
	config rigtest.Config
}

func setup(t *testing.T) *fixture {
	t.Helper()
	system, err := config.CurrentOS()
	if err != nil {
		t.Fatal(err)
	}
	f := &fixture{t: t, home: t.TempDir(), repo: t.TempDir(), dir: t.TempDir(), env: map[string]string{"PATH": os.Getenv("PATH"), "PATHEXT": os.Getenv("PATHEXT"), "USER": "tester"}, executable: binary}
	f.write(f.repo, "rig.yaml", "")
	f.config = rigtest.Config{
		Profiles: map[string]rigtest.Profile{
			"main": {OS: system, Use: []string{"base"}},
			"work": {OS: system, Use: []string{"base", "work"}},
		},
		Default: map[config.OS]string{system: "main"},
		Modules: []rigtest.Module{
			{Dir: "base", Files: []rigtest.File{
				{Target: "~/.npmrc", Text: []any{"registry=registry.example.test\n"}},
				{Target: "~/.gitconfig", Text: []any{"[user]\n  name = ", rigtest.Fact("user"), "\n"}},
			}},
			{Dir: "work", Install: []rigtest.Step{{Name: "broken", Check: "false", Run: "exit 1"}}},
		},
	}
	rigtest.Write(t, f.repo, f.config)
	return f
}

// npmrcWithToken is ~/.npmrc holding the secret NPM_AUTH_TOKEN.
var npmrcWithToken = rigtest.File{Target: "~/.npmrc", Text: []any{"token=", rigtest.Env("NPM_AUTH_TOKEN"), "\n"}}

// setFile replaces the file of the same target in module base, or adds it, and writes the
// config again.
func (f *fixture) setFile(file rigtest.File) {
	f.t.Helper()
	base := f.config.Modules[slices.IndexFunc(f.config.Modules, func(m rigtest.Module) bool { return m.Dir == "base" })]
	files := slices.Clone(base.Files)
	if at := slices.IndexFunc(files, func(old rigtest.File) bool { return old.Target == file.Target }); at >= 0 {
		files[at] = file
	} else {
		files = append(files, file)
	}
	base.Files = files
	f.setModule(base)
}

// setModule replaces the module of the same folder, or adds it, and writes the config again.
func (f *fixture) setModule(module rigtest.Module) {
	f.t.Helper()
	modules := slices.Clone(f.config.Modules)
	at := slices.IndexFunc(modules, func(m rigtest.Module) bool { return m.Dir == module.Dir })
	if at < 0 {
		modules = append(modules, module)
	} else {
		modules[at] = module
	}
	f.config.Modules = modules
	rigtest.Write(f.t, f.repo, f.config)
}

// setProfiles replaces the profiles and the defaults, and writes the config again.
func (f *fixture) setProfiles(profiles map[string]rigtest.Profile, defaults map[config.OS]string) {
	f.t.Helper()
	f.config.Profiles, f.config.Default = profiles, defaults
	rigtest.Write(f.t, f.repo, f.config)
}

func (f *fixture) write(root, path, text string) {
	f.t.Helper()
	file := filepath.Join(root, filepath.FromSlash(path))
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		f.t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte(text), 0o644); err != nil {
		f.t.Fatal(err)
	}
}

type refuse struct{ t *testing.T }

func (r refuse) ReadLine(context.Context, string) (string, error) {
	r.t.Error("asked a question without a terminal")
	return "", nil
}

func (r refuse) ReadSecret(ctx context.Context, p string) (string, error) { return r.ReadLine(ctx, p) }

func (r refuse) Confirm(ctx context.Context, p string) (bool, error) {
	_, err := r.ReadLine(ctx, p)
	return false, err
}

func (f *fixture) run(args ...string) int {
	f.t.Helper()
	f.out.Reset()
	f.err.Reset()
	sys := cli.System{
		Version: cmp.Or(f.version, "1.2.3"), Terminal: f.terminal, Home: f.home, Dir: f.dir, Hostname: "pc", Stdin: strings.NewReader(""), Stdout: &f.out, Stderr: &f.err,
		Getenv: func(name string) string { return f.env[name] }, Environ: os.Environ(),
		Prompter: refuse{f.t}, Now: time.Now, Executable: f.executable, UID: 501, LingerDir: f.lingerDir, HTTP: &http.Client{},
	}
	if f.machine != nil {
		sys.Runner = func(home string) command.Runner {
			f.machine.home = home
			return f.machine.run
		}
	}
	if f.configure != nil {
		f.configure(&sys)
	}
	ctx := cmp.Or(f.ctx, f.t.Context())
	if rustCLI != "" {
		return f.runBoth(ctx, args, sys)
	}
	return cli.Run(ctx, args, sys)
}

func TestExitCodes(t *testing.T) {
	t.Parallel()
	f := setup(t)
	tests := []struct {
		args []string
		code int
	}{
		{[]string{"--version"}, 0},
		{[]string{"nope"}, 2},
		{[]string{"apply", "--nope"}, 2},
		{[]string{"apply", "extra"}, 2},
		{[]string{"diff", "a", "b"}, 2},
		{[]string{"timer"}, 2},
		{[]string{"timer", "maybe"}, 2},
		{[]string{"init", "a", "b"}, 2},
		{[]string{"--repo", f.repo, "validate", "extra"}, 2},
		{[]string{"--repo", f.repo, "timer", "on"}, 1},
		{[]string{"--repo", f.repo, "upgrade"}, 1},
		{[]string{"--repo", f.repo, "apply", "--overwrite", "nope"}, 2},
		{[]string{"--repo", f.repo, "diff", "nope"}, 2},
		{[]string{"--repo", f.repo, "diff"}, 0},
		{[]string{"--repo", f.repo, "diff", "--exit-code"}, 3},
		{[]string{"--repo", f.repo, "apply", "--dry-run"}, 0},
		{[]string{"--repo", f.repo, "apply", "--dry-run", "--require-values"}, 0},
		{[]string{"--repo", f.repo, "apply"}, 0},
		{[]string{"--repo", f.repo, "diff", "--exit-code"}, 0},
		{[]string{"--repo", filepath.Join(f.repo, "missing"), "apply"}, 1},
	}
	for _, test := range tests {
		if code := f.run(test.args...); code != test.code {
			t.Errorf("aqt-rig %s: exit %d, want %d\n%s%s", strings.Join(test.args, " "), code, test.code, f.out.String(), f.err.String())
		}
	}
	f.run("--version")
	if !strings.Contains(f.out.String(), "1.2.3") {
		t.Errorf("--version printed %q", f.out.String())
	}
}

func TestTheRepoComesFromTheEnvironmentAndTheProfileFromMachineYAML(t *testing.T) {
	t.Parallel()
	f := setup(t)
	f.env["AQT_RIG_REPO"] = f.repo
	f.write(f.home, ".config/aqt-rig/machine.yaml", "repo: "+filepath.ToSlash(f.repo)+"\nprofile: work\n")
	if code := f.run("apply", "--no-color"); code != 1 || !strings.Contains(f.out.String(), "failed   broken") {
		t.Errorf("exit %d; the remembered profile's failing step did not run:\n%s", code, f.out.String())
	}
	if strings.Contains(f.out.String(), "\033[") {
		t.Error("--no-color printed colours")
	}
}

// A real apply runs rig.ts once, so what rig.ts prints shows once.
func TestApplyRunsRigTSOnce(t *testing.T) {
	t.Parallel()
	f := setup(t)
	f.writeIn(f.repo, "rig.ts", "console.log(\"rig.ts ran\");\n"+mustRead(t, filepath.Join(f.repo, "rig.ts")))
	f.expect(0, "--repo", f.repo, "apply")
	if n := strings.Count(f.err.String(), "rig.ts ran"); n != 1 {
		t.Errorf("rig.ts printed %d times:\n%s", n, f.err.String())
	}
}

// needVarlock skips a test without a varlock that runs outside this repo, whose mise.toml pins
// one, except in CI, where it must be there. It runs varlock with the settings aqt-rig gives it.
func needVarlock(t *testing.T) {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "varlock", "--version")
	cmd.Dir = t.TempDir()
	cmd.Env = command.WithEnv(os.Environ(), map[string]string{
		"VARLOCK_TELEMETRY_DISABLED": "true", "DO_NOT_TRACK": "1", "MISE_AUTO_INSTALL": "false", "MISE_NOT_FOUND_AUTO_INSTALL": "false",
	})
	if out, err := cmd.CombinedOutput(); err != nil {
		if os.Getenv("CI") != "" {
			t.Fatalf("varlock does not run: %v\n%s", err, out)
		}
		t.Skipf("varlock does not run outside this repo: %v", err)
	}
}

func TestDiffOfAFileWithASensitiveValueShowsNothingOfIt(t *testing.T) {
	t.Parallel()
	f := setup(t)
	needVarlock(t)
	f.write(f.repo, ".env.schema", "NPM_AUTH_TOKEN=\n")
	f.write(f.repo, ".env.local", "NPM_AUTH_TOKEN=s3cr3t-value\n")
	f.setFile(npmrcWithToken)
	f.write(f.home, ".npmrc", "token=an-old-value\n")
	f.write(f.home, ".gitconfig", "[http]\n  extraHeader = local-only\n")
	f.run("--repo", f.repo, "diff")
	output := f.out.String()
	if strings.Contains(output, "s3cr3t-value") || strings.Contains(output, "an-old-value") {
		t.Errorf("the diff showed a secret:\n%s", output)
	}
	if !strings.Contains(output, "npmrc differs from what the profile wants. It holds sensitive values, so the diff is hidden") {
		t.Errorf("output:\n%s", output)
	}
	if strings.Contains(output, "local-only") || !strings.Contains(output, "--show-content") {
		t.Errorf("a git config may hold credentials added by a tool:\n%s", output)
	}
	if out := f.expect(0, "--repo", f.repo, "diff", "--show-content", "~/.npmrc"); strings.Contains(out, "an-old-value") || !strings.Contains(out, "diff is hidden") {
		t.Errorf("--show-content bypassed the sensitivity mark:\n%s", out)
	}
}

// The owner pointed a link aqt-rig made at a file of their own. diff says, as apply does, that it is
// in the way of the file that takes its place.
func TestDiffSeesALinkTheOwnerPointedElsewhereInTheWay(t *testing.T) {
	t.Parallel()
	f := setup(t)
	link := filepath.Join(f.home, ".tool.conf")
	f.write(f.repo, "base/tool.conf", "x\n")
	f.setModule(rigtest.Module{Dir: "base", Link: rigtest.Paths{{"~/.tool.conf", "tool.conf"}}})
	f.write(f.home, "own.conf", "mine\n")
	f.expect(0, "--repo", f.repo, "apply")
	if err := os.Remove(link); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(f.home, "own.conf"), link); err != nil {
		t.Fatal(err)
	}
	f.setModule(rigtest.Module{Dir: "base", Files: []rigtest.File{{Target: "~/.tool.conf", Text: []any{"new\n"}}}})
	f.run("--repo", f.repo, "diff")
	if out := f.out.String() + f.err.String(); strings.Contains(out, "~/.tool.conf: not generated") || !strings.Contains(out, "in the way") {
		t.Errorf("diff:\n%s", out)
	}
	f.run("--repo", f.repo, "apply")
	if data, err := os.ReadFile(link); err != nil || string(data) != "mine\n" {
		t.Errorf("apply left %q (%v)", data, err)
	}
}

// A file written key by key shows, leaf by leaf, what apply would write and what it keeps, never a
// sensitive value, and nothing of the keys the profile does not set.
func TestDiffShowsAFileWrittenKeyByKeyLeafByLeaf(t *testing.T) {
	t.Parallel()
	f := setup(t)
	needVarlock(t)
	f.write(f.repo, ".env.schema", "NPM_AUTH_TOKEN=\n")
	f.write(f.repo, ".env.local", "NPM_AUTH_TOKEN=s3cr3t-value\n")
	f.setFile(rigtest.File{Target: "~/.app.json", JSON: map[string]any{
		"registry": "https://r.example/", "color": "always", "token": rigtest.Env("NPM_AUTH_TOKEN"),
	}})
	f.write(f.home, ".app.json", `{"color": "never", "token": "an-old-value", "fund": false}`+"\n")
	if code := f.run("--repo", f.repo, "diff", "~/.app.json", "--exit-code"); code != 3 {
		t.Errorf("exit %d, want 3", code)
	}
	output := f.out.String()
	for _, want := range []string{
		`registry: the profile wants "https://r.example/", the file holds nothing; apply writes it`,
		`color: the profile wants "always", the file holds "never"; kept, the file holds its own value`,
		`token: the profile wants a value not shown, the file holds a value not shown; kept`,
		"apply --overwrite '~/.app.json' takes the profile's value for the kept leaves",
	} {
		if !strings.Contains(output, want) {
			t.Errorf("no %q in:\n%s", want, output)
		}
	}
	if strings.Contains(output, "s3cr3t-value") || strings.Contains(output, "an-old-value") || strings.Contains(output, "fund") {
		t.Errorf("the diff showed a secret or a key the profile does not set:\n%s", output)
	}
	f.run("--repo", f.repo, "apply")
	if f.run("--repo", f.repo, "status"); !strings.Contains(f.out.String(), "~/.app.json (differs)") {
		t.Errorf("status does not count a file with kept leaves as one that differs:\n%s", f.out.String())
	}
}

func TestNoQuestionWithoutATerminal(t *testing.T) {
	t.Parallel()
	f := setup(t)
	f.setFile(npmrcWithToken)
	if code := f.run("--repo", f.repo, "apply", "--dry-run"); code != 0 || !strings.Contains(f.out.String(), "~/.npmrc: waits for NPM_AUTH_TOKEN") {
		t.Errorf("dry run: exit %d:\n%s", code, f.out.String())
	}
	if code := f.run("--repo", f.repo, "apply"); code != 0 || !strings.Contains(f.out.String(), "except what waits for values: ~/.npmrc") {
		t.Errorf("exit %d:\n%s", code, f.out.String())
	}
}

func TestRequireValuesExitsWith3WhenAFileWaitsAndNothingFailed(t *testing.T) {
	t.Parallel()
	f := setup(t)
	bin := t.TempDir()
	failingVarlock(t, bin, "", "")
	f.env["PATH"] = bin
	f.write(f.repo, ".env.schema", "NPM_AUTH_TOKEN=\n")
	f.setFile(npmrcWithToken)
	f.expect(0, "--repo", f.repo, "apply", "--dry-run")
	if decided, _ := f.decisions(3, "--repo", f.repo, "apply", "--dry-run", "--require-values"); decided.file(t, "~/.npmrc").Action != "wait" || !slices.Contains(decided.Result.Incomplete, "values-unread") {
		t.Errorf("apply --dry-run --require-values --json: %+v", decided.Result)
	}
	f.expect(3, "--repo", f.repo, "apply", "--require-values")
	f.write(f.home, ".broken.json", "{")
	f.setFile(rigtest.File{Target: "~/.broken.json", JSON: map[string]any{"a": 1}})
	f.expect(1, "--repo", f.repo, "apply", "--dry-run", "--require-values")
}

func TestMatchAppliesOnlyTheModuleForThisMachinesValue(t *testing.T) {
	t.Parallel()
	needVarlock(t)
	f := setup(t)
	f.write(f.repo, ".env.schema", "# @sensitive=false @type=enum(light, dark)\nTHEME=light\n# @optional @sensitive=false\nMODE=\n")
	f.write(f.repo, "base/rig.ts", `import { env, type Machine } from "aqt-rig";
export function base(m: Machine) {
  m.match(env.THEME, {
    light: (m) => m.text("~/.theme", "day"),
    dark: (m) => m.text("~/.theme", "night"),
  });
  m.match(env.MODE.or(""), { "": (m) => m.text("~/.mode", "default") });
}
`)
	for _, theme := range []struct{ value, want string }{{"dark", "night"}, {"light", "day"}} {
		f.write(f.repo, ".env.local", "THEME="+theme.value+"\n")
		f.expect(0, "--repo", f.repo, "apply")
		if got := mustRead(t, filepath.Join(f.home, ".theme")); got != theme.want {
			t.Errorf("THEME=%s gave %q, want %q", theme.value, got, theme.want)
		}
	}
	if got := mustRead(t, filepath.Join(f.home, ".mode")); got != "default" {
		t.Errorf("unset MODE gave %q, want default", got)
	}
}

func TestADryRunNamesTheScriptAndTheInstallerAStepWouldRun(t *testing.T) {
	t.Parallel()
	f := setup(t)
	f.write(f.repo, "base/install.sh", "exit 0\n")
	f.write(f.repo, "base/rig.ts", "import { installer, onPath, script, type Machine } from \"aqt-rig\";\n\nexport function base(m: Machine) {\n"+
		"  m.step(\"local\", { env: { WHO: m.user }, check: onPath(\"no-such-tool-u4\"), run: script(\"base/install.sh\") });\n"+
		"  m.step(\"remote\", { check: onPath(\"no-such-tool-u4\"), run: installer(\"https://example.com/install.sh\") });\n}\n")
	out := f.expect(0, "--repo", f.repo, "apply", "--dry-run")
	for _, want := range []string{"  script(base/install.sh)\n", "  with WHO in its environment", "  installer(https://example.com/install.sh)\n"} {
		if !strings.Contains(out, want) {
			t.Errorf("no %q in:\n%s", want, out)
		}
	}
}

// failingVarlock writes a varlock into dir that prints stdout and stderr and exits 1.
func failingVarlock(t *testing.T, dir, stdout, stderr string) {
	t.Helper()
	out, errOut := filepath.Join(dir, "varlock.out"), filepath.Join(dir, "varlock.err")
	path, text := filepath.Join(dir, "varlock"), fmt.Sprintf("#!/bin/sh\n/bin/cat '%s'\n/bin/cat '%s' >&2\nexit 1\n", out, errOut)
	if runtime.GOOS == "windows" {
		path, text = path+".cmd", fmt.Sprintf("@echo off\r\ntype \"%s\"\r\ntype \"%s\" 1>&2\r\nexit /b 1\r\n", out, errOut)
	}
	for file, content := range map[string]string{out: stdout, errOut: stderr, path: text} {
		if err := os.WriteFile(file, []byte(content), 0o755); err != nil {
			t.Fatal(err)
		}
	}
}

func TestAVarlockWithoutJSONSaysWhyOnlyWhenItNeverRan(t *testing.T) {
	t.Parallel()
	const secret = "npm_sentinel_value"
	tests := []struct {
		name, stdout, stderr, want string
	}{
		{
			"a mise shim without a version", "", "mise ERROR No version is set for shim: varlock\nmise ERROR Version: 2026.9.18\n",
			"varlock could not load .env.schema: mise has no version of varlock for this folder; " + shimAdvice("in a mise file the profile links"),
		},
		{
			"no output", "", "Invalid item NPM_AUTH_TOKEN: " + secret + "\n",
			"varlock could not load .env.schema (exit status 1); the owner can see why with varlock load in the repo, which prints parts of secret values",
		},
		{
			"broken JSON", `{"config": {"NPM_AUTH_TOKEN": "` + secret, "\n  └ " + secret + "\n",
			"varlock could not load .env.schema (exit status 1); the owner can see why with varlock load in the repo, which prints parts of secret values",
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			f := setup(t)
			bin := t.TempDir()
			failingVarlock(t, bin, test.stdout, test.stderr)
			f.env["PATH"] = bin
			f.write(f.repo, ".env.schema", "NPM_AUTH_TOKEN=\n")
			f.setFile(npmrcWithToken)
			f.run("--repo", f.repo, "apply")
			output := f.out.String() + f.err.String()
			if !strings.Contains(output, test.want) || strings.Contains(output, secret) || strings.Contains(output, "Version: 2026") {
				t.Errorf("aqt-rig apply:\n%s", output)
			}
		})
	}
}

func TestAVarlockRootErrorNamesOnlyTheFileItIsAbout(t *testing.T) {
	t.Parallel()
	const secret = "npm_sentinel_value"
	tests := []struct {
		name, root, file, want string
	}{
		{
			"a .env.local that does not parse", `.env.local: Parse error: Expected \"#\" but \"` + secret + `\" found.`, ".env.local",
			"varlock could not read .env.local; the owner can see why with varlock load in the repo, which prints parts of secret values",
		},
		{
			"a loader that fails", `Loader failed: ` + secret, ".env.schema",
			"varlock could not load .env.schema; the owner can see why with varlock load in the repo, which prints parts of secret values",
		},
		{
			"a Windows path", `C:\\repo\\.env.local: ` + secret, ".env.schema",
			"varlock could not load .env.schema; the owner can see why with varlock load in the repo, which prints parts of secret values",
		},
		{
			"a label that is another repo file", `rig.yaml: ` + secret, ".env.schema",
			"varlock could not load .env.schema; the owner can see why with varlock load in the repo, which prints parts of secret values",
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			f := setup(t)
			bin := t.TempDir()
			failingVarlock(t, bin, `{"config": {"NPM_AUTH_TOKEN": {"isSensitive": true}}, "errors": {"root": ["`+test.root+`"]}}`, secret+"\n")
			f.env["PATH"] = bin
			f.write(f.repo, ".env.schema", "NPM_AUTH_TOKEN=\n")
			f.write(f.repo, ".env.local", "NPM_AUTH_TOKEN=\"\""+secret+"\"\"\n")
			f.write(f.repo, "C", "")
			f.setFile(npmrcWithToken)
			for args, want := range map[string]string{"apply": test.want, "validate": test.file + ": " + test.want} {
				f.run("--repo", f.repo, args)
				output := f.out.String() + f.err.String()
				if !strings.Contains(output, want) || strings.Contains(output, secret) {
					t.Errorf("aqt-rig %s:\n%s", args, output)
				}
			}
		})
	}
}

// A target inside a folder link into the repo that someone made by hand, which the config check
// does not know of, is made neither as a link nor as a file inside the repo.
func TestNothingIsMadeInTheRepoThroughAFolderLink(t *testing.T) {
	t.Parallel()
	f := setup(t)
	f.write(f.repo, "base/nvim/init.lua", "init\n")
	f.write(f.repo, "base/other.lua", "other\n")
	if err := os.Symlink(filepath.Join(f.repo, "base", "nvim"), filepath.Join(f.home, "nvim")); err != nil {
		t.Skipf("this machine cannot make links: %v", err)
	}
	f.setModule(rigtest.Module{
		Dir:   "base",
		Link:  rigtest.Paths{{"~/nvim/local.lua", "other.lua"}},
		Files: []rigtest.File{{Target: "~/nvim/gen.conf", Text: []any{"gen\n"}}},
	})
	f.write(f.home, ".config/aqt-rig/machine.yaml", "repo: "+filepath.ToSlash(f.repo)+"\nprofile: main\n")

	out := f.expect(1, "apply")
	if strings.Count(out, "it is in the repo or holds it, so aqt-rig skips it") != 2 || strings.Contains(out, "created: its folder") {
		t.Errorf("apply with targets inside a folder link:\n%s%s", out, f.err.String())
	}
	for _, name := range []string{"local.lua", "gen.conf"} {
		if _, err := os.Lstat(filepath.Join(f.repo, "base", "nvim", name)); !os.IsNotExist(err) {
			t.Errorf("base/nvim/%s was made in the repo: %v", name, err)
		}
	}

	out = f.expect(1, "apply", "--dry-run")
	if strings.Count(out, "it is in the repo or holds it, so aqt-rig skips it") != 2 || strings.Contains(out, "created") {
		t.Errorf("a dry run does not say only that both are skipped:\n%s", out)
	}
}

// A target that is the repo or a folder above it is never offered for replacing, since a yes
// would move the repo aside: rig.ts refuses a target that is not under ~/, and apply stops.
func TestATargetThatHoldsTheRepoIsNeverOfferedForReplacing(t *testing.T) {
	t.Parallel()
	f := setup(t)
	f.write(f.repo, "base/other.lua", "other\n")
	f.setModule(rigtest.Module{
		Dir:   "base",
		Link:  rigtest.Paths{{filepath.ToSlash(f.repo), "other.lua"}},
		Files: []rigtest.File{{Target: filepath.ToSlash(filepath.Dir(f.repo)), Text: []any{"gen\n"}}},
	})
	f.write(f.home, ".config/aqt-rig/machine.yaml", "repo: "+filepath.ToSlash(f.repo)+"\nprofile: main\n")

	out := f.expect(1, "apply", "--dry-run") + f.err.String()
	if !strings.Contains(out, "does not build") || !strings.Contains(out, "takes a path under ~/") || strings.Contains(out, "in the way") {
		t.Errorf("a dry run with targets that hold the repo:\n%s", out)
	}
}

// A file that keeps a value of its own does not match the checkout, and the last line of apply
// says so.
func TestApplyEndsByNamingTheFilesThatKeepValuesOfTheirOwn(t *testing.T) {
	t.Parallel()
	f := setup(t)
	f.setFile(rigtest.File{Target: "~/.npmrc", Format: "ini", JSON: map[string]any{"color": "always"}})
	f.write(f.home, ".npmrc", "color=never\n")
	if code := f.run("--repo", f.repo, "apply"); code != 0 || !strings.Contains(f.out.String(), "this machine matches the checkout, except 1 file that keeps values of its own: ~/.npmrc") {
		t.Errorf("exit %d:\n%s", code, f.out.String())
	}
}

func TestDiffOfAnNpmrcRequiresOptingInEvenWithoutASchema(t *testing.T) {
	t.Parallel()
	f := setup(t)
	f.setFile(rigtest.File{Target: "~/.npmrc", Format: "ini", JSON: map[string]any{"fund": false}})
	f.write(f.home, ".npmrc", "fund=true\n//example.test/:_authToken=local-only\n")
	if out := f.expect(3, "--repo", f.repo, "diff", "~/.npmrc", "--exit-code", "--json"); strings.Contains(out, "local-only") || !strings.Contains(out, `"hidden": true`) {
		t.Errorf("diff of npm credentials:\n%s", out)
	}
	f.expect(2, "--repo", f.repo, "diff", "--show-content")
	f.expect(0, "--repo", f.repo, "diff", "--show-content", filepath.Join(f.home, ".npmrc"))
	if out := f.out.String(); !strings.Contains(out, "-fund=true") || !strings.Contains(out, "+fund=false") {
		t.Errorf("no text diff in:\n%s", out)
	}
}

// Something left in the way keeps the machine from matching the checkout, so the last line of
// apply names it.
func TestApplyDoesNotSayTheMachineMatchesWhileSomethingIsInTheWay(t *testing.T) {
	t.Parallel()
	f := setup(t)
	f.write(f.repo, "base/toolrc", "tool\n")
	f.setModule(rigtest.Module{Dir: "base", Link: rigtest.Paths{{"~/.toolrc", "toolrc"}}})
	f.write(f.home, ".toolrc", "mine\n")
	if out := f.expect(0, "--repo", f.repo, "apply"); !strings.HasSuffix(out, "done     this machine matches the checkout, except what is in the way: ~/.toolrc\n") {
		t.Errorf("apply with a file in the way:\n%s", out)
	}
}

func TestDryRunWithMissingValuesPrintsTheValuesBlockOnce(t *testing.T) {
	t.Parallel()
	for _, terminal := range []bool{false, true} {
		f := setup(t)
		f.terminal = terminal
		bin := t.TempDir()
		fakeVarlock(t, bin, 1, `{"config":{"GIT_EMAIL":{"isSensitive":false},"NPM_AUTH_TOKEN":{"isSensitive":true}},"errors":{"configItems":{"GIT_EMAIL":"Value is required but is currently empty","NPM_AUTH_TOKEN":"Value is required but is currently empty"}}}`)
		f.env["PATH"] = bin
		f.write(f.repo, ".env.schema", "# @required @sensitive=false\nGIT_EMAIL=\nNPM_AUTH_TOKEN=\n")
		f.setFile(rigtest.File{Target: "~/.gitconfig", Text: []any{"email=", rigtest.Env("GIT_EMAIL"), "\n"}})
		f.setFile(npmrcWithToken)
		out := f.expect(0, "--repo", f.repo, "apply", "--dry-run")
		if n := strings.Count(out, "profile  "); n != 1 {
			t.Errorf("terminal=%v: profile printed %d times:\n%s", terminal, n, out)
		}
		for _, line := range []string{"values   GIT_EMAIL is required and has no value", "values   NPM_AUTH_TOKEN is required and has no value"} {
			if n := strings.Count(out, line); n != 1 {
				t.Errorf("terminal=%v: %q printed %d times:\n%s", terminal, line, n, out)
			}
		}
	}
}

func TestUsageErrorsPrintUsageWithExampleAndSuggestClosestCommand(t *testing.T) {
	t.Parallel()
	f := setup(t)
	tests := []struct {
		args []string
		want []string
		drop []string
	}{
		{
			[]string{"aply"},
			[]string{`error    unknown command "aply" for "aqt-rig"; did you mean apply?`, "usage    aqt-rig <command> [flags], for example: aqt-rig status"},
			nil,
		},
		{
			[]string{"nope"},
			[]string{`error    unknown command "nope" for "aqt-rig"`, "usage    aqt-rig <command> [flags], for example: aqt-rig status"},
			[]string{"did you mean"},
		},
		{
			[]string{""},
			[]string{`error    unknown command "" for "aqt-rig"`},
			[]string{"did you mean"},
		},
		{
			[]string{"module", "outdtaed", "--json"},
			[]string{`error    unknown command "outdtaed" for "aqt-rig module"; did you mean outdated?`},
			nil,
		},
		{
			[]string{"skill", "instal", "--json"},
			[]string{`error    unknown command "instal" for "aqt-rig skill"; did you mean install?`},
			nil,
		},
		{
			[]string{"hook", "pre-psh"},
			[]string{`error    unknown command "pre-psh" for "aqt-rig hook"; did you mean pre-push?`},
			nil,
		},
		{
			[]string{"why"},
			[]string{"error    accepts 1 arg(s), received 0", "usage    aqt-rig why <path> [flags], for example: aqt-rig why ~/.gitconfig"},
			nil,
		},
		{
			[]string{"timer"},
			[]string{"error    accepts 1 arg(s), received 0", "usage    aqt-rig timer on|off [flags], for example: aqt-rig timer on"},
			nil,
		},
		{
			[]string{"timer", "maybe"},
			[]string{`error    invalid argument "maybe" for "aqt-rig timer"`, "usage    aqt-rig timer on|off [flags], for example: aqt-rig timer on"},
			nil,
		},
	}
	for _, tc := range tests {
		f.expect(2, tc.args...)
		stderr := f.err.String()
		for _, w := range tc.want {
			if !strings.Contains(stderr, w) {
				t.Errorf("aqt-rig %s: stderr missing %q:\n%s", strings.Join(tc.args, " "), w, stderr)
			}
		}
		for _, d := range tc.drop {
			if strings.Contains(stderr, d) {
				t.Errorf("aqt-rig %s: stderr unexpectedly contained %q:\n%s", strings.Join(tc.args, " "), d, stderr)
			}
		}
	}
}
