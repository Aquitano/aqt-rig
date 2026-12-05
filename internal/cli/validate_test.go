package cli_test

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Aquitano/aqt-rig/internal/cli"
	"github.com/Aquitano/aqt-rig/internal/command"
	"github.com/Aquitano/aqt-rig/internal/skills"
)

// A copy of the example repo with a mistake of each kind in rig.yaml, its skills block, a folder
// config.yaml and a template.
func brokenExample(t *testing.T) *fixture {
	t.Helper()
	f := &fixture{t: t, home: t.TempDir(), repo: t.TempDir(), env: map[string]string{"PATH": t.TempDir(), "USER": "tester"}}
	if err := os.CopyFS(f.repo, os.DirFS(filepath.Join("..", "..", "examples", "config-repo"))); err != nil {
		t.Fatal(err)
	}
	f.write(f.repo, "rig.yaml", `x-ssh: &ssh {GIT_SIGNING_FORMAT: ssh}
profiles:
  lin: {os: linux, include: [base], vars: *ssh}
  mac: {os: Mac, include: [base]}
  win: {os: windows, include: [bsae]}
default: {linux: lin, mac: mca, windows: lin}
sync:
  brnch: main
skills:
  agents:
    claude: {}
    agents: {exlude: []}
  requires: {pdf-tool: pdftotext}
`)
	f.write(f.repo, "base/config.yaml", `install:
  - name: git
    run: echo "install git with your package manager"
  - name: tool
link:
  ~/.editorconfig: editorconfg
generate:
  ~/.gitconfig: gitconfig.template
  ~/.npmrc: npmrc.template
after-lnk: []
clean: ~/.config
`)
	f.write(f.repo, "base/gitconfig.template", "[user]\n\tname = {{ user }}\n\temail = {{ GIT_EMAIL }}\n\tformat = {{ GIT_SIGNING_FORMT }}\n")
	f.write(f.repo, "machines.yaml", "m-7f3a: lin\nm 2: lin\nm-91bc: lni\n")
	return f
}

func TestValidateListsEveryProblem(t *testing.T) {
	f := brokenExample(t)
	if err := os.Remove(filepath.Join(f.repo, ".env.schema")); err != nil {
		t.Fatal(err)
	}
	f.write(f.repo, "extensions/changelog/index.ts", "console.log(1);\n")
	want := []string{
		"base/config.yaml:4: install: run is missing",
		"base/config.yaml:6: link: ~/.editorconfig: editorconfg does not exist; did you mean editorconfig?",
		"base/config.yaml:9: generate: ~/.npmrc: npmrc.template does not exist",
		"base/config.yaml:10: unknown key after-lnk; did you mean after-link?",
		"base/config.yaml:11: clean: expected a list",
		"base/gitconfig.template:3: GIT_EMAIL is not in .env.schema, the built-ins or the vars of profile lin",
		"base/gitconfig.template:4: GIT_SIGNING_FORMT is not in .env.schema, the built-ins or the vars of profile lin; did you mean GIT_SIGNING_FORMAT?",
		"extensions: extensions run only in a repo whose rig.yaml says config: ts, so aqt-rig ignores this folder",
		"machines.yaml:2: m 2 is not a machine id: 1 to 64 letters, digits, dots, dashes or underscores",
		"machines.yaml:3: m-91bc: no profile is called lni; did you mean lin?",
		"rig.yaml:4: profile mac: os: Mac is none of linux, mac, windows; did you mean mac?",
		"rig.yaml:5: profile win: include: bsae does not exist; did you mean base?",
		"rig.yaml:6: default: mac: no profile is called mca; did you mean mac?",
		"rig.yaml:6: default: windows: profile lin is for linux",
		"rig.yaml:8: sync: unknown key brnch; did you mean branch?",
		"rig.yaml:12: skills: agents: agents: unknown key exlude; did you mean exclude?",
		"rig.yaml:13: skills: requires: pdf-tool is not a skill in common/agents/skills; did you mean pdf-tools?",
	}
	if code := f.run("--repo", f.repo, "validate"); code != 1 || f.out.String() != strings.Join(want, "\n")+"\n" || f.err.Len() > 0 {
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
	if last := problems[len(problems)-1]; last.File != "rig.yaml" || last.Line != 13 || last.Message != "skills: requires: pdf-tool is not a skill in common/agents/skills; did you mean pdf-tools?" {
		t.Errorf("--json: last problem %+v", last)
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
}

// The base template is broken but extra overrides its target, and Varlock may be missing.
func TestValidateChecksTheSyntaxOfEveryTemplate(t *testing.T) {
	f := &fixture{t: t, home: t.TempDir(), repo: t.TempDir(), env: map[string]string{"PATH": t.TempDir(), "USER": "tester"}}
	if err := os.CopyFS(f.repo, os.DirFS(filepath.Join("..", "..", "examples", "config-repo"))); err != nil {
		t.Fatal(err)
	}
	f.write(f.repo, "rig.yaml", "profiles: {lin: {os: linux, include: [base, extra]}}\ndefault: {linux: lin}\n")
	f.write(f.repo, "base/gitconfig.template", "{{ if os == \"mac\" }}\n[user]\n")
	f.write(f.repo, "extra/config.yaml", "generate: {~/.gitconfig: gitconfig.template, ~/.other: other.template}\n")
	f.write(f.repo, "extra/gitconfig.template", "[user]\n")
	f.write(f.repo, "extra/other.template", "{{ end }}\n")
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

func TestValidateReportsSkillSettingsTheLoaderRejects(t *testing.T) {
	f := &fixture{t: t, home: t.TempDir(), repo: t.TempDir(), env: map[string]string{"PATH": t.TempDir(), "USER": "tester"}}
	if err := os.CopyFS(f.repo, os.DirFS(filepath.Join("..", "..", "examples", "config-repo"))); err != nil {
		t.Fatal(err)
	}
	rig, err := os.ReadFile(filepath.Join(f.repo, "rig.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	f.write(f.repo, "rig.yaml", strings.Replace(string(rig), `skills:
  agents:
    claude: {}
    agents: {}
`, `skills:
  source: shared/skills
  agents:
    claude: {exclude: review}
    agents: {dir: /etc/skills}
    opencode: {dir: ~/.editorconfig}
  requires: {pdf-tools: [pdftotext]}
`, 1))
	f.write(f.repo, "shared/skills/pdf-tools/SKILL.md", "# pdf-tools\n")
	f.write(f.repo, "common/agents/skill-profiles.json", `{"claude": {"exclude": []}, "agents": {"exclude": ["pdf-*"]}, "requires": {}}`)
	want := []string{
		"common/agents/skill-profiles.json: is not read any more; move agents and requires (agents, claude, requires) into skills in rig.yaml and remove the file",
		"rig.yaml:11: skills: source: shared/skills is not one of the sync.commit folders (common/agents/skills), where sync looks for skills",
		"rig.yaml:13: skills: agents: claude: exclude: expected a list",
		"rig.yaml:14: skills: agents: agents: dir: /etc/skills is not in the home folder; write it as ~/...",
		"rig.yaml:15: skills: agents: opencode: ~/.editorconfig is also linked by profile lin; drop one of them",
		"rig.yaml:16: skills: requires: pdf-tools: expected a single value",
	}
	if code := f.run("--repo", f.repo, "validate"); code != 1 || f.out.String() != strings.Join(want, "\n")+"\n" {
		t.Errorf("exit %d, printed:\n%s\nwant:\n%s\nstderr: %s", code, f.out.String(), strings.Join(want, "\n"), f.err.String())
	}
	f.write(f.repo, "rig.yaml", string(rig))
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

func TestValidatePassesTheExampleRepo(t *testing.T) {
	f := &fixture{t: t, home: t.TempDir(), env: map[string]string{"PATH": t.TempDir(), "USER": "tester"}}
	example := filepath.Join("..", "..", "examples", "config-repo")
	if code := f.run("--repo", example, "validate", "--json"); code != 0 || strings.TrimSpace(f.out.String()) != "[]" {
		t.Errorf("exit %d, printed %s", code, f.out.String())
	}
	if code := f.run("--repo", example, "validate", "extra"); code != 2 {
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
	if !strings.Contains(f.err.String(), "values   mise has no version of varlock for this repo, so the values and the variables templates use went unchecked; pin one with") {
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
