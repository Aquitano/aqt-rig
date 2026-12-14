package cli_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Aquitano/aqt-rig/internal/cli"
	"github.com/Aquitano/aqt-rig/internal/config"
	"github.com/Aquitano/aqt-rig/internal/rigtest"
	"github.com/Aquitano/aqt-rig/internal/state"
)

func TestTheCurrentFolderWinsOverTheRememberedRepoAndSaysSo(t *testing.T) {
	t.Parallel()
	f := setup(t)
	other := t.TempDir()
	f.write(other, "rig.yaml", "")
	f.write(f.home, ".config/aqt-rig/machine.yaml", "repo: "+filepath.ToSlash(other)+"\nprofile: elsewhere\n")
	f.dir = filepath.Join(f.repo, "base")
	note := "repo     " + f.repo + " from the current folder, not " + other + " that machine.yaml remembers\n"

	if out := f.expect(0, "apply", "--dry-run"); strings.Contains(out, "machine.yaml remembers") || f.err.String() != note {
		t.Errorf("apply --dry-run printed:\n%s\nstderr:\n%s", out, f.err.String())
	}
	f.expect(0, "status", "--json")
	if !json.Valid(f.out.Bytes()) || f.err.String() != note {
		t.Errorf("status --json printed:\n%s\nstderr:\n%s", f.out.String(), f.err.String())
	}

	// The remembered profile elsewhere is for the remembered repo, so any other repo takes its default.
	f.dir = t.TempDir()
	f.expect(0, "--repo", f.repo, "apply", "--dry-run")
	f.env["AQT_RIG_REPO"] = f.repo
	f.expect(0, "apply", "--dry-run")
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
	for _, args := range [][]string{{"apply"}, {"sync"}, {"sync", "--dry-run"}, {"upgrade"}, {"timer", "on"}, {"init", "--no-timer"}} {
		f.expect(3, args...)
		command := args[0]
		if command == "timer" {
			command = "timer on"
		}
		want := "error    " + command + " changes this machine only from a repo you chose, and " + found
		if !strings.HasPrefix(f.err.String(), want) || !strings.Contains(f.err.String(), "--repo "+f.repo) {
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

// A checkout init clones can be told from the remembered one only once it exists, and a machine
// set up again from its URL keeps its profile.
func TestInitWithAURLKeepsTheProfileRememberedForThatCheckout(t *testing.T) {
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
