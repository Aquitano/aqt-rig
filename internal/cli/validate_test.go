package cli_test

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/Aquitano/aqt-rig/internal/cli"
	"github.com/Aquitano/aqt-rig/internal/command"
	"github.com/Aquitano/aqt-rig/internal/secrets"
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

// withoutTypeCheck removes tsconfig.json, so validate checks no types whatever tsc the machine has,
// for a test of the problems validate finds without tsc.
func withoutTypeCheck(f *fixture) {
	f.t.Helper()
	if err := os.Remove(filepath.Join(f.repo, "tsconfig.json")); err != nil {
		f.t.Fatal(err)
	}
}

// A built copy of the example repo with a mistake of each kind in rig.ts, its skills, a module,
// its calls, the names it reads and machines.yaml.
func brokenExample(t *testing.T) *fixture {
	t.Helper()
	f := exampleRepo(t)
	withoutTypeCheck(f)
	f.write(f.repo, "rig.ts", `import { profile, rig } from "aqt-rig";
import { base } from "./base/rig.ts";

export default rig({
  profiles: {
    lin: profile("linux", (m) => base(m)),
    mac: profile("mac", (m) => base(m)),
    win: profile("windows", (m) => {
      m.skills("~/.agents/skills", "common/agents/skills", { exlude: [], requires: { "pdf-tool": "pdftotext" } } as {});
    }),
  },
  default: { linux: "lin", mac: "mca" as "mac", windows: "lin" },
});
`)
	f.write(f.repo, "base/rig.ts", `import { env, fmt, type Machine } from "aqt-rig";

export function base(m: Machine) {
  m.link("~/.editorconfig", "base/editorconfg");
  m.text("~/.gitconfig", fmt`+"`"+`[user]\n\temail = ${env.GIT_EMAIL}\n\tformat = ${(env as any).GIT_SIGNING_FORMT}\n`+"`"+`);
  m.link("~/.gitconfig", "base/editorconfig");
}
`)
	f.write(f.repo, "machines.yaml", "m-7f3a: lin\nm 2: lin\nm-91bc: lni\n")
	f.expect(1, "--repo", f.repo, "validate")
	return f
}

func TestValidateListsEveryProblem(t *testing.T) {
	t.Parallel()
	f := brokenExample(t)
	if err := os.Remove(filepath.Join(f.repo, ".env.schema")); err != nil {
		t.Fatal(err)
	}
	want := []string{
		"base/rig.ts:4: link ~/.editorconfig: base/editorconfg does not exist; did you mean base/editorconfig?",
		"base/rig.ts:5: GIT_EMAIL is not in .env.schema, so Varlock gives it no value; profiles lin, mac read it; help: aqt-rig env add GIT_EMAIL",
		"base/rig.ts:5: GIT_SIGNING_FORMT is not in .env.schema, so Varlock gives it no value; profiles lin, mac read it; help: aqt-rig env add GIT_SIGNING_FORMT",
		"base/rig.ts:6: link ~/.gitconfig: is also a file at base/rig.ts:5; make it a link or a file",
		"machines.yaml:2: m 2 is not a machine id: 1 to 64 letters, digits, dots, dashes or underscores",
		"machines.yaml:3: m-91bc: no profile is called lni; did you mean lin?",
		"rig.ts:4: default: mac: no profile is called mca; did you mean mac?",
		"rig.ts:4: default: windows: profile lin is for linux",
		"rig.ts:9: skills ~/.agents/skills: unknown key exlude; did you mean exclude?",
		"rig.ts:9: skills: requires: pdf-tool is not a skill in common/agents/skills; did you mean pdf-tools?",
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
	if last := problems[len(problems)-1]; last.File != "rig.ts" || last.Line != 9 || last.Message != "skills: requires: pdf-tool is not a skill in common/agents/skills; did you mean pdf-tools?" {
		t.Errorf("--json: last problem %+v", last)
	}
}

func TestValidateReportsAMisspeltKeyInRigYAML(t *testing.T) {
	t.Parallel()
	f := exampleRepo(t)
	f.expect(0, "--repo", f.repo, "validate")
	rig, err := os.ReadFile(filepath.Join(f.repo, "rig.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	f.write(f.repo, "rig.yaml", strings.Replace(string(rig), "  branch: main", "  brnch: main", 1))
	if code := f.run("--repo", f.repo, "validate"); code != 1 || !strings.Contains(f.out.String(), "rig.yaml:6: sync: unknown key brnch; did you mean branch?\n") {
		t.Errorf("exit %d, printed:\n%s", code, f.out.String())
	}
}

func TestValidateWithoutVarlockSaysWhatWentUnchecked(t *testing.T) {
	t.Parallel()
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
	t.Parallel()
	f := exampleRepo(t)
	module, err := os.ReadFile(filepath.Join(f.repo, "modules", "base.ts"))
	if err != nil {
		t.Fatal(err)
	}
	f.write(f.repo, "modules/base.ts", strings.Replace(string(module), `"base/editorconfig"`, `"base/editorconfg"`, 1))
	f.expect(1, "--repo", f.repo, "validate")
	rig, err := os.ReadFile(filepath.Join(f.repo, "rig.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	f.write(f.repo, "rig.yaml", string(rig)+"profiles: {}\n")
	want := "modules/base.ts:10: link ~/.editorconfig: base/editorconfg does not exist; did you mean base/editorconfig?\n" +
		"rig.yaml:13: profiles: belongs in rig.ts now: write it in rig({ profiles })\n"
	if code := f.run("--repo", f.repo, "validate"); code != 1 || f.out.String() != want {
		t.Errorf("exit %d, printed:\n%s\nwant:\n%s", code, f.out.String(), want)
	}
}

func TestValidateReportsSkillSettingsTheLoaderRejects(t *testing.T) {
	t.Parallel()
	f := exampleRepo(t)
	f.write(f.repo, "rig.ts", `import { profile, rig } from "aqt-rig";
import { base } from "./modules/base.ts";
export default rig({ profiles: {
  lin: profile("linux", base, (m) => {
    m.skills("~/.claude/skills", "common/agents/skills", { exclude: "review" } as never);
    m.skills("~/../etc/skills", "common/agents/skills");
    m.skills("~/.editorconfig", "common/agents/skills");
    m.skills("~/.agents/skills", "shared/skills", { requires: { "pdf-tools": ["pdftotext"] } } as never);
  }),
} });
`)
	f.write(f.repo, "shared/skills/pdf-tools/SKILL.md", "# pdf-tools\n")
	want := []string{
		"rig.ts:5: skills ~/.claude/skills: exclude: expected a list",
		"rig.ts:6: skills ~/../etc/skills: is not in the home folder; write it as ~/...",
		"rig.ts:7: skills ~/.editorconfig is also linked by profile lin; drop one of them",
		"rig.ts:8: skills ~/.agents/skills takes its skills from shared/skills, and skills ~/.claude/skills of the m.skills call at rig.ts:5 from common/agents/skills; every m.skills call of a profile takes them from one folder",
		"rig.ts:8: skills ~/.agents/skills: requires: pdf-tools: expected a single value",
	}
	if code := f.run("--repo", f.repo, "validate"); code != 1 || f.out.String() != strings.Join(want, "\n")+"\n" {
		t.Errorf("exit %d, printed:\n%s\nwant:\n%s\nstderr: %s", code, f.out.String(), strings.Join(want, "\n"), f.err.String())
	}
}

func TestValidatePutsAValueThatBreaksItsTypeOnItsLine(t *testing.T) {
	t.Parallel()
	needVarlock(t)
	f := brokenExample(t)
	f.env = map[string]string{"PATH": os.Getenv("PATH"), "PATHEXT": os.Getenv("PATHEXT"), "USER": "tester"}
	f.write(f.repo, ".env.local", "GIT_EMAIL=not-an-email\n")
	if code := f.run("--repo", f.repo, "validate"); code != 1 || !strings.HasPrefix(f.out.String(), ".env.local:1: GIT_EMAIL: ") {
		t.Errorf("exit %d, printed:\n%s%s", code, f.out.String(), f.err.String())
	}
}

func TestValidateJSONGivesTheFileAndLineOfABuildError(t *testing.T) {
	t.Parallel()
	for _, code := range []string{
		"function f(): number { return (null as never).y; }\nf();\n",
		"export const stamp = Date.now();\n",
		"await Promise.resolve(); export const stamp = Date.now();\n",
		"export const broken = ;\n",
		"import './missing.ts';\n",
		"await import('./missing.ts');\n",
		"const file = './missing.ts'; await import(file);\n",
	} {
		f := exampleRepo(t)
		withoutTypeCheck(f)
		f.write(f.repo, "modules/base.ts", "import \"./broken here.ts\";\nexport function base() {}\n")
		f.write(f.repo, "modules/broken here.ts", "export const x = 1;\n"+code)
		var problems []validate.Problem
		if err := json.Unmarshal([]byte(f.expect(1, "--repo", f.repo, "validate", "--json")), &problems); err != nil {
			t.Fatal(err)
		}
		if len(problems) != 1 || problems[0].File != "modules/broken here.ts" || problems[0].Line != 2 {
			t.Errorf("validate --json for %q: %+v", code, problems)
		}
	}
}

func TestValidateLocatesAMissingDependencyInsideADynamicImport(t *testing.T) {
	t.Parallel()
	f := setup(t)
	f.write(f.repo, "rig.ts", "await import('./base/module.ts');\n")
	f.write(f.repo, "base/module.ts", "export const x = 1;\nimport './missing.ts';\n")
	var problems []validate.Problem
	if err := json.Unmarshal([]byte(f.expect(1, "--repo", f.repo, "validate", "--json")), &problems); err != nil {
		t.Fatal(err)
	}
	if len(problems) != 1 || problems[0].File != "base/module.ts" || problems[0].Line != 2 {
		t.Errorf("validate --json: %+v", problems)
	}
}

// validate checks rig.ts as it is, so a fix needs no build first.
func TestValidateChecksRigTSAsItIs(t *testing.T) {
	t.Parallel()
	f := exampleRepo(t)
	withoutTypeCheck(f)
	module := mustRead(t, filepath.Join(f.repo, "modules", "base.ts"))
	f.write(f.repo, "modules/base.ts", strings.Replace(module, "m.link(", "m.lnk(", 1))
	f.expect(1, "--repo", f.repo, "validate")
	f.write(f.repo, "modules/base.ts", module)
	if code := f.run("--repo", f.repo, "validate"); code != 0 {
		t.Errorf("exit %d, printed:\n%s%s", code, f.out.String(), f.err.String())
	}
	f.write(f.repo, "modules/base.ts", throwing)
	want := "modules/base.ts:1: does not build: could not run rig.ts:\nError: not yet at modules/base.ts:1:7\n"
	if code := f.run("--repo", f.repo, "validate"); code != 1 || f.out.String() != want {
		t.Errorf("a rig.ts that throws: exit %d, printed:\n%s%s", code, f.out.String(), f.err.String())
	}
}

// build reports what validate finds without tools, so a typo never reaches a push, and a
// problem between two calls names the lines of both.
func TestBuildNamesBothLinesOfAProblemBetweenTwoCalls(t *testing.T) {
	t.Parallel()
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
			t.Parallel()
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
	t.Parallel()
	f := setup(t)
	f.write(f.repo, "base/rig.ts", "import { type Machine } from \"aqt-rig\";\n\nexport function base(m: Machine) {\n  m.json(\"~/.a\", { \"a.b\": 1 });\n  m.json(\"~/.a\", { a: { b: 2 } });\n}\n")
	if code := f.run("--repo", f.repo, "validate"); code != 0 {
		t.Errorf("exit %d, printed:\n%s%s", code, f.out.String(), f.err.String())
	}
}

func TestValidatePassesTheExampleRepo(t *testing.T) {
	t.Parallel()
	f := exampleRepo(t)
	f.expect(0, "--repo", f.repo, "validate")
	if code := f.run("--repo", f.repo, "validate", "--json"); code != 0 || strings.TrimSpace(f.out.String()) != "[]" {
		t.Errorf("exit %d, printed %s", code, f.out.String())
	}
	if code := f.run("--repo", f.repo, "validate", "extra"); code != 2 {
		t.Errorf("an extra argument: exit %d, want 2", code)
	}
}

// needTypeScript skips a test without AQT_RIG_TEST_TSC=1, with which the tsc aqt-rig pins must be
// on PATH, as this repo's mise.toml pins it.
func needTypeScript(t *testing.T) {
	t.Helper()
	if os.Getenv("AQT_RIG_TEST_TSC") != "1" {
		t.Skip("set AQT_RIG_TEST_TSC=1 to check types with the tsc on PATH")
	}
}

// validate reports each error of tsc on its line with tsc's code, also one that builds.
func TestValidateReportsTypeErrorsWithTheirCode(t *testing.T) {
	t.Parallel()
	needTypeScript(t)
	f := exampleRepo(t)
	f.env["PATH"] = os.Getenv("PATH")
	// Without .env.schema the value types never fall back to text, so tsc runs without Varlock too.
	if err := os.Remove(filepath.Join(f.repo, ".env.schema")); err != nil {
		t.Fatal(err)
	}
	project := mustRead(t, filepath.Join(f.repo, "tsconfig.json"))
	f.write(f.repo, "tsconfig.json", strings.Replace(project, `"compilerOptions": {`, `"compilerOptions": { "noCheck": true, "listFilesOnly": true,`, 1))
	f.write(f.repo, "modules/extra.ts", "import { type Machine } from \"aqt-rig\";\n\nexport function extra(m: Machine) {\n  m.lnk(\"~/.extra\", \"base/editorconfig\");\n}\n")
	if code := f.run("--repo", f.repo, "validate"); code != 1 || !strings.Contains(f.out.String(), "modules/extra.ts:4: TS2551: ") {
		t.Errorf("exit %d, printed:\n%s\nstderr: %s", code, f.out.String(), f.err.String())
	}
}

func TestValidateRefusesTypesFromAnOldLibraryOnlyWhenTscReadsThem(t *testing.T) {
	t.Parallel()
	needTypeScript(t)
	f := setup(t)
	project := mustRead(t, filepath.Join("..", "..", "examples", "config-repo", "tsconfig.json"))
	f.write(f.repo, ".rig/lib/agents/index.ts", "export interface Adapter {}\n")
	f.write(f.repo, "modules/imports.ts", `import type { Adapter } from "aqt-rig/agents";`)
	checkStale := func(repo, library string) {
		t.Helper()
		f.write(f.repo, "tsconfig.json", strings.Replace(project, `"paths": {`, `"explainFiles": true, "paths": { "aqt-rig/*": ["`+library+`/*"],`, 1))
		if out := f.expect(1, "--repo", repo, "validate"); !strings.Contains(out, "tsconfig.json: TypeScript reads .rig/lib/") {
			t.Errorf("validate %s with stale types from %s:\n%s", repo, library, out)
		}
	}
	checkStale(f.repo, "./.rig/lib")
	alias := filepath.Join(filepath.Dir(f.repo), "checkout")
	if err := os.Symlink(f.repo, alias); err != nil {
		t.Logf("cannot link the checkout: %v", err)
	} else {
		checkStale(alias, "./.rig/lib")
		checkStale(f.repo, "../checkout/.rig/lib")
	}
	f.write(f.repo, "lib/agents/index.ts", "export interface Adapter {}\n")
	f.write(f.repo, "modules/imports.ts", `import type { Adapter } from "../lib/agents/index.ts";`)
	f.write(f.repo, "tsconfig.json", project)
	f.expect(0, "--repo", f.repo, "validate")
}

// A composite project with its build info outside the repo checks the same and writes nothing.
func TestValidateChecksACompositeProjectAndWritesNothing(t *testing.T) {
	t.Parallel()
	needTypeScript(t)
	f := exampleRepo(t)
	f.env["PATH"] = os.Getenv("PATH")
	config := strings.Replace(mustRead(t, filepath.Join(f.repo, "tsconfig.json")), `"compilerOptions": {`, `"compilerOptions": { "composite": true, "tsBuildInfoFile": "../escape.tsbuildinfo",`, 1)
	f.write(f.repo, "tsconfig.json", config)
	f.expect(0, "--repo", f.repo, "validate")
	if _, err := os.Stat(filepath.Join(filepath.Dir(f.repo), "escape.tsbuildinfo")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("validate wrote tsc's build info outside the repo: %v", err)
	}
}

// Without the tsc aqt-rig pins, validate says so in one line and passes on the rest.
func TestValidateWithoutTypeScriptSaysTheTypesWentUnchecked(t *testing.T) {
	t.Parallel()
	f, dir := repoWithoutValues(t, t.TempDir())
	skipWithInstalledTypeScript(f)
	f.expect(0, "--repo", dir, "validate")
	if !strings.Contains(f.err.String(), "the types went unchecked, since no tsc "+secrets.TypeScript.Version()) {
		t.Errorf("stderr:\n%s", f.err.String())
	}
	if out := f.expect(3, "--repo", dir, "validate", "--require-types"); !strings.Contains(out, "the required TypeScript check did not run") {
		t.Errorf("missing partial check: %s", out)
	}
}

func TestRequireTypesReportsASkippedCheckAndKeepsConfigErrors(t *testing.T) {
	t.Parallel()
	f := exampleRepo(t)
	withoutTypeCheck(f)
	if out := f.expect(3, "--repo", f.repo, "validate", "--require-types", "--json"); strings.TrimSpace(out) != "[]" || !strings.Contains(f.err.String(), "no tsconfig.json") {
		t.Errorf("skipped check: %s\n%s", out, f.err.String())
	}
	f.write(f.repo, "rig.ts", "throw new Error('broken');\n")
	f.expect(1, "--repo", f.repo, "validate", "--require-types")
}

// Value types that fell back to text would fail valid values, so validate checks no types then.
func TestValidateChecksNoTypesWhenTheValueTypesFellBack(t *testing.T) {
	t.Parallel()
	f := exampleRepo(t)
	f.write(f.repo, "tsconfig.json", "{}\n")
	skipWithInstalledVarlock(f)
	f.expect(0, "--repo", f.repo, "validate")
	if !strings.Contains(f.err.String(), "the types went unchecked, since the value types fell back to text") {
		t.Errorf("stderr:\n%s", f.err.String())
	}
	f.expect(3, "--repo", f.repo, "validate", "--require-types")
}

// A tsc that runs and fails without an error of the config fails validate, so CI never passes a
// check that did not happen.
func TestValidateFailsWhenTscFailsWithoutAnError(t *testing.T) {
	t.Parallel()
	bin := t.TempDir()
	f, dir := repoWithoutValues(t, bin)
	path, text := filepath.Join(bin, "tsc"), "#!/bin/sh\nif [ \"$1\" = --version ]; then echo 'Version "+secrets.TypeScript.Version()+"'; exit 0; fi\necho 'out of memory' >&2\nexit 3\n"
	if runtime.GOOS == "windows" {
		path, text = path+".cmd", "@echo off\r\nif \"%1\"==\"--version\" (\r\necho Version "+secrets.TypeScript.Version()+"\r\nexit /b 0\r\n)\r\necho out of memory 1>&2\r\nexit /b 3\r\n"
	}
	if err := os.WriteFile(path, []byte(text), 0o755); err != nil {
		t.Fatal(err)
	}
	if out := f.expect(1, "--repo", dir, "validate"); !strings.Contains(out, "tsconfig.json: the types could not be checked: tsc failed: out of memory") {
		t.Errorf("printed:\n%s\nstderr: %s", out, f.err.String())
	}
}

// repoWithoutValues is a repo that reads no values and has tsconfig.json, with git and what bin
// holds on the tool path.
func repoWithoutValues(t *testing.T, bin string) (*fixture, string) {
	t.Helper()
	f := setup(t)
	f.write(f.repo, "tsconfig.json", "{}\n")
	gitPath, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	f.env["PATH"] = bin + string(os.PathListSeparator) + filepath.Dir(gitPath)
	return f, f.repo
}

func TestANewRepoValidatesWithAMiseShimThatHasNoVersionOfVarlock(t *testing.T) {
	t.Parallel()
	f := setup(t)
	dir := filepath.Join(f.home, "config")
	f.expect(0, "new", dir, "--values")
	bin := t.TempDir()
	failingVarlock(t, bin, "", "mise ERROR No version is set for shim: varlock\nmise ERROR Version: 2026.9.18\n")
	gitPath, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	f.env["PATH"] = bin + string(os.PathListSeparator) + filepath.Dir(gitPath)

	f.expect(0, "--repo", dir, "validate")
	if !strings.Contains(f.err.String(), "values   mise has no version of varlock for this repo, so the values and the names rig.ts reads went unchecked; "+shimAdvice("with mise use, globally with -g or in a mise file in the repo")+"\n") {
		t.Errorf("stderr:\n%s", f.err.String())
	}
	if !strings.Contains(f.err.String(), "the mapper needs Varlock") {
		t.Errorf("expected a partial type check:\n%s", f.err.String())
	}
	f.expect(3, "--repo", dir, "validate", "--require-types")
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
	t.Parallel()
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
	t.Parallel()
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

func TestValidateChecksTheCurrentDataAndItsLiteralTypes(t *testing.T) {
	t.Parallel()
	needTypeScript(t)
	f := exampleRepo(t)
	f.env["PATH"] = os.Getenv("PATH")
	f.write(f.repo, "machines.yaml", "m-1: lin\n")
	f.write(f.repo, "models.yaml", "free: { price: 0 }\npro: { price: 12 }\n")
	f.write(f.repo, "prefs.toml", "selected = 'pro'\nlabels = ['a', 'b']\n")
	f.write(f.repo, "flags.json", `{"enabled":true}`)
	f.write(f.repo, "rig.ts", `import { profile, rig } from "aqt-rig";
import { base } from "./modules/base.ts";
import machines from "./machines.yaml";
import models from "./models.yaml";
import prefs from "./prefs.toml";
import flags from "./flags.json";
const selected: keyof typeof models = prefs.selected;
const price: 12 = models.pro.price;
const labels: readonly ["a", "b"] = prefs.labels;
const enabled: boolean = flags.enabled;
// @ts-expect-error imported tables are deeply readonly
if (false) models.pro.price = 12;
const profiles = { lin: profile("linux", base) };
machines satisfies Record<string, keyof typeof profiles>;
export default rig({ profiles, default: { linux: "lin" } });
`)
	f.expect(0, "--repo", f.repo, "validate")
	f.write(f.repo, "prefs.toml", "selected = 'prro'\nlabels = ['a', 'b']\n")
	if out := f.expect(1, "--repo", f.repo, "validate"); !strings.Contains(out, "rig.ts:7: TS2820") || !strings.Contains(out, `Did you mean '"pro"'?`) {
		t.Errorf("missing TypeScript suggestion:\n%s", out)
	}
	f.write(f.repo, "models.yaml", "free: {price: 0}\npro: {price: 13}\nprro: {price: 0}\n")
	if out := f.expect(1, "--repo", f.repo, "validate"); !strings.Contains(out, "rig.ts:8: TS2322") || strings.Contains(out, "TS2820") {
		t.Errorf("TypeScript should see the latest YAML:\n%s", out)
	}
}

func TestValidateReportsUnknownAssignmentsOnceWithTheMapper(t *testing.T) {
	t.Parallel()
	needTypeScript(t)
	f := exampleRepo(t)
	f.env["PATH"] = os.Getenv("PATH")
	f.write(f.repo, "machines.yaml", "m-1: liin\n")
	out := f.expect(1, "--repo", f.repo, "validate", "--require-types")
	if strings.Count(out, "machines.yaml:") != 1 || !strings.Contains(out, "machines.yaml:1: m-1: no profile is called liin; did you mean lin?") {
		t.Errorf("expected one assignment error:\n%s", out)
	}
}

func TestValidateReportsDataErrorsFromTheMapperAndTheBuildOnce(t *testing.T) {
	t.Parallel()
	needTypeScript(t)
	f := exampleRepo(t)
	f.env["PATH"] = os.Getenv("PATH")
	f.write(f.repo, "modules/extra.ts", `import "./broken.yml";`)
	f.write(f.repo, "modules/broken.yml", "name: ok\nname: duplicate\n")
	if out := f.expect(1, "--repo", f.repo, "validate"); !strings.Contains(out, "modules/broken.yml:2: RIG1: duplicate YAML key") {
		t.Errorf("error in a module only tsc reads:\n%s", out)
	}
	f.write(f.repo, "modules/broken.yml", "name: ok\n")
	f.write(f.repo, "base/timeouts.toml", "linux = 100\nmac = !\n")
	if out := f.expect(1, "--repo", f.repo, "validate"); !strings.Contains(out, "base/timeouts.toml:2: RIG1") || strings.Count(out, "RIG1") != 1 {
		t.Errorf("a shared parse error should appear once:\n%s", out)
	}
	f.write(f.repo, "base/timeouts.toml", "linux = 100\nmac = 100\n")
	if out := f.expect(1, "--repo", f.repo, "validate", "--require-types"); !strings.Contains(out, "TS2741: Property 'windows' is missing") {
		t.Errorf("a missing OS should fail the TypeScript check:\n%s", out)
	}
}

func TestStarterPlanRejectsInvalidTimeoutsWithoutTypeScript(t *testing.T) {
	t.Parallel()
	f := exampleRepo(t)
	withoutTypeCheck(f)
	for _, entry := range []string{"", "windows = 0", "windows = 'slow'"} {
		f.write(f.repo, "base/timeouts.toml", "linux = 100\nmac = 100\n"+entry+"\n")
		f.expect(1, "--repo", f.repo, "plan", "win")
		if !strings.Contains(f.out.String()+f.err.String(), "base/timeouts.toml needs a positive integer for windows") {
			t.Errorf("plan with %q:\n%s%s", entry, f.out.String(), f.err.String())
		}
	}
}

func TestValidateTreatsAnEntirelySensitiveSchemaAsSecret(t *testing.T) {
	t.Parallel()
	needTypeScript(t)
	f := exampleRepo(t)
	f.env["PATH"] = os.Getenv("PATH")
	f.write(f.repo, ".env.schema", "# @defaultSensitive=true\n# ---\nTOKEN=fixture\n")
	f.write(f.repo, "modules/base.ts", `import { env, type Machine, type Secret } from "aqt-rig";
export function base(m: Machine) {
  const token: Secret = env.TOKEN;
  // @ts-expect-error testing a secret is forbidden
  if (false) env.TOKEN.is("fixture");
  m.text("~/token", token);
}`)
	f.expect(0, "--repo", f.repo, "validate")
	if strings.Contains(f.err.String(), "unchecked") || strings.Contains(f.err.String(), "fell back") {
		t.Fatalf("secret types were not checked: %s", f.err.String())
	}
}

func TestMapperReportsSchemaFailuresWithoutPrivateDataOrScratchPaths(t *testing.T) {
	t.Parallel()
	needTypeScript(t)
	needVarlock(t)
	f := exampleRepo(t)
	f.env["PATH"] = os.Getenv("PATH")
	f.write(f.repo, ".env.schema", "# @defaultSensitive=oops\n# ---\nTOKEN=private-sentinel\n")
	out := f.expect(1, "--repo", f.repo, "validate", "--require-types")
	if !strings.Contains(out, "RIG1: varlock codegen failed for .env.schema") || strings.Contains(out, ".rig/types-") || strings.Contains(out+f.err.String(), "private-sentinel") {
		t.Errorf("unexpected schema error:\n%s\n%s", out, f.err.String())
	}
}

func TestValidateDoesNotEnableAdditionalContentMappers(t *testing.T) {
	t.Parallel()
	needTypeScript(t)
	f := exampleRepo(t)
	f.env["PATH"] = os.Getenv("PATH")
	f.expect(0, "--repo", f.repo, "validate")
	cfg := mustRead(t, filepath.Join(f.repo, "tsconfig.json"))
	f.write(f.repo, "tsconfig.json", strings.Replace(cfg, `"contentMappers": [`, `"contentMappers": [{"package":"./other"},`, 1))
	f.write(f.repo, "other/package.json", `{"name":"other","version":"1.0.0","typescript":{"contentMapper":{"exec":["never-start-me"],"extensions":[".other"],"compilerOptions":[]}}}`)
	if out := f.expect(1, "--repo", f.repo, "validate"); !strings.Contains(out, "runExternalCode") {
		t.Errorf("expected tsc to require explicit permission:\n%s", out)
	}
}

func TestTypeScriptReadsTheRepoWithoutRebuildingTheHelper(t *testing.T) {
	t.Parallel()
	needTypeScript(t)
	needVarlock(t)
	f := exampleRepo(t)
	f.env["PATH"] = os.Getenv("PATH")
	f.expect(0, "--repo", f.repo, "validate")
	helper := filepath.Join(f.repo, ".rig", "aqt-rig.ts")
	before := mustRead(t, helper)
	check := func(fails bool, messages ...string) {
		t.Helper()
		cmd := exec.Command("tsc", "--noEmit", "--runExternalCode", "--pretty", "false")
		cmd.Dir = f.repo
		cmd.Env = command.WithEnv(os.Environ(), map[string]string{"AQT_RIG_AGENT_SCHEMAS": "pinned"})
		out, err := cmd.CombinedOutput()
		if (err != nil) != fails {
			t.Fatalf("standalone tsc: %v\n%s", err, out)
		}
		for _, message := range messages {
			if !strings.Contains(string(out), message) {
				t.Errorf("missing %q in tsc output:\n%s", message, out)
			}
		}
	}
	f.write(f.repo, "modules/check.ts", `import { env, type RepoPath, type SkillNames } from "aqt-rig";
const file: RepoPath = "base/another";
const name: SkillNames<"common/agents/skills"> = "another";
const available = env.ENABLED.is(true);
`)
	check(true, "base/another", "another", "ENABLED")
	f.write(f.repo, "common/agents/skills/group/another/SKILL.md", "# another\n")
	f.write(f.repo, "base/another", "text\n")
	schema := mustRead(t, filepath.Join(f.repo, ".env.schema"))
	f.write(f.repo, ".env.schema", schema+"\n# @type=boolean @sensitive=false\nENABLED=true\n")
	check(false)
	f.write(f.repo, ".env.schema", schema+"\n# @type=boolean @sensitive=true\nENABLED=true\n")
	check(true, "Secret<boolean>")
	if got := mustRead(t, helper); before != got || strings.Contains(got, "GIT_EMAIL") {
		t.Error("the editor helper should contain no per-repo values")
	}
	if _, err := os.Stat(filepath.Join(f.repo, ".rig", "varlock-types.ts")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the editor should not keep copies of schema types: %v", err)
	}
}

func TestTheTypedDataExample(t *testing.T) {
	t.Parallel()
	needTypeScript(t)
	f := &fixture{t: t, home: t.TempDir(), repo: t.TempDir(), env: map[string]string{"PATH": os.Getenv("PATH"), "USER": "tester"}}
	if err := os.CopyFS(f.repo, os.DirFS(filepath.Join("..", "..", "examples", "typed-data"))); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct{ plan, want string }{
		{"pro", `{"price": 12, "seats": 10}`},
		{"free", `{"price": 0, "seats": 1}`},
	} {
		f.write(f.repo, "preferences.yaml", "plan: "+c.plan+"\n")
		f.expect(0, "--repo", f.repo, "validate", "--require-types")
		if out := f.expect(0, "--repo", f.repo, "plan", "lin"); !strings.Contains(out, c.want) {
			t.Errorf("plan for %s: %s", c.plan, out)
		}
	}
	f.write(f.repo, "preferences.yaml", "plan: prro\n")
	if out := f.expect(1, "--repo", f.repo, "validate"); !strings.Contains(out, "TS2820") {
		t.Errorf("misspelled plan: %s", out)
	}
}
