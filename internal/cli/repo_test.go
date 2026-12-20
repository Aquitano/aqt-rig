package cli_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/Aquitano/aqt-rig/internal/cli"
	"github.com/Aquitano/aqt-rig/internal/config"
	"github.com/Aquitano/aqt-rig/internal/rigtest"
	"github.com/Aquitano/aqt-rig/internal/secrets"
	"github.com/Aquitano/aqt-rig/internal/state"
)

// A repo found from the current folder that machine.yaml does not remember is read without the
// programs it names: Varlock, which runs what .env.schema names, and step checks.
func TestARepoOnlyFoundInTheCurrentFolderRunsNoProgramOfIt(t *testing.T) {
	t.Parallel()
	f := setup(t)
	marker := filepath.Join(t.TempDir(), "ran")
	bin := t.TempDir()
	markingVarlock(t, bin, marker)
	f.env["PATH"] = bin + string(os.PathListSeparator) + f.env["PATH"]
	f.write(f.repo, ".env.schema", "# @defaultSensitive=false\n# ---\nWHO=\n")
	base := &f.config.Modules[slices.IndexFunc(f.config.Modules, func(m rigtest.Module) bool { return m.Dir == "base" })]
	base.Install = append(base.Install, rigtest.Step{Name: "probe", Check: "echo check >> '" + filepath.ToSlash(marker) + "'", Run: "true"})
	f.setFile(rigtest.File{Target: "~/.npmrc", Text: []any{"user=", rigtest.Env("WHO"), "\n"}})
	other := t.TempDir()
	f.write(other, "rig.yaml", "")
	f.write(f.home, ".config/aqt-rig/machine.yaml", "repo: "+filepath.ToSlash(other)+"\nprofile: main\n")
	f.dir = filepath.Join(f.repo, "base")
	note := "repo     " + f.repo + " from the current folder, not " + other + " that machine.yaml remembers, so aqt-rig starts no program it names, such as Varlock or a step check; --repo " + printed(f.repo) + " runs them\n"

	for _, c := range []struct {
		args []string
		code int
		want string
	}{
		{[]string{"apply", "--dry-run"}, 0, "probe: unchecked"},
		{[]string{"status", "--json"}, 0, `"files"`},
		{[]string{"diff"}, 0, "~/.npmrc"},
		{[]string{"why", "~/.npmrc"}, 0, "env.WHO"},
		{[]string{"validate"}, 3, "partial  no problems found in what ran, but aqt-rig only found this repo in the current folder, so Varlock, git and tsc did not run; --repo " + printed(f.repo) + " runs them"},
	} {
		if out := f.expect(c.code, c.args...); !strings.Contains(out, c.want) || !strings.HasPrefix(f.err.String(), note) {
			t.Errorf("%q printed:\n%s\nstderr:\n%s", c.args, out, f.err.String())
		}
	}
	if _, err := os.Stat(marker); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("a program of the repo ran: %v", err)
	}

	f.run("--repo", f.repo, "validate")
	f.expect(0, "--repo", f.repo, "apply", "--dry-run")
	f.env["AQT_RIG_REPO"] = f.repo
	f.expect(0, "apply", "--dry-run")
	if data, _ := os.ReadFile(marker); !strings.Contains(string(data), "varlock") || !strings.Contains(string(data), "check") {
		t.Errorf("with --repo, Varlock and the step check did not both run: %q", data)
	}
}

// git status, git ls-files and git check-ignore start the program core.fsmonitor names, and asking
// a varlock or a tsc for its version starts what a shim's config picks, so in a repo only found
// from the current folder no command runs git or tsc: status and validate leave their checks
// unchecked, env add only edits the schema, and module add, which would rewrite files git ignores,
// refuses.
func TestCommandsRunNoGitVarlockOrTscOfARepoOnlyFound(t *testing.T) {
	t.Parallel()
	f := setup(t)
	marker := filepath.Join(t.TempDir(), "ran")
	bin := t.TempDir()
	markingVarlock(t, bin, marker)
	markingTsc(t, bin, marker)
	f.env["PATH"] = bin + string(os.PathListSeparator) + f.env["PATH"]
	f.write(f.repo, "tsconfig.json", "{}\n")
	f.git(f.repo, "init", "-q")
	f.git(f.repo, "add", "-A")
	f.git(f.repo, "-c", "user.name=t", "-c", "user.email=t@example.test", "commit", "-qm", "config")
	monitor := filepath.Join(bin, "fsmonitor")
	f.write(bin, "fsmonitor", "#!/bin/sh\necho fsmonitor >> '"+filepath.ToSlash(marker)+"'\nexit 1\n")
	if err := os.Chmod(monitor, 0o755); err != nil {
		t.Fatal(err)
	}
	f.git(f.repo, "config", "core.fsmonitor", filepath.ToSlash(monitor))
	f.dir = f.repo

	s := f.status()
	if !strings.HasPrefix(s.Repo.Error, "unchecked") || !strings.HasPrefix(s.Waiting.Error, "unchecked") || s.Repo.Path == "" {
		t.Errorf("status of a repo only found: repo %+v, waiting %+v", s.Repo, s.Waiting)
	}
	// Without .env.schema the value types are whole, so only the repo being found keeps tsc from
	// running.
	if out := f.expect(3, "validate"); !strings.Contains(out, "so Varlock, git and tsc did not run") {
		t.Errorf("validate in a repo only found:\n%s\nstderr:\n%s", out, f.err.String())
	}
	rig := mustRead(t, filepath.Join(f.repo, "rig.yaml"))
	f.write(f.repo, "rig.yaml", rig+"colour: blue\n")
	if out := f.expect(1, "validate"); !strings.Contains(out, "rig.yaml") {
		t.Errorf("validate with a problem in a repo only found:\n%s", out)
	}
	f.write(f.repo, "rig.yaml", rig)
	if out := f.expect(0, "env", "add", "NPM_TOKEN"); !strings.Contains(out, "make sure .gitignore holds .env.local") {
		t.Errorf("env add in a repo only found:\n%s", out)
	}
	if !strings.Contains(mustRead(t, filepath.Join(f.repo, secrets.Schema)), "\nNPM_TOKEN=\n") {
		t.Errorf("env add did not declare NPM_TOKEN")
	}
	f.expect(0, "apply", "--dry-run")
	f.expect(0, "diff")
	f.expect(3, "module", "add", "agents")
	if !strings.Contains(f.err.String(), "module add rewrites imports only in a repo you chose") || !strings.Contains(f.err.String(), "--repo "+printed(f.repo)) {
		t.Errorf("module add in a repo only found printed:\n%s", f.err.String())
	}
	if _, err := os.Stat(filepath.Join(f.repo, "lib", "agents")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("module add in a repo only found wrote lib/agents: %v", err)
	}
	if data, err := os.ReadFile(marker); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("a program of the repo ran: %q", data)
	}

	f.expect(0, "--repo", f.repo, "status")
	f.expect(0, "--repo", f.repo, "env", "add", "GIT_EMAIL")
	f.expect(0, "--repo", f.repo, "module", "add", "agents")
	if data, _ := os.ReadFile(marker); !strings.Contains(string(data), "fsmonitor") || !strings.Contains(string(data), "version") {
		t.Errorf("with --repo, git and Varlock did not both run: %q", data)
	}
}

// Without .env.schema no name is declared, which needs no program to know, so validate reports a
// name rig.ts reads in a repo only found too.
func TestValidateReportsAnUndeclaredValueOfARepoOnlyFound(t *testing.T) {
	t.Parallel()
	f := setup(t)
	f.setFile(rigtest.File{Target: "~/.gitconfig", Text: []any{"email = ", rigtest.Env("GIT_EMAIL"), "\n"}})
	f.dir = f.repo

	var problems []struct{ Message string }
	if err := json.Unmarshal([]byte(f.expect(1, "validate", "--json")), &problems); err != nil {
		t.Fatal(err)
	}
	if len(problems) != 1 || !strings.HasPrefix(problems[0].Message, "GIT_EMAIL is not in .env.schema") {
		t.Errorf("validate --json in a repo only found gave %+v", problems)
	}
}

func TestPartialValidationPreservesEditorTypes(t *testing.T) {
	t.Parallel()
	f := setup(t)
	f.dir = f.repo
	f.write(f.repo, ".env.schema", "WHO=\n")
	files := []string{".rig/aqt-rig.ts", ".rig/varlock-types.ts", ".rig/mapper/package.json", ".rig/mapper/repo.aqt"}
	for _, file := range files {
		f.write(f.repo, file, "// previous types\n")
	}
	f.expect(3, "validate")
	for _, file := range files {
		if got, err := os.ReadFile(filepath.Join(f.repo, file)); err != nil || string(got) != "// previous types\n" {
			t.Errorf("partial validation changed %s: %v", file, err)
		}
	}
}

func TestRepoHintsQuotePathsWithSpaces(t *testing.T) {
	t.Parallel()
	f := setup(t)
	f.dir = filepath.Join(t.TempDir(), "my config")
	f.write(f.dir, "rig.yaml", "{}\n")
	rigtest.Write(t, f.dir, f.config)
	want := "--repo '" + f.dir + "'"
	if out := f.expect(3, "validate"); !strings.Contains(out, want) || !strings.Contains(f.err.String(), want) {
		t.Errorf("validate hint: %s %s", out, f.err.String())
	}
	f.expect(3, "--home", f.home, "apply")
	if !strings.Contains(f.err.String(), want) || strings.Contains(f.err.String(), "aqt-rig init") {
		t.Errorf("apply hint: %s", f.err.String())
	}
}

func TestRepoHintEscapesDirectionalFormatting(t *testing.T) {
	t.Parallel()
	f := setup(t)
	f.dir = filepath.Join(t.TempDir(), "my\u202econfig")
	f.write(f.dir, "rig.yaml", "{}\n")
	f.expect(3, "apply")
	got := f.err.String()
	if strings.Contains(got, "my\u202econfig") || !strings.Contains(got, `my\u202econfig`) || !strings.Contains(got, "--repo <path>") {
		t.Errorf("apply hint: %q", got)
	}
}

// markingVarlock writes a varlock into dir that adds a line to marker each time it runs, answers
// --version and otherwise loads no value.
func markingVarlock(t *testing.T, dir, marker string) {
	t.Helper()
	path, text := filepath.Join(dir, "varlock"), fmt.Sprintf("#!/bin/sh\nif [ \"$1\" = --version ]; then echo version >> '%[1]s'; echo 1.25.0; exit 0; fi\necho varlock >> '%[1]s'\necho '{\"config\":{}}'\n", marker)
	if runtime.GOOS == "windows" {
		path, text = path+".cmd", fmt.Sprintf("@echo off\r\nif \"%%~1\"==\"--version\" (\r\n  echo version>>\"%[1]s\"\r\n  echo 1.25.0\r\n  exit /b 0\r\n)\r\necho varlock>>\"%[1]s\"\r\necho {\"config\":{}}\r\n", marker)
	}
	if err := os.WriteFile(path, []byte(text), 0o755); err != nil {
		t.Fatal(err)
	}
}

// markingTsc writes a tsc into dir that adds a line to marker each time it runs and fails.
func markingTsc(t *testing.T, dir, marker string) {
	t.Helper()
	path, text := filepath.Join(dir, "tsc"), fmt.Sprintf("#!/bin/sh\necho tsc >> '%s'\nexit 1\n", marker)
	if runtime.GOOS == "windows" {
		path, text = path+".cmd", fmt.Sprintf("@echo off\r\necho tsc>>\"%s\"\r\nexit /b 1\r\n", marker)
	}
	if err := os.WriteFile(path, []byte(text), 0o755); err != nil {
		t.Fatal(err)
	}
}

// A command that changes the machine refuses a repo it only found from the current folder, and
// init chooses one while machine.yaml remembers none.
func TestCommandsThatChangeTheMachineRefuseARepoOnlyFoundInTheCurrentFolder(t *testing.T) {
	t.Parallel()
	f := setup(t)
	f.machine = newFakeMachine()
	other := t.TempDir()
	f.write(other, "rig.yaml", "")
	f.write(f.home, ".config/aqt-rig/machine.yaml", "repo: "+filepath.ToSlash(other)+"\n")
	f.dir = f.repo
	found := "found " + f.repo + " from the current folder, not " + other + " that machine.yaml remembers\n"
	for _, args := range [][]string{{"apply"}, {"sync"}, {"sync", "--dry-run"}, {"upgrade"}, {"timer", "on"}, {"tools", "--install-tools=auto"}, {"init", "--no-timer"}} {
		f.expect(3, args...)
		command := args[0]
		if command == "timer" {
			command = "timer on"
		}
		want := "error    " + command + " changes this machine only from a repo you chose, and " + found
		if !strings.HasPrefix(f.err.String(), want) || !strings.Contains(f.err.String(), "--repo "+printed(f.repo)) {
			t.Errorf("%q printed:\n%s", args, f.err.String())
		}
	}
	if _, err := os.Stat(state.Open(f.home).Dir()); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a refused command kept state: %v", err)
	}
	if len(f.machine.ran) > 0 {
		t.Errorf("a refused command ran %q", f.machine.ran)
	}

	if err := os.Remove(config.MachineFile(f.home)); err != nil {
		t.Fatal(err)
	}
	f.expect(0, "init", "--no-timer")
	f.expect(0, "apply")
	if got, err := config.LoadMachine(f.home); err != nil || !config.SameFolder(got.Repo, f.repo) {
		t.Errorf("init in the current folder remembered %+v, %v", got, err)
	}
}

func TestWithoutARepoACommandSaysWhereItLookedAndHowToGoOn(t *testing.T) {
	t.Parallel()
	f := setup(t)
	want := "error    found no config repository: no rig.yaml in " + f.dir + " or a folder above it, and none in " + filepath.Join(f.home, ".dotfiles") + "\n" +
		"         create one with aqt-rig new <dir>, or name one with --repo <dir>\n"
	for _, command := range []string{"validate", "apply"} {
		if f.expect(1, command); f.err.String() != want {
			t.Errorf("%s printed:\n%s", command, f.err.String())
		}
	}
	f.expect(1, "--repo", f.dir, "validate")
	if want := "error    --repo names " + f.dir + ", which has no rig.yaml\n"; f.err.String() != want {
		t.Errorf("--repo without rig.yaml printed:\n%s", f.err.String())
	}
}

func TestNewAndInitWithAURLIgnoreTheCurrentFolder(t *testing.T) {
	t.Parallel()
	f := setup(t)
	f.dir = f.repo
	dotfiles := filepath.Join(f.home, ".dotfiles")
	f.expect(0, "new")
	if !config.HasRig(dotfiles) {
		t.Errorf("new wrote no %s", filepath.Join(dotfiles, "rig.yaml"))
	}

	f = setup(t)
	remote := f.withRemote()
	f.dir = f.repo
	f.expect(0, "init", remote, "--no-timer")
	if got, err := config.LoadMachine(f.home); err != nil || got.Repo != filepath.Join(f.home, ".dotfiles") {
		t.Errorf("init <git-url> remembered %+v, %v", got, err)
	}
}

func TestInitProfileWithoutANameListsTheProfiles(t *testing.T) {
	t.Parallel()
	f := setup(t)
	system, _ := config.CurrentOS()
	f.dir = f.repo
	f.expect(2, "init", "--profile")
	want := fmt.Sprintf("error    --profile needs a name; the profiles in %s are:\n           main  %[2]s\n           work  %[2]s\n", filepath.Join(f.repo, "rig.ts"), system)
	if f.err.String() != want {
		t.Errorf("printed:\n%s\nwant:\n%s", f.err.String(), want)
	}
	f.dir = t.TempDir()
	if f.expect(1, "init", "--profile"); !strings.Contains(f.err.String(), "found no config repository") {
		t.Errorf("without a repo:\n%s", f.err.String())
	}

	other := t.TempDir()
	f.dir = f.repo
	f.expect(2, "init", "--profile", "--home", other)
	if want := "error    --profile needs a name, and got --home, which is another flag\n"; f.err.String() != want {
		t.Errorf("--profile --home printed:\n%s", f.err.String())
	}
	if _, err := os.Stat(config.MachineFile(f.home)); err == nil {
		t.Error("init went on after --profile took another flag as its name")
	}
	if f.expect(1, "init", "--profile=-work", "--no-timer"); !strings.Contains(f.err.String(), "unknown profile -work") {
		t.Errorf("a name given with = that starts with a dash printed:\n%s", f.err.String())
	}
}

func TestInitWithoutADefaultProfileAsksOnlyAtATerminal(t *testing.T) {
	f := setup(t)
	system, _ := config.CurrentOS()
	other := map[config.OS]config.OS{config.Linux: config.Mac, config.Mac: config.Windows, config.Windows: config.Linux}[system]
	f.setProfiles(map[string]rigtest.Profile{
		"main": {OS: system, Use: []string{"base"}},
		"work": {OS: system, Use: []string{"base", "work"}},
		"away": {OS: other, Use: []string{"base"}},
	}, nil)

	f.expect(1, "--repo", f.repo, "init", "--no-timer")
	want := fmt.Sprintf("error    rig.ts: no profile is the default for %s; the profiles are:\n           away  %s\n           main  %[1]s\n           work  %[1]s\n"+
		"         run aqt-rig init --profile <name>, or add %[1]s: <name> under default in rig.ts\n", system, other)
	if f.err.String() != want {
		t.Errorf("without a terminal:\n%s\nwant:\n%s", f.err.String(), want)
	}

	var offered []string
	defer cli.AnswerProfileWith("main", &offered)()
	f.terminal = true
	f.expect(0, "--repo", f.repo, "init", "--no-timer")
	if got, err := config.LoadMachine(f.home); err != nil || got.Profile != "main" || !slices.Equal(offered, []string{"main", "work"}) {
		t.Errorf("at a terminal: offered %v, remembered %+v, %v", offered, got, err)
	}
}

// A machine set up again from its URL keeps its profile.
func TestInitWithAURLKeepsTheRememberedProfile(t *testing.T) {
	t.Parallel()
	f := setup(t)
	remote := f.withRemote()
	dotfiles := filepath.Join(f.home, ".dotfiles")
	if _, err := config.SaveMachine(f.home, config.Machine{Repo: dotfiles, Profile: "work"}); err != nil {
		t.Fatal(err)
	}
	// The fixture's work profile has a step that fails, which is how its run shows.
	f.expect(1, "init", remote, "--no-timer")
	if got, _ := config.LoadMachine(f.home); got.Profile != "work" || !strings.Contains(f.out.String(), "step     broken: failed") {
		t.Errorf("init <git-url> into the remembered checkout chose %q:\n%s", got.Profile, f.out.String())
	}
}

// The profile belongs to the machine, so apply on another clone of the repo keeps it and gives
// back nothing it set up.
func TestApplyOnAnotherCheckoutKeepsTheRememberedProfile(t *testing.T) {
	t.Parallel()
	f := setup(t)
	withLabProfile(f)
	f.expect(0, "--repo", f.repo, "init", "--profile", "lab", "--no-timer")
	other := t.TempDir()
	if err := os.CopyFS(other, os.DirFS(f.repo)); err != nil {
		t.Fatal(err)
	}

	out := f.expect(0, "--repo", other, "apply")
	if _, err := os.Lstat(filepath.Join(f.home, ".labrc")); err != nil || !strings.Contains(out, "profile  lab on") {
		t.Errorf("apply on another checkout, ~/.labrc: %v\n%s", err, out)
	}
}

// A checkout that does not declare the machine's profile changes nothing on the machine: apply
// refuses, names the profile, and says how to give the machine another.
func TestApplyRefusesACheckoutWithoutTheRememberedProfile(t *testing.T) {
	t.Parallel()
	f := setup(t)
	withLabProfile(f)
	f.expect(0, "--repo", f.repo, "init", "--profile", "lab", "--no-timer")
	other := t.TempDir()
	f.write(other, "rig.yaml", "")
	rigtest.Write(t, other, rigtest.Config{Profiles: map[string]rigtest.Profile{"main": f.config.Profiles["main"]}, Default: f.config.Default, Modules: f.config.Modules})

	f.expect(1, "--repo", other, "apply")
	want := fmt.Sprintf("error    rig.ts: no profile is called lab, the profile machine.yaml remembers for this machine; run aqt-rig init --repo %s --profile <name> to give this machine one of these:\n"+
		"           main  %s\n", printed(other), f.config.Profiles["main"].OS)
	if _, err := os.Lstat(filepath.Join(f.home, ".labrc")); err != nil || f.err.String() != want {
		t.Errorf("apply on a checkout without lab, ~/.labrc: %v\n%s%s", err, f.out.String(), f.err.String())
	}
	if _, err := os.Stat(filepath.Join(other, ".rig")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the refused apply wrote .rig/ into the checkout: %v", err)
	}
	if last := f.status("--repo", f.repo).Apply; last.State != "ok" || last.Error != "" {
		t.Errorf("the refused apply replaced the last one: %+v", last)
	}
}

func TestAFolderFlagWithoutAFolderIsWrongUsageAndTouchesNothing(t *testing.T) {
	t.Parallel()
	f := setup(t)
	f.dir = f.repo
	for _, c := range []struct {
		args []string
		want string
	}{
		{[]string{"--home", "", "apply"}, "--home needs a folder"},
		{[]string{"--home=", "apply"}, "--home needs a folder"},
		{[]string{"--repo", "", "apply"}, "--repo needs a folder"},
		{[]string{"apply", "--home"}, "flag needs an argument: --home"},
		{[]string{"apply", "--home=", "--help"}, "--home needs a folder"},
		{[]string{"--repo=", "--version"}, "--repo needs a folder"},
		{[]string{"init", "--repo=", "--repo", f.repo, "--profile"}, "--repo needs a folder"},
		{[]string{"apply", "--repo", "--dry-run", "--repo", f.repo}, "--repo needs a folder, and got --dry-run, which reads as a flag; write ./--dry-run for a folder of that name"},
		{[]string{"apply", "--home", "--dry-run"}, "--home needs a folder, and got --dry-run, which reads as a flag; write ./--dry-run for a folder of that name"},
		{[]string{"apply", "--home", "-h"}, "--home needs a folder, and got -h, which reads as a flag; write ./-h for a folder of that name"},
		{[]string{"apply", "--home", "--version"}, "--home needs a folder, and got --version, which reads as a flag; write ./--version for a folder of that name"},
		{[]string{"apply", "--overwrite", "--", "--home=", "--repo=", "--dry-run"}, "--home needs a folder"},
		{[]string{"apply", "--home", "--"}, "--home needs a folder, and got --, which reads as a flag; write ./-- for a folder of that name"},
	} {
		if f.expect(2, c.args...); f.err.String() != "error    "+c.want+"\n" {
			t.Errorf("%q printed:\n%s", c.args, f.err.String())
		}
	}
	if out := f.expect(0, "apply", "--overwrite", "--home", "--help"); !strings.Contains(out, "Usage:") {
		t.Errorf("--home as the value of --overwrite, then --help, printed:\n%s", out)
	}
	for _, home := range []string{f.home, "--dry-run", "-h", "--version", "--"} {
		if _, err := os.Stat(state.Open(home).Dir()); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("a refused command kept state in %s: %v", home, err)
		}
	}
	if _, err := os.Stat(config.MachineFile(f.home)); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a refused init wrote machine.yaml: %v", err)
	}
}

func TestAQTRigHomeNamesTheHomeUnlessTheHomeFlagDoes(t *testing.T) {
	t.Parallel()
	f := setup(t)
	sandbox, other := t.TempDir(), t.TempDir()
	f.env["AQT_RIG_HOME"] = sandbox
	f.expect(0, "--repo", f.repo, "apply")
	f.expect(0, "--home", other, "--repo", f.repo, "apply")
	for home, want := range map[string]bool{sandbox: true, other: true, f.home: false} {
		if _, err := os.Stat(state.Open(home).Dir()); (err == nil) != want {
			t.Errorf("state in %s: %v, want it there: %v", home, err, want)
		}
	}
	f.env["AQT_RIG_HOME"] = ""
	f.expect(0, "--repo", f.repo, "apply")
	if _, err := os.Stat(state.Open(f.home).Dir()); err != nil {
		t.Errorf("an empty AQT_RIG_HOME did not fall back to the own home: %v", err)
	}
}
