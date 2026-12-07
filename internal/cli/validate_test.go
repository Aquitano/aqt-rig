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
// its calls, the names it reads and machines.yaml.
func brokenExample(t *testing.T) *fixture {
	t.Helper()
	f := exampleRepo(t)
	f.write(f.repo, "rig.ts", `import { profile, rig } from "aqt-rig";
import { base } from "./base/rig.ts";

export default rig({
  profiles: {
    lin: profile("linux", (m) => base(m)),
    mac: profile("mac", (m) => base(m)),
    win: profile("windows", () => {}),
  },
  default: { linux: "lin", mac: "mca" as "mac", windows: "lin" },
  skills: {
    agents: { claude: {}, agents: { exlude: [] } as {} },
    requires: { "pdf-tool": "pdftotext" } as {},
  },
});
`)
	f.write(f.repo, "base/rig.ts", `import { fmt, vars, type Machine } from "aqt-rig";

export function base(m: Machine) {
  m.link("~/.editorconfig", "base/editorconfg");
  m.text("~/.gitconfig", fmt`+"`"+`[user]\n\temail = ${vars.GIT_EMAIL}\n\tformat = ${(vars as any).GIT_SIGNING_FORMT}\n`+"`"+`);
  m.link("~/.gitconfig", "base/editorconfig");
}
`)
	f.write(f.repo, "machines.yaml", "m-7f3a: lin\nm 2: lin\nm-91bc: lni\n")
	f.expect(1, "--repo", f.repo, "validate")
	return f
}

func TestValidateListsEveryProblem(t *testing.T) {
	f := brokenExample(t)
	if err := os.Remove(filepath.Join(f.repo, ".env.schema")); err != nil {
		t.Fatal(err)
	}
	want := []string{
		"base/rig.ts:4: link ~/.editorconfig: base/editorconfg does not exist; did you mean base/editorconfig?",
		"base/rig.ts:5: GIT_EMAIL is not in .env.schema; profiles lin, mac read it",
		"base/rig.ts:5: GIT_SIGNING_FORMT is not in .env.schema; profiles lin, mac read it",
		"base/rig.ts:6: link ~/.gitconfig: is also a file at base/rig.ts:5; make it a link or a file",
		"machines.yaml:2: m 2 is not a machine id: 1 to 64 letters, digits, dots, dashes or underscores",
		"machines.yaml:3: m-91bc: no profile is called lni; did you mean lin?",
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
	f.expect(0, "--repo", f.repo, "validate")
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
	f.run("--repo", f.repo, "validate")
	if strings.Contains(f.out.String(), "GIT_EMAIL") || !strings.Contains(f.err.String(), "varlock is not on the tool path") {
		t.Errorf("printed:\n%s\nstderr: %s", f.out.String(), f.err.String())
	}
	_, downloadable := secrets.Downloads(secrets.HostOS(), runtime.GOARCH)[secrets.Varlock]
	if hinted := strings.Contains(f.err.String(), "aqt-rig tools downloads one for this checkout"); hinted != downloadable {
		t.Errorf("hint shown: %t, Varlock download for this machine: %t; stderr: %s", hinted, downloadable, f.err.String())
	}
}

// A key rig.yaml no longer holds does not hide what rig.ts builds.
func TestValidateReadsWhatRigTSBuildsWhenRigYAMLHasAProblem(t *testing.T) {
	f := exampleRepo(t)
	module, err := os.ReadFile(filepath.Join(f.repo, "base", "rig.ts"))
	if err != nil {
		t.Fatal(err)
	}
	f.write(f.repo, "base/rig.ts", strings.Replace(string(module), `"base/editorconfig"`, `"base/editorconfg"`, 1))
	f.expect(1, "--repo", f.repo, "validate")
	rig, err := os.ReadFile(filepath.Join(f.repo, "rig.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	f.write(f.repo, "rig.yaml", string(rig)+"profiles: {}\n")
	want := "base/rig.ts:12: link ~/.editorconfig: base/editorconfg does not exist; did you mean base/editorconfig?\n" +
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
	f.write(f.repo, "rig.ts", strings.Replace(string(entry), `  skills: skillsFor(coding),
`, `  skills: {
    agents: {
      claude: { exclude: "review" },
      agents: { dir: "/etc/skills" },
      opencode: { dir: "~/.editorconfig" },
    },
    requires: { "pdf-tools": ["pdftotext"] },
  },
`, 1))
	f.write(f.repo, "shared/skills/pdf-tools/SKILL.md", "# pdf-tools\n")
	f.write(f.repo, "common/agents/skill-profiles.json", `{"claude": {"exclude": []}, "agents": {"exclude": ["pdf-*"]}, "requires": {}}`)
	f.expect(1, "--repo", f.repo, "validate")
	want := []string{
		"common/agents/skill-profiles.json: is not read any more; move agents and requires (agents, claude, requires) into skills in rig.ts and remove the file",
		"rig.ts:29: skills: agents: agents: dir: /etc/skills is not in the home folder; write it as ~/...",
		"rig.ts:29: skills: agents: claude: exclude: expected a list",
		"rig.ts:29: skills: agents: opencode: ~/.editorconfig is also linked by profile lin; drop one of them",
		"rig.ts:29: skills: requires: pdf-tools: expected a single value",
		"rig.yaml:19: skills: source: shared/skills is not one of the sync.commit folders (common/agents/skills), where sync looks for skills",
	}
	if code := f.run("--repo", f.repo, "validate"); code != 1 || f.out.String() != strings.Join(want, "\n")+"\n" {
		t.Errorf("exit %d, printed:\n%s\nwant:\n%s\nstderr: %s", code, f.out.String(), strings.Join(want, "\n"), f.err.String())
	}
	f.write(f.repo, "rig.yaml", string(rig))
	f.write(f.repo, "rig.ts", string(entry))
	f.expect(1, "--repo", f.repo, "validate")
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
func TestValidateChecksRigTSAsItIs(t *testing.T) {
	f := exampleRepo(t)
	module := mustRead(t, filepath.Join(f.repo, "base", "rig.ts"))
	f.write(f.repo, "base/rig.ts", strings.Replace(module, "m.link(", "m.lnk(", 1))
	f.expect(1, "--repo", f.repo, "validate")
	f.write(f.repo, "base/rig.ts", module)
	if code := f.run("--repo", f.repo, "validate"); code != 0 {
		t.Errorf("exit %d, printed:\n%s%s", code, f.out.String(), f.err.String())
	}
	f.write(f.repo, "base/rig.ts", throwing)
	want := "rig.ts: does not build: could not run rig.ts:\nError: not yet at base/rig.ts:1:7\n"
	if code := f.run("--repo", f.repo, "validate"); code != 1 || f.out.String() != want {
		t.Errorf("a rig.ts that throws: exit %d, printed:\n%s%s", code, f.out.String(), f.err.String())
	}
}

// build reports what validate finds without tools, so a typo never reaches a push, and a
// problem between two calls names the lines of both.
func TestBuildNamesBothLinesOfAProblemBetweenTwoCalls(t *testing.T) {
	step := func(name string) string {
		return `m.step("` + name + `", { check: onPath("` + name + `"), run: shell` + "`true`" + ` });`
	}
	for _, test := range []struct {
		name  string
		calls []string
		want  string
	}{
		{"a step name used twice", []string{step("tool"), step("tool")}, "base/rig.ts:5: step tool: is also declared at base/rig.ts:4"},
		{"two steps with one undo", []string{
			"m.step(\"a\", { env: { V: 1 }, check: onPath(\"a\"), run: shell`true`, undo: shell`rm x` });",
			"m.step(\"b\", { env: { V: 1 }, check: onPath(\"b\"), run: shell`true`, undo: shell`rm x` });",
		}, "base/rig.ts:5: step b: has the same undo as step a at base/rig.ts:4, so removing one would undo what the other installed"},
		{"a link target declared twice", []string{`m.when(m.home.is("/a"), () => m.link("~/.a", "base/a"));`, `m.when(m.home.is("/b"), () => m.link("~/.a", "base/a"));`}, "base/rig.ts:5: link ~/.a: is also linked at base/rig.ts:4"},
		{"a target that is a link and a file", []string{`m.link("~/.a", "base/a");`, `m.text("~/.a", "a");`}, "base/rig.ts:5: file ~/.a: is also a link at base/rig.ts:4"},
		{"two parts with different formats", []string{`m.json("~/.a", { a: 1 });`, `m.text("~/.a", "a");`}, "base/rig.ts:5: file ~/.a: is text here and json at base/rig.ts:4"},
		{"two parts that set one leaf", []string{`m.json("~/.a", { a: 1 });`, `m.json("~/.a", { a: 2 });`}, "base/rig.ts:5: file ~/.a: sets a to 2, which base/rig.ts:4 sets to 1"},
		{"a target inside a folder link", []string{`m.link("~/.dir", "base/dir");`, `m.text("~/.dir/a", "a");`}, "base/rig.ts:5: file ~/.dir/a: is inside ~/.dir, which base/rig.ts:4 links into the repo"},
		{"one line that sets a leaf twice", []string{"for (const v of [1, 2]) m.json(\"~/.a\", { a: v });"}, "base/rig.ts:4: file ~/.a: sets a to 2, which base/rig.ts:4 sets to 1"},
		{"a leaf its format cannot hold", []string{`m.ini("~/.npmrc", { registry: ["a"] });`}, "base/rig.ts:4: file ~/.npmrc: registry: INI holds no lists"},
		{"two env names that differ only in case", []string{"m.step(\"q\", { env: { FOO: 1, FOO_BAR: 2, foo: 3 }, check: onPath(\"q\"), run: shell`true` });"}, "base/rig.ts:4: step q: env: FOO and foo differ only in case"},
		{"an env name aqt-rig sets", []string{"m.step(\"q\", { env: { HOME: m.user }, check: onPath(\"q\"), run: shell`true` });"}, "base/rig.ts:4: step q: env: HOME is a variable aqt-rig sets itself"},
	} {
		t.Run(test.name, func(t *testing.T) {
			f := setup(t)
			f.write(f.repo, "base/a", "a\n")
			f.write(f.repo, "base/b", "b\n")
			f.write(f.repo, "base/dir/a", "a\n")
			f.write(f.repo, "base/rig.ts", "import { onPath, shell, type Machine } from \"aqt-rig\";\n\nexport function base(m: Machine) {\n  "+strings.Join(test.calls, "\n  ")+"\n}\n")
			if code := f.run("--repo", f.repo, "validate"); code != 1 || !strings.Contains(f.out.String(), test.want) {
				t.Errorf("exit %d, printed:\n%s%s\nwant it to hold:\n%s", code, f.out.String(), f.err.String(), test.want)
			}
		})
	}
}

// A key that holds a dot is one key, not a path of two.
func TestAKeyWithADotIsNotThePathOfTwoKeys(t *testing.T) {
	f := setup(t)
	f.write(f.repo, "base/rig.ts", "import { type Machine } from \"aqt-rig\";\n\nexport function base(m: Machine) {\n  m.json(\"~/.a\", { \"a.b\": 1 });\n  m.json(\"~/.a\", { a: { b: 2 } });\n}\n")
	if code := f.run("--repo", f.repo, "validate"); code != 0 {
		t.Errorf("exit %d, printed:\n%s%s", code, f.out.String(), f.err.String())
	}
}

func TestValidatePassesTheExampleRepo(t *testing.T) {
	f := exampleRepo(t)
	f.expect(0, "--repo", f.repo, "validate")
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
	failingVarlock(t, bin, "", "mise ERROR No version is set for shim: varlock\nmise ERROR Version: 2026.9.18\n")
	gitPath, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	f.env["PATH"] = bin + string(os.PathListSeparator) + filepath.Dir(gitPath)

	f.expect(0, "--repo", dir, "validate")
	if !strings.Contains(f.err.String(), "values   mise has no version of varlock for this repo, so the values and the names rig.ts reads went unchecked; "+shimAdvice("with mise use, globally with -g or in a mise file in the repo")) {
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
		return "aqt-rig tools downloads one for this checkout, or pin a version " + where
	}
	return "pin a version " + where
}

func TestValidateNamesAMissingScriptOfAStepsCheck(t *testing.T) {
	f := setup(t)
	f.write(f.repo, "base/install.sh", "exit 0\n")
	f.write(f.repo, "base/rig.ts", "import { script, type Machine } from \"aqt-rig\";\n\nexport function base(m: Machine) {\n"+
		"  m.step(\"local\", { check: script(\"base/check.sh\"), run: script(\"base/install.sh\") });\n}\n")
	if code := f.run("--repo", f.repo, "validate"); code != 1 || !strings.Contains(f.out.String(), "base/rig.ts:4: step local: script(): base/check.sh does not exist") {
		t.Errorf("exit %d, printed:\n%s", code, f.out.String())
	}
}

// With a rig.yaml that does not load, validate runs nothing and says so, rather than to run itself.
func TestValidateSaysRigTSDidNotRunForAProblemInRigYAML(t *testing.T) {
	f := exampleRepo(t)
	rig, err := os.ReadFile(filepath.Join(f.repo, "rig.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	f.write(f.repo, "rig.yaml", string(rig)+"syncc: {}\n")
	if code := f.run("--repo", f.repo, "validate"); code != 1 || !strings.Contains(f.out.String(), "rig.ts: not run, since rig.yaml has a problem\n") {
		t.Errorf("exit %d, printed:\n%s", code, f.out.String())
	}
}
