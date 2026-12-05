package cli_test

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/Aquitano/aqt-rig/internal/cli"
	"github.com/Aquitano/aqt-rig/internal/command"
	"github.com/Aquitano/aqt-rig/internal/secrets"
	"github.com/Aquitano/aqt-rig/internal/skills"
	"github.com/Aquitano/aqt-rig/internal/validate"
)

// exampleRepo is a copy of the example repo, which build has not run in yet.
func exampleRepo(t *testing.T) *fixture {
	t.Helper()
	f := &fixture{t: t, home: t.TempDir(), repo: t.TempDir(), env: map[string]string{"PATH": t.TempDir(), "USER": "tester"}}
	if err := os.CopyFS(f.repo, os.DirFS(filepath.Join("..", "..", "examples", "config-repo"))); err != nil {
		t.Fatal(err)
	}
	return f
}

// A built copy of the example repo with a mistake of each kind in rig.ts, its skills, a module,
// machines.yaml and a template.
func brokenExample(t *testing.T) *fixture {
	t.Helper()
	f := exampleRepo(t)
	f.write(f.repo, "rig.ts", `import { rig } from "./$rig.ts";
import { base } from "./base/rig.ts";

export default rig({
  profiles: {
    lin: { os: "linux", use: [base], vars: { GIT_SIGNING_FORMAT: "ssh" } },
    mac: { os: "Mac", use: [base] },
    win: { os: "windows", use: [] },
  },
  default: { linux: "lin", mac: "mca", windows: "lin" },
  skills: {
    agents: { claude: {}, agents: { exlude: [] } },
    requires: { "pdf-tool": "pdftotext" },
  },
});
`)
	f.write(f.repo, "base/rig.ts", `import { module } from "./$rig.ts";

export const base = module(import.meta, {
  install: [{ name: "git", run: 'echo "install git with your package manager"' }, { name: "tool" }],
  link: { "~/.editorconfig": "editorconfg" },
  generate: { "~/.gitconfig": "gitconfig.template", "~/.npmrc": "npmrc.template" },
  afterLnk: [],
  clean: "~/.config",
});
`)
	f.write(f.repo, "base/gitconfig.template", "[user]\n\tname = {{ user }}\n\temail = {{ GIT_EMAIL }}\n\tformat = {{ GIT_SIGNING_FORMT }}\n")
	f.write(f.repo, "machines.yaml", "m-7f3a: lin\nm 2: lin\nm-91bc: lni\n")
	f.expect(1, "--repo", f.repo, "build")
	return f
}

func TestValidateListsEveryProblem(t *testing.T) {
	f := brokenExample(t)
	if err := os.Remove(filepath.Join(f.repo, ".env.schema")); err != nil {
		t.Fatal(err)
	}
	const base = "base/rig.ts:3: module base/rig.ts#base: "
	want := []string{
		"base/gitconfig.template:3: GIT_EMAIL is not in .env.schema, the built-ins or the vars of profile lin",
		"base/gitconfig.template:4: GIT_SIGNING_FORMT is not in .env.schema, the built-ins or the vars of profile lin; did you mean GIT_SIGNING_FORMAT?",
		base + "clean: expected a list",
		base + "generate: ~/.npmrc: npmrc.template does not exist",
		base + "install: run is missing",
		base + "link: ~/.editorconfig: editorconfg does not exist; did you mean editorconfig?",
		base + "unknown key afterLnk",
		"machines.yaml:2: m 2 is not a machine id: 1 to 64 letters, digits, dots, dashes or underscores",
		"machines.yaml:3: m-91bc: no profile is called lni; did you mean lin?",
		"rig.ts:7: profile mac: os: Mac is none of linux, mac, windows; did you mean mac?",
		"rig.ts:10: default: mac: no profile is called mca; did you mean mac?",
		"rig.ts:10: default: windows: profile lin is for linux",
		"rig.ts:11: skills: agents: agents: unknown key exlude; did you mean exclude?",
		"rig.ts:11: skills: requires: pdf-tool is not a skill in common/agents/skills; did you mean pdf-tools?",
	}
	if code := f.run("--repo", f.repo, "validate"); code != 1 || f.out.String() != strings.Join(want, "\n")+"\n" {
		t.Errorf("exit %d, printed:\n%s\nwant:\n%s\nstderr: %s", code, f.out.String(), strings.Join(want, "\n"), f.err.String())
	}

	if code := f.run("--repo", f.repo, "validate", "--json"); code != 1 {
		t.Errorf("--json: exit %d", code)
	}
	var problems []struct {
		File    string `json:"file"`
		Line    int    `json:"line"`
		Message string `json:"message"`
	}
	if err := json.Unmarshal(f.out.Bytes(), &problems); err != nil || len(problems) != len(want) {
		t.Fatalf("--json printed %d problems, %v:\n%s", len(problems), err, f.out.String())
	}
	if last := problems[len(problems)-1]; last.File != "rig.ts" || last.Line != 11 || last.Message != "skills: requires: pdf-tool is not a skill in common/agents/skills; did you mean pdf-tools?" {
		t.Errorf("--json: last problem %+v", last)
	}
}

func TestValidateReportsAMisspeltKeyInRigYAML(t *testing.T) {
	f := exampleRepo(t)
	f.expect(0, "--repo", f.repo, "build")
	rig, err := os.ReadFile(filepath.Join(f.repo, "rig.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	f.write(f.repo, "rig.yaml", strings.Replace(string(rig), "  branch: main", "  brnch: main", 1))
	if code := f.run("--repo", f.repo, "validate"); code != 1 || !strings.Contains(f.out.String(), "rig.yaml:10: sync: unknown key brnch; did you mean branch?\n") {
		t.Errorf("exit %d, printed:\n%s", code, f.out.String())
	}
}

func TestValidateWithoutVarlockSaysWhatWentUnchecked(t *testing.T) {
	f := brokenExample(t)
	getenv := func(name string) string { return f.env[name] }
	if _, found := command.Find("varlock", strings.Join(command.ToolDirs(f.home, getenv), string(os.PathListSeparator)), getenv); found {
		t.Skip("varlock is in a folder the tool path always holds")
	}
	// mise would otherwise find a Varlock this machine installed.
	miseData := t.TempDir()
	f.configure = func(sys *cli.System) {
		sys.Environ = command.WithEnv(os.Environ(), map[string]string{"MISE_DATA_DIR": miseData})
	}
	f.write(f.repo, "base/gitconfig.template", "[user]\n\temail = {{ GIT_EMAIL }}\n")
	f.run("--repo", f.repo, "validate")
	if strings.Contains(f.out.String(), "GIT_EMAIL") || !strings.Contains(f.err.String(), "varlock is not on the tool path") {
		t.Errorf("printed:\n%s\nstderr: %s", f.out.String(), f.err.String())
	}
	_, downloadable := secrets.Downloads(secrets.HostOS(), runtime.GOARCH)[secrets.Varlock]
	if hinted := strings.Contains(f.err.String(), "aqt-rig init downloads one when it sets up this checkout"); hinted != downloadable {
		t.Errorf("hint shown: %t, Varlock download for this machine: %t; stderr: %s", hinted, downloadable, f.err.String())
	}
}

// The base template is broken but extra overrides its target, and Varlock may be missing.
func TestValidateChecksTheSyntaxOfEveryTemplate(t *testing.T) {
	f := exampleRepo(t)
	f.write(f.repo, "rig.ts", `import { rig } from "./$rig.ts";
import { base } from "./base/rig.ts";
import { extra } from "./extra/rig.ts";

export default rig({ profiles: { lin: { os: "linux", use: [base, extra] } }, default: { linux: "lin" } });
`)
	f.write(f.repo, "extra/rig.ts", `import { module } from "./$rig.ts";

export const extra = module(import.meta, {
  generate: { "~/.gitconfig": "gitconfig.template", "~/.other": "other.template" },
});
`)
	f.write(f.repo, "base/gitconfig.template", "{{ if os == \"mac\" }}\n[user]\n")
	f.write(f.repo, "extra/gitconfig.template", "[user]\n")
	f.write(f.repo, "extra/other.template", "{{ end }}\n")
	f.expect(1, "--repo", f.repo, "build")
	f.run("--repo", f.repo, "validate")
	for _, want := range []string{
		"base/gitconfig.template: template syntax: unclosed if block\n",
		"extra/other.template: template syntax: line 1: end without if\n",
	} {
		if !strings.Contains(f.out.String(), want) {
			t.Errorf("printed:\n%s\nwant it to hold %q", f.out.String(), want)
		}
	}
}

// A key rig.yaml no longer holds does not hide what the lock file built from rig.ts says.
func TestValidateReadsTheLockFileWhenRigYAMLHasAProblem(t *testing.T) {
	f := exampleRepo(t)
	module, err := os.ReadFile(filepath.Join(f.repo, "base", "rig.ts"))
	if err != nil {
		t.Fatal(err)
	}
	f.write(f.repo, "base/rig.ts", strings.Replace(string(module), `"editorconfig" }`, `"editorconfg" }`, 1))
	f.expect(1, "--repo", f.repo, "build")
	rig, err := os.ReadFile(filepath.Join(f.repo, "rig.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	f.write(f.repo, "rig.yaml", string(rig)+"profiles: {}\n")
	want := "base/rig.ts:4: module base/rig.ts#base: link: ~/.editorconfig: editorconfg does not exist; did you mean editorconfig?\n" +
		"rig.yaml:18: profiles: belongs in rig.ts now: write it in rig({ profiles })\n"
	if code := f.run("--repo", f.repo, "validate"); code != 1 || f.out.String() != want {
		t.Errorf("exit %d, printed:\n%s\nwant:\n%s", code, f.out.String(), want)
	}
}

func TestValidateReportsSkillSettingsTheLoaderRejects(t *testing.T) {
	f := exampleRepo(t)
	rig, err := os.ReadFile(filepath.Join(f.repo, "rig.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	f.write(f.repo, "rig.yaml", string(rig)+"skills:\n  source: shared/skills\n")
	entry, err := os.ReadFile(filepath.Join(f.repo, "rig.ts"))
	if err != nil {
		t.Fatal(err)
	}
	f.write(f.repo, "rig.ts", strings.Replace(string(entry), `    agents: { claude: {}, agents: {} },
`, `    agents: {
      claude: { exclude: "review" },
      agents: { dir: "/etc/skills" },
      opencode: { dir: "~/.editorconfig" },
    },
    requires: { "pdf-tools": ["pdftotext"] },
`, 1))
	f.write(f.repo, "shared/skills/pdf-tools/SKILL.md", "# pdf-tools\n")
	f.write(f.repo, "common/agents/skill-profiles.json", `{"claude": {"exclude": []}, "agents": {"exclude": ["pdf-*"]}, "requires": {}}`)
	f.expect(1, "--repo", f.repo, "build")
	want := []string{
		"common/agents/skill-profiles.json: is not read any more; move agents and requires (agents, claude, requires) into skills in rig.ts and remove the file",
		"rig.ts:15: skills: agents: agents: dir: /etc/skills is not in the home folder; write it as ~/...",
		"rig.ts:15: skills: agents: claude: exclude: expected a list",
		"rig.ts:15: skills: agents: opencode: ~/.editorconfig is also linked by profile lin; drop one of them",
		"rig.ts:15: skills: requires: pdf-tools: expected a single value",
		"rig.yaml:19: skills: source: shared/skills is not one of the sync.commit folders (common/agents/skills), where sync looks for skills",
	}
	if code := f.run("--repo", f.repo, "validate"); code != 1 || f.out.String() != strings.Join(want, "\n")+"\n" {
		t.Errorf("exit %d, printed:\n%s\nwant:\n%s\nstderr: %s", code, f.out.String(), strings.Join(want, "\n"), f.err.String())
	}
	f.write(f.repo, "rig.yaml", string(rig))
	f.write(f.repo, "rig.ts", string(entry))
	f.expect(1, "--repo", f.repo, "build")
	if _, err := skills.Load(f.home, f.repo, func(string) string { return "" }); err == nil || !strings.Contains(err.Error(), "skill-profiles.json: is not read any more") {
		t.Errorf("the loader accepts a leftover skill-profiles.json: %v", err)
	}
}

func TestValidatePutsAValueThatBreaksItsTypeOnItsLine(t *testing.T) {
	needVarlock(t)
	f := brokenExample(t)
	f.env = map[string]string{"PATH": os.Getenv("PATH"), "PATHEXT": os.Getenv("PATHEXT"), "USER": "tester"}
	f.write(f.repo, ".env.local", "GIT_EMAIL=not-an-email\n")
	if code := f.run("--repo", f.repo, "validate"); code != 1 || !strings.HasPrefix(f.out.String(), ".env.local:1: GIT_EMAIL: ") {
		t.Errorf("exit %d, printed:\n%s%s", code, f.out.String(), f.err.String())
	}
}

// validate checks rig.ts as it is, so a fix needs no build first.
func TestValidateChecksRigTSWhenTheLockFileIsStale(t *testing.T) {
	f := exampleRepo(t)
	module := mustRead(t, filepath.Join(f.repo, "base", "rig.ts"))
	f.write(f.repo, "base/rig.ts", strings.Replace(module, "install:", "instal:", 1))
	f.expect(1, "--repo", f.repo, "build")
	f.write(f.repo, "base/rig.ts", module)
	if code := f.run("--repo", f.repo, "validate"); code != 0 || !strings.Contains(f.err.String(), "planned from rig.ts as it is") {
		t.Errorf("exit %d, printed:\n%s%s", code, f.out.String(), f.err.String())
	}
	f.write(f.repo, "base/rig.ts", throwing)
	want := "rig.ts: does not build: could not run rig.ts:\nError: not yet at base/rig.ts:1:7\n"
	if code := f.run("--repo", f.repo, "validate"); code != 1 || f.out.String() != want {
		t.Errorf("a rig.ts that throws: exit %d, printed:\n%s%s", code, f.out.String(), f.err.String())
	}
}

// A lock file validate cannot read is a problem like any other, so --json still prints a list.
func TestValidateReportsALockFileItCannotRead(t *testing.T) {
	f := exampleRepo(t)
	if err := os.MkdirAll(filepath.Join(f.repo, ".rig", "rig.lock.yaml"), 0o750); err != nil {
		t.Fatal(err)
	}
	code := f.run("--repo", f.repo, "validate", "--json")
	var problems []validate.Problem
	if err := json.Unmarshal(f.out.Bytes(), &problems); code != 1 || err != nil || len(problems) == 0 ||
		problems[0].File != ".rig/rig.lock.yaml" || !strings.HasPrefix(problems[0].Message, "cannot be read: ") {
		t.Errorf("exit %d, printed:\n%s%s", code, f.out.String(), f.err.String())
	}
}

// build reports what validate finds without tools, so a typo never reaches a push.
func TestBuildReportsTheProblemsOfWhatItBuilt(t *testing.T) {
	f := exampleRepo(t)
	module := mustRead(t, filepath.Join(f.repo, "base", "rig.ts"))
	module = strings.Replace(module, "install:", "instal:", 1)
	f.write(f.repo, "base/rig.ts", strings.Replace(module, `"editorconfig" }`, `"editorconig" }`, 1))
	want := "base/rig.ts:4: module base/rig.ts#base: link: ~/.editorconfig: editorconig does not exist; did you mean editorconfig?\n" +
		"base/rig.ts:4: module base/rig.ts#base: unknown key instal; did you mean install?\n"
	if code := f.run("--repo", f.repo, "build"); code != 1 || !strings.HasSuffix(f.out.String(), want) {
		t.Errorf("exit %d, printed:\n%s\nwant it to end in:\n%s", code, f.out.String(), want)
	}
	if _, err := os.Stat(filepath.Join(f.repo, ".rig", "rig.lock.yaml")); err != nil {
		t.Errorf("the lock file is not written: %v", err)
	}
}

func TestValidatePassesTheExampleRepo(t *testing.T) {
	f := exampleRepo(t)
	f.expect(0, "--repo", f.repo, "build")
	if code := f.run("--repo", f.repo, "validate", "--json"); code != 0 || strings.TrimSpace(f.out.String()) != "[]" {
		t.Errorf("exit %d, printed %s", code, f.out.String())
	}
	if code := f.run("--repo", f.repo, "validate", "extra"); code != 2 {
		t.Errorf("an extra argument: exit %d, want 2", code)
	}
}

func TestANewRepoValidatesWithAMiseShimThatHasNoVersionOfVarlock(t *testing.T) {
	f := setup(t)
	dir := filepath.Join(f.home, "config")
	f.expect(0, "new", dir)
	bin := t.TempDir()
	failingTool(t, bin, "varlock", "", "mise ERROR No version is set for shim: varlock\nmise ERROR Version: 2026.9.18\n")
	gitPath, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	f.env["PATH"] = bin + string(os.PathListSeparator) + filepath.Dir(gitPath)

	f.expect(0, "--repo", dir, "validate")
	if !strings.Contains(f.err.String(), "values   mise has no version of varlock for this repo, so the values and the variables templates use went unchecked; "+shimAdvice("with mise use, globally with -g or in a mise file in the repo")) {
		t.Errorf("stderr:\n%s", f.err.String())
	}
}

func TestANewOnePasswordRepoValidatesWithoutThePinnedVarlock(t *testing.T) {
	f := setup(t)
	dir := filepath.Join(f.home, "config")
	f.expect(0, "new", dir, "--secrets", "1password", "--onepassword-probe", "op://Rig/Test/token")
	gitPath, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	f.env["PATH"] = filepath.Dir(gitPath)
	f.expect(0, "--repo", dir, "validate")
}

// shimAdvice is what aqt-rig advises for a Varlock mise shim without a version: the download
// where aqt-rig has one for this machine, and pinning a version with mise everywhere.
func shimAdvice(where string) string {
	if _, ok := secrets.Downloads(secrets.HostOS(), runtime.GOARCH)[secrets.Varlock]; ok {
		return "aqt-rig init downloads one when it sets up this checkout, or pin a version " + where
	}
	return "pin a version " + where
}
