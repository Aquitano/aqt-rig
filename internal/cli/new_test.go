package cli_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Aquitano/aqt-rig/internal/cli"
	"github.com/Aquitano/aqt-rig/internal/config"
	"github.com/Aquitano/aqt-rig/internal/rigts"
)

func skillFoldersOfLin(t *testing.T, dir string) []string {
	t.Helper()
	built, err := rigts.Runtime{Home: t.TempDir()}.Evaluate(t.Context(), dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(config.UsePlan(dir, built))
	skills, err := config.LoadSkills(dir, "lin")
	if err != nil {
		t.Fatalf("skills: %v", err)
	}
	var agents []string
	for _, a := range skills.Agents {
		agents = append(agents, a.Dir)
	}
	return agents
}

func exists(dir, file string) bool {
	_, err := os.Stat(filepath.Join(dir, filepath.FromSlash(file)))
	return err == nil
}

func TestEachAnswerOfNewWritesItsFiles(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name  string
		args  []string
		check func(t *testing.T, dir string)
	}{
		{"no values", nil, func(t *testing.T, dir string) {
			t.Helper()
			if exists(dir, ".env.schema") || strings.Contains(mustRead(t, filepath.Join(dir, "modules", "base.ts")), "env.") {
				t.Errorf("new without --values wrote values:\n%s", mustRead(t, filepath.Join(dir, "modules", "base.ts")))
			}
			if ignore := mustRead(t, filepath.Join(dir, ".gitignore")); !strings.Contains(ignore, ".env.local\n") {
				t.Errorf(".gitignore:\n%s", ignore)
			}
		}},
		{"values", []string{"--values"}, func(t *testing.T, dir string) {
			t.Helper()
			if !strings.Contains(mustRead(t, filepath.Join(dir, ".env.schema")), "\nGIT_EMAIL=you@example.com\n") || !strings.Contains(mustRead(t, filepath.Join(dir, "modules", "base.ts")), "email: env.GIT_EMAIL") {
				t.Errorf("new --values did not declare and read GIT_EMAIL")
			}
		}},
		{"upgrade mise", []string{"--upgrade", "mise"}, func(t *testing.T, dir string) {
			t.Helper()
			rig, err := config.LoadRig(dir)
			if err != nil || !slices.Equal(rig.Upgrade.Managers, []config.Manager{config.Mise}) || rig.Upgrade.Every != config.Weekly {
				t.Errorf("rig.yaml reads %+v, %v:\n%s", rig.Upgrade, err, mustRead(t, filepath.Join(dir, "rig.yaml")))
			}
		}},
		{"agents", []string{"--agents", "opencode,codex"}, func(t *testing.T, dir string) {
			t.Helper()
			want := []string{"~/.agents/skills", "~/.config/opencode/skills"}
			// The skill new installs goes where the example's agents() takes the shared skills from.
			if got := skillFoldersOfLin(t, dir); !slices.Equal(got, want) || !strings.Contains(mustRead(t, filepath.Join(dir, "modules", "agents.ts")), `for: { codex: {}, opencode: {} }, skills: { from: "`+cli.ScaffoldSkills+`" } }`) {
				t.Errorf("agents %v\n%s", got, mustRead(t, filepath.Join(dir, "rig.ts")))
			}
		}},
		{"no agent", []string{"--agents="}, func(t *testing.T, dir string) {
			t.Helper()
			if got := skillFoldersOfLin(t, dir); len(got) > 0 || !strings.Contains(mustRead(t, filepath.Join(dir, "modules", "agents.ts")), "for: {}, skills:") {
				t.Errorf("agents %v", got)
			}
		}},
		{"workflow", []string{"--workflow"}, func(t *testing.T, dir string) {
			t.Helper()
			workflow := mustRead(t, filepath.Join(dir, ".github", "workflows", "aqt-rig.yml"))
			steps := []string{
				"AQT_RIG_REPO: ${{ github.workspace }}", "uses: actions/checkout@3d3c42e5aac5ba805825da76410c181273ba90b1 # v7.0.1",
				"releases/download/v1.2.3", `curl -fsSL "$url/checksums.txt" | grep ' aqt-rig_1.2.3_linux_amd64.tar.gz$' | sha256sum -c -`,
				"run: aqt-rig tools --install-tools auto\n", "run: aqt-rig validate\n",
			}
			at := 0
			for _, step := range steps {
				next := strings.Index(workflow[at:], step)
				if next < 0 {
					t.Fatalf("the workflow has no %q after the steps before it:\n%s", step, workflow)
				}
				at += next
			}
		}},
		{"skill none", []string{"--skill", "none"}, func(t *testing.T, dir string) {
			t.Helper()
			if exists(dir, "common/agents/skills/aqt-rig/SKILL.md") {
				t.Errorf("new --skill none wrote the skill into the repo")
			}
		}},
		{"skill global", []string{"--skill", "global"}, func(t *testing.T, dir string) {
			t.Helper()
			if exists(dir, "common/agents/skills/aqt-rig/SKILL.md") {
				t.Errorf("new --skill global wrote the skill into the repo")
			}
			for _, rel := range []string{".claude/skills/aqt-rig/SKILL.md", ".agents/skills/aqt-rig/SKILL.md"} {
				if !exists(filepath.Dir(dir), rel) {
					t.Errorf("new --skill global did not write ~/%s", rel)
				}
			}
		}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			f := setup(t)
			dir := filepath.Join(f.home, "config")
			f.expect(0, append([]string{"new", dir}, test.args...)...)
			test.check(t, dir)
		})
	}
}

// new writes the agents module as the repo's own copy, recorded as this release's add records it.
func TestNewWritesTheAgentsModuleAsACopyOfThisRelease(t *testing.T) {
	t.Parallel()
	f := setup(t)
	dir := filepath.Join(f.home, "config")
	f.expect(0, "new", dir)
	if agents := mustRead(t, filepath.Join(dir, "modules", "agents.ts")); !strings.Contains(agents, `from "../lib/agents/index.ts"`) {
		t.Errorf("modules/agents.ts:\n%s", agents)
	}
	out := f.expect(0, "module", "outdated", "--repo", dir, "--json")
	if !strings.Contains(out, `"name": "agents"`) || !strings.Contains(out, `"copied": "1.2.3"`) || !strings.Contains(out, `"state": "current"`) {
		t.Errorf("outdated after new:\n%s", out)
	}
}

// new builds the rig.ts it writes for the chosen agents, for every set of agents.
func TestTheRigTSNewWritesBuildsForEveryChoiceOfAgents(t *testing.T) {
	t.Parallel()
	names := []string{"claude", "codex", "opencode"}
	for set := range 1 << len(names) {
		var agents []string
		for i, name := range names {
			if set&(1<<i) != 0 {
				agents = append(agents, name)
			}
		}
		t.Run(strings.Join(append(agents, "none"), "-"), func(t *testing.T) {
			t.Parallel()
			f := setup(t)
			f.expect(0, "new", filepath.Join(f.home, "config"), "--agents="+strings.Join(agents, ","))
		})
	}
}

// A file that appears at the target after new looked survives, also when it is read-only at
// first, which new waits out as it waits out a scanner.
func TestNewNeverMovesOverAFileThatAppearedAtTheTarget(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("only the Windows rename retries, and new checks the target just before it")
	}
	dir := t.TempDir()
	built, theirs := filepath.Join(dir, "built"), filepath.Join(dir, "theirs")
	for file, text := range map[string]string{built: "built\n", theirs: "theirs\n"} {
		if err := os.WriteFile(file, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Chmod(theirs, 0o444); err != nil {
		t.Fatal(err)
	}
	writable := time.AfterFunc(50*time.Millisecond, func() { _ = os.Chmod(theirs, 0o644) })
	defer writable.Stop()

	if err := cli.Rename(built, theirs); err == nil {
		t.Error("the move into place replaced a file that was there")
	}
	if got, err := os.ReadFile(theirs); err != nil || string(got) != "theirs\n" {
		t.Errorf("the file at the target reads %q, %v", got, err)
	}
	if _, err := os.Stat(built); err != nil {
		t.Errorf("what new built is gone: %v", err)
	}
}

// The template's core.fsmonitor stays in the new repo, and no git command new runs while it builds
// asks that monitor, so none can start a daemon in the folder new then renames.
func TestNewKeepsTheCoreFSMonitorOfTheGitTemplateAndNeverAsksIt(t *testing.T) {
	f := setup(t)
	template, hooks := t.TempDir(), t.TempDir()
	monitor, ran := filepath.ToSlash(filepath.Join(hooks, "monitor")), filepath.Join(hooks, "ran")
	f.write(hooks, "monitor", "#!/bin/sh\n: > '"+filepath.ToSlash(ran)+"'\nexit 1\n")
	if err := os.Chmod(monitor, 0o755); err != nil {
		t.Fatal(err)
	}
	f.write(template, "config", "[core]\n\tfsmonitor = "+monitor+"\n")
	gitconfig := filepath.Join(t.TempDir(), "gitconfig")
	f.write(filepath.Dir(gitconfig), "gitconfig", "[user]\n name = t\n email = t@example.test\n[init]\n templateDir = "+filepath.ToSlash(template)+"\n")
	t.Setenv("GIT_CONFIG_GLOBAL", gitconfig)
	dir := filepath.Join(f.home, "config")

	f.expect(0, "new", dir)
	out, err := exec.Command("git", "-C", dir, "config", "--local", "--get", "core.fsmonitor").Output()
	if got := strings.TrimSpace(string(out)); err != nil || got != monitor {
		t.Errorf("the new repo's core.fsmonitor is %q, %v; the template's is %q", got, err, monitor)
	}
	if _, err := os.Stat(ran); err == nil {
		t.Error("a git command new ran while it built asked the template's fsmonitor")
	}
}

// new lists the files of the repo it builds, whatever repository GIT_DIR names.
func TestNewListsItsOwnFilesWhateverRepoTheEnvironmentNames(t *testing.T) {
	f := setup(t)
	other := t.TempDir()
	f.git(other, "init", "-q")
	f.write(other, ".git/info/exclude", ".rig/\n")
	t.Setenv("GIT_DIR", filepath.Join(other, ".git"))
	dir := filepath.Join(f.home, "config")

	f.expect(0, "new", dir)
	if _, err := os.Stat(filepath.Join(dir, ".rig", "aqt-rig.ts")); err != nil {
		t.Errorf("new left out the types, which the other repo's info/exclude hides: %v", err)
	}
}

func TestNewRefusesFlagsThatDoNotGoTogether(t *testing.T) {
	t.Parallel()
	f := setup(t)
	for _, args := range [][]string{
		{"--agents", "cursor"},
		{"--skill", "elsewhere"},
		{"--upgrade", "apt"},
	} {
		dir := filepath.Join(f.home, "config")
		f.expect(2, append([]string{"new", dir}, args...)...)
		if exists(dir, "rig.yaml") {
			t.Errorf("new %v wrote the repo", args)
		}
	}
	f.version = "dev (commit 1a2b3c4d5e6f)"
	f.expect(2, "new", filepath.Join(f.home, "config"), "--workflow")
	if !strings.Contains(f.err.String(), "this build is none") {
		t.Errorf("--workflow from a dev build:\n%s", f.err.String())
	}
	f.expect(0, "new", filepath.Join(f.home, "config"))
	if rig := mustRead(t, filepath.Join(f.home, "config", "rig.yaml")); strings.Contains(rig, "rig:") {
		t.Errorf("a dev build pinned itself:\n%s", rig)
	}
}

// Without a terminal, and at one with --yes, new asks nothing and takes the defaults.
func TestNewAsksNothingWithoutATerminalOrWithYes(t *testing.T) {
	t.Parallel()
	f := setup(t)
	for i, terminal := range []bool{false, true} {
		f.terminal = terminal
		dir := filepath.Join(f.home, "config", string(rune('a'+i)))
		args := []string{"new", dir}
		if terminal {
			args = append(args, "--yes")
		}
		out := f.expect(0, args...)
		if strings.Contains(out, "Shared secrets") || strings.Contains(f.err.String(), "Shared secrets") {
			t.Errorf("new asked:\n%s%s", out, f.err.String())
		}
		rig := mustRead(t, filepath.Join(dir, "rig.yaml"))
		if !strings.Contains(rig, "\nrig: \"1.2.3\"\n") || exists(dir, ".github") {
			t.Errorf("the defaults:\n%s", rig)
		}
		if !exists(dir, "common/agents/skills/.gitkeep") {
			t.Error("the folder of skills has no .gitkeep, so it goes with its last skill")
		}
		if loaded, err := config.LoadRig(dir); err != nil || len(loaded.Upgrade.Managers) > 0 {
			t.Errorf("the default schedules upgrades of %v, %v:\n%s", loaded.Upgrade.Managers, err, rig)
		}
		if !exists(dir, "common/agents/skills/aqt-rig/SKILL.md") || exists(f.home, ".claude/skills/aqt-rig/SKILL.md") {
			t.Errorf("the default skill choice should be local")
		}
	}
}

func TestNewAsksSkillChoiceAtATerminal(t *testing.T) {
	f := setup(t)
	var asked bool
	t.Cleanup(cli.AnswerNewSkillWith("global", &asked))
	f.terminal = true
	dir := filepath.Join(f.home, "config")
	f.expect(0, "new", dir)
	if !asked {
		t.Fatal("new did not open its form at a terminal")
	}
	if exists(dir, "common/agents/skills/aqt-rig/SKILL.md") {
		t.Errorf("global choice should not write local skill")
	}
	if !exists(f.home, ".claude/skills/aqt-rig/SKILL.md") || !exists(f.home, ".agents/skills/aqt-rig/SKILL.md") {
		t.Errorf("global choice did not install user skills")
	}
}

func TestNewWritesTheUpgradeAnswerIntoRigYAML(t *testing.T) {
	f := setup(t)
	t.Cleanup(cli.AnswerNewUpgradeWith("all"))
	f.terminal = true
	dir := filepath.Join(f.home, "config")
	f.expect(0, "new", dir)
	rig, err := config.LoadRig(dir)
	if err != nil || !slices.Equal(rig.Upgrade.Managers, []config.Manager{config.Mise, config.BrewFormulae}) {
		t.Errorf("rig.yaml reads %+v, %v:\n%s", rig.Upgrade, err, mustRead(t, filepath.Join(dir, "rig.yaml")))
	}
}

// The next steps name the repo and the other home in a form PowerShell, or sh off Windows, reads
// back as written: no wildcard, variable or quote in a path changes it.
func TestNewNamesTheRepoAndAnotherHomeInTheNextStepsAsWritten(t *testing.T) {
	t.Parallel()
	f := setup(t)
	other := t.TempDir()
	dir := filepath.Join(f.home, "[x] $a 'b’c")
	out := f.expect(0, "--home", other, "new", dir)
	repo := "'" + f.home + `/[x] $a '\''b’c'`
	if runtime.GOOS == "windows" {
		repo = "'" + f.home + `\[x] $a ''b’’c'`
	}
	flags := " --repo " + repo + " --home " + printed(other)
	setUp := "aqt-rig init" + flags
	if runtime.GOOS == "linux" {
		setUp += " --no-timer"
	}
	for _, want := range []string{"aqt-rig apply --dry-run" + flags + "  ", setUp + "  "} {
		if !strings.Contains(out, want) {
			t.Errorf("the next steps do not say %s:\n%s", want, out)
		}
	}
	if strings.Contains(out, " cd ") || strings.Contains(out, "these commands are for PowerShell") != (runtime.GOOS == "windows") {
		t.Errorf("the next steps:\n%s", out)
	}
}

// A shell with AQT_RIG_HOME set would send the next steps to that home without --home.
func TestNewRepeatsAnOwnHomeFlagWhileAQTRIGHOMEIsSet(t *testing.T) {
	t.Parallel()
	f := setup(t)
	f.env["AQT_RIG_HOME"] = t.TempDir()
	dir := filepath.Join(f.home, "config")
	out := f.expect(0, "--home", f.home, "new", dir)
	flags := " --repo " + printed(dir) + " --home " + printed(f.home)
	if !strings.Contains(out, "aqt-rig apply --dry-run"+flags+"  ") || !strings.Contains(out, "aqt-rig init"+flags+"  ") || !strings.Contains(out, "`aqt-rig"+flags+" module list`") {
		t.Errorf("the next steps or the agent's prompt leave out --home %s:\n%s", f.home, out)
	}
}

// On a machine whose profile the example does not declare, the next steps preview the example's
// default with plan and name it to init, which says whose place it takes.
func TestNewNamesTheDefaultProfileWhenTheExampleLacksTheMachines(t *testing.T) {
	t.Parallel()
	f := setup(t)
	f.write(f.home, ".config/aqt-rig/machine.yaml", "repo: "+filepath.ToSlash(f.repo)+"\nprofile: desk\n")
	dir := filepath.Join(f.home, "config")
	out := f.expect(0, "new", dir)
	profile := map[string]string{"linux": "lin", "darwin": "mac", "windows": "win"}[runtime.GOOS]
	flags := " --repo " + printed(dir)
	for _, want := range []string{"aqt-rig plan " + profile + flags + "  ", "aqt-rig init" + flags + " --profile " + profile + "  ", "with " + profile + " in place of its profile desk"} {
		if !strings.Contains(out, want) {
			t.Errorf("the next steps do not say %s:\n%s", want, out)
		}
	}
}

func TestNewPrintsNoCommandToCopyForAPathWithALineBreak(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("Windows allows no line break in a file name")
	}
	f := setup(t)
	out := f.expect(0, "new", filepath.Join(f.home, "a\nb"))
	if !strings.Contains(out, "a path holds a line break, so type aqt-rig apply --dry-run and then aqt-rig init by hand, with --repo\n") || strings.Contains(out, "--repo '") {
		t.Errorf("new with a line break in the path:\n%s", out)
	}
}
