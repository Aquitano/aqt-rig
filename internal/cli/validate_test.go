package cli_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Aquitano/aqt-rig/internal/command"
	"github.com/Aquitano/aqt-rig/internal/skills"
)

// A copy of the example repo with a mistake of each kind in rig.yaml, a folder config.yaml, a
// template and skill-profiles.json.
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
	f.write(f.repo, "common/agents/skill-profiles.json", `{
  "claude": {"exclude": []},
  "agents": {"exlude": []},
  "requires": {"pdf-tool": "pdftotext"}
}
`)
	return f
}

func TestValidateListsEveryProblem(t *testing.T) {
	f := brokenExample(t)
	if err := os.Remove(filepath.Join(f.repo, ".env.schema")); err != nil {
		t.Fatal(err)
	}
	want := []string{
		"base/config.yaml:4: install: run is missing",
		"base/config.yaml:6: link: ~/.editorconfig: editorconfg does not exist; did you mean editorconfig?",
		"base/config.yaml:9: generate: ~/.npmrc: npmrc.template does not exist",
		"base/config.yaml:10: unknown key after-lnk; did you mean after-link?",
		"base/config.yaml:11: clean: expected a list",
		"base/gitconfig.template:3: GIT_EMAIL is not in .env.schema, the built-ins or the vars of profile lin",
		"base/gitconfig.template:4: GIT_SIGNING_FORMT is not in .env.schema, the built-ins or the vars of profile lin; did you mean GIT_SIGNING_FORMAT?",
		"common/agents/skill-profiles.json:3: agents: unknown key exlude; did you mean exclude?",
		"common/agents/skill-profiles.json:4: requires: pdf-tool is not a skill in common/agents/skills; did you mean pdf-tools?",
		"rig.yaml:4: profile mac: os: Mac is none of linux, mac, windows; did you mean mac?",
		"rig.yaml:5: profile win: include: bsae does not exist; did you mean base?",
		"rig.yaml:6: default: mac: no profile is called mca; did you mean mac?",
		"rig.yaml:6: default: windows: profile lin is for linux",
		"rig.yaml:8: sync: unknown key brnch; did you mean branch?",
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
	if last := problems[len(problems)-1]; last.File != "rig.yaml" || last.Line != 8 || last.Message != "sync: unknown key brnch; did you mean branch?" {
		t.Errorf("--json: last problem %+v", last)
	}
}

func TestValidateWithoutVarlockSaysWhatWentUnchecked(t *testing.T) {
	f := brokenExample(t)
	getenv := func(name string) string { return f.env[name] }
	if _, found := command.Find("varlock", strings.Join(command.ToolDirs(f.home, getenv), string(os.PathListSeparator)), getenv); found {
		t.Skip("varlock is in a folder the tool path always holds")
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

func TestValidateRejectsSkillProfilesTheLoaderRejects(t *testing.T) {
	f := &fixture{t: t, home: t.TempDir(), repo: t.TempDir(), env: map[string]string{"PATH": t.TempDir(), "USER": "tester"}}
	if err := os.CopyFS(f.repo, os.DirFS(filepath.Join("..", "..", "examples", "config-repo"))); err != nil {
		t.Fatal(err)
	}
	f.write(f.repo, "common/agents/skill-profiles.json", `{
  "claude": {"exclude": "review"},
  "agents": {"exclude": ["review",
    7, null]},
  "requires": {"pdf-tools": 42, "review": null}
}
`)
	want := []string{
		"common/agents/skill-profiles.json:2: claude: exclude: expected a list of strings",
		"common/agents/skill-profiles.json:4: agents: exclude: expected a string",
		"common/agents/skill-profiles.json:5: requires: pdf-tools: expected a string",
	}
	if code := f.run("--repo", f.repo, "validate"); code != 1 || f.out.String() != strings.Join(want, "\n")+"\n" {
		t.Errorf("exit %d, printed:\n%s\nwant:\n%s\nstderr: %s", code, f.out.String(), strings.Join(want, "\n"), f.err.String())
	}
	for _, profiles := range []string{`{"claude": {"exclude": "review"}}`, `{"agents": {"exclude": [7]}}`, `{"requires": {"pdf-tools": 42}}`} {
		f.write(f.repo, "common/agents/skill-profiles.json", profiles)
		if _, err := skills.Load(f.home, f.repo, func(string) string { return "" }); err == nil {
			t.Errorf("the loader accepts %s", profiles)
		}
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
