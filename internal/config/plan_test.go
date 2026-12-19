package config_test

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/Aquitano/aqt-rig/internal/config"
	"github.com/Aquitano/aqt-rig/internal/rigtest"
)

// small has two profiles over one module, base, whose links and step come in that order.
var small = rigtest.Config{
	Profiles: map[string]rigtest.Profile{"win": {OS: config.Windows, Use: []string{"base"}}, "lin": {OS: config.Linux, Use: []string{"base"}}},
	Default:  map[config.OS]string{config.Windows: "win", config.Linux: "lin"},
	Modules: []rigtest.Module{{
		Dir: "base", Install: []rigtest.Step{{Name: "one", Run: "echo one\necho two"}}, Link: rigtest.Paths{{"~/.z", "z"}, {"~/.a", "a"}, {"~/.b", "b"}},
	}},
}

// tsRepo writes a repo of small, whose plan this test reads.
func tsRepo(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	write(t, root, "rig.yaml", "")
	rigtest.Write(t, root, small)
	write(t, root, "base/a", "")
	write(t, root, "base/z", "")
	write(t, root, "base/b", "")
	return root
}

func TestAPlanLoads(t *testing.T) {
	root := tsRepo(t)
	plan, err := config.Load(root, "win", config.Windows)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, c := range plan.Calls {
		got = append(got, c.ID+" "+c.Source+" "+string(c.At))
	}
	want := []string{"step:one  base/rig.ts:4:9", "link:~/.z base/z base/rig.ts:5:9", "link:~/.a base/a base/rig.ts:6:9", "link:~/.b base/b base/rig.ts:7:9"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("calls = %q, want %q", got, want)
	}
	if run := plan.Calls[0].Run; run.Kind != config.Shell || run.Arg != "echo one\necho two" {
		t.Errorf("run = %+v", run)
	}
}

func TestAProblemOfACallIsOnTheLineThatMadeIt(t *testing.T) {
	root := tsRepo(t)
	if err := os.Remove(filepath.Join(root, "base", "b")); err != nil {
		t.Fatal(err)
	}
	if problems, want := problemsOf(root), []string{"base/rig.ts:7: link ~/.b: base/b does not exist; did you mean base/a?"}; !reflect.DeepEqual(problems, want) {
		t.Errorf("problems:\n%s\nwant:\n%s", strings.Join(problems, "\n"), strings.Join(want, "\n"))
	}
}

// What an earlier rig.yaml held besides its settings belongs in rig.ts or is gone, and each key says so.
func TestKeysThatBelongInRigTSAreProblemsInRigYAML(t *testing.T) {
	root := tsRepo(t)
	for text, problem := range map[string]string{
		"config: ts\n":                     "config: is not read any more, since every repo writes its config in rig.ts; remove this key",
		"profiles: {lin: {os: linux}}\n":   "profiles: belongs in rig.ts now: write it in rig({ profiles })",
		"default: {linux: lin}\n":          "default: belongs in rig.ts now: write it in rig({ default })",
		"modules: {shell: {dir: files}}\n": "modules: belongs in rig.ts now: call each module from a profile in rig({ profiles })",
		"skills: {source: shared}\n":       "skills: belongs in rig.ts now: pass skills: { from } to agents(), or call m.skills(dir, from, options)",
		"hooks: {pre-push: true}\n":        "hooks: is not read any more, since aqt-rig always installs its pre-push hook; remove this key",
		"sync: {quiet: 5m}\n":              "sync: quiet: is not read any more, since sync commits a skill or a marked file once it has not changed for 10 minutes; remove this key",
		"sync: {commit: [skills]}\n":       "sync: commit: is not read any more, since sync commits the skills in each skills: { from } of rig.ts and the files a link marks with sync: true; remove this key",
		"sync: {manifest: copied.json}\n":  "sync: manifest: is not read any more, since the manifest of copied skills is always common/agents/upstream-skills.json; move it there and remove this key",
		"x-a: &a {every: 5m}\nsync: *a\n":  "an anchor or alias, which rig.yaml does not take",
		"sync: {every: 5m}\nsync: {}\n":    "sync is written twice",
		"sync: {}\n---\nprofiles: {}\n":    "a second YAML document, which rig.yaml does not take",
	} {
		write(t, root, "rig.yaml", text)
		if _, err := config.LoadRig(root); err == nil || !strings.Contains(err.Error(), problem) {
			t.Errorf("%q: LoadRig = %v, want %s", text, err, problem)
		}
		if _, err := config.ParseRig([]byte(text)); err == nil || !strings.Contains(err.Error(), problem) {
			t.Errorf("%q: ParseRig = %v, want %s", text, err, problem)
		}
	}
}

// A misspelt key is never told to be a retired one, which no rig.yaml may hold.
func TestAMisspeltKeyOfRigYAMLSuggestsNoRetiredKey(t *testing.T) {
	if _, err := config.ParseRig([]byte("sync: {quite: 5m}\n")); err == nil || err.Error() != "rig.yaml:1: sync: unknown key quite" {
		t.Errorf("ParseRig = %v", err)
	}
}

func TestTheSkillFoldersOfAProfileAreItsMSkillsCalls(t *testing.T) {
	root := repo(t)
	write(t, root, "common/agents/skills/review/SKILL.md", "# review\n")
	settings, err := config.LoadSkills(root, "lin")
	if err != nil || len(settings.Agents) != 0 || settings.Source != "" {
		t.Errorf("without m.skills: %+v %v", settings, err)
	}
	withSkills(t, root, rigtest.Skills{
		Agents: map[string]rigtest.Agent{
			"claude": {Exclude: []string{"pdf-*"}}, "codex": {Only: []string{"review", "git-*"}},
			"opencode": {Dir: "~/.config/opencode/skills"},
			"cursor":   {}, "own": {Dir: "~/own/skills"},
		},
		Requires: map[string]string{"review": "gh"},
	})
	settings, err = config.LoadSkills(root, "lin")
	if err != nil || settings.Source != "common/agents/skills" {
		t.Fatal(settings.Source, err)
	}
	var got []string
	for _, a := range settings.Agents {
		got = append(got, a.Dir+" only "+strings.Join(a.Only, ",")+" exclude "+strings.Join(a.Exclude, ",")+" requires "+a.Requires["review"])
	}
	want := []string{
		"~/.claude/skills only  exclude pdf-* requires gh", "~/.agents/skills only review,git-* exclude  requires gh",
		"~/.cursor/skills only  exclude  requires gh", "~/.config/opencode/skills only  exclude  requires gh", "~/own/skills only  exclude  requires gh",
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("folders %q", got)
	}
	if _, err := config.LoadSkills(root, "nope"); err == nil || !strings.Contains(err.Error(), "profile nope does not exist") {
		t.Errorf("LoadSkills of a missing profile = %v", err)
	}
}

// A key of the same name earlier in rig.ts, here in a file's object, is not where the problem is.
func TestAProblemOfTheDefaultsIsOnTheLineOfRigAndOneOfMSkillsOnItsOwn(t *testing.T) {
	root := repo(t)
	write(t, root, "common/agents/skills/review/SKILL.md", "# review\n")
	write(t, root, "rig.ts", `import { profile, rig } from "aqt-rig";
const lin = profile("linux", (m) => {
  m.json("~/.x.json", {
    skills: 1,
    default: 2,
  });
  m.skills("~/.claude/skills", "common/agents/skills", { requires: { reviwe: "gh" } } as never);
});
export default rig({
  profiles: { lin },
  default: { linux: "lni" } as never,
  skills: { requires: { review: "gh" } },
} as never);
`)
	build(t, root)
	want := []string{
		"rig.ts:9: default: linux: no profile is called lni; did you mean lin?",
		"rig.ts:9: skills: rig() takes no skills now; pass them to agents(m, { skills }) from the copy aqt-rig module add agents makes, or call m.skills(dir, from, { only, exclude, requires }) in each profile that links them",
		"rig.ts:7: skills: requires: reviwe is not a skill in common/agents/skills; did you mean review?",
	}
	if got := problemsOf(root); !slices.Equal(got, want) {
		t.Errorf("problems:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

func TestAnAgentFolderThatClimbsOutOfHomeIsAProblem(t *testing.T) {
	root := repo(t)
	withSkills(t, root, rigtest.Skills{Agents: map[string]rigtest.Agent{"shared": {Dir: "~/../shared"}}})
	if _, err := config.LoadSkills(root, "lin"); err == nil || !strings.Contains(err.Error(), "skills ~/../shared: is not in the home folder") {
		t.Errorf("LoadSkills = %v", err)
	}
}

func TestAMalformedPatternIsAProblem(t *testing.T) {
	root := repo(t)
	for field, agent := range map[string]rigtest.Agent{"only": {Only: []string{"review["}}, "exclude": {Exclude: []string{"review["}}} {
		withSkills(t, root, rigtest.Skills{Agents: map[string]rigtest.Agent{"claude": agent}})
		if _, err := config.LoadSkills(root, "lin"); err == nil || !strings.Contains(err.Error(), "skills ~/.claude/skills: "+field+": review[ is not a glob pattern") {
			t.Errorf("%s: LoadSkills = %v", field, err)
		}
	}
}

func TestAgentsWithTheSameOrNestedFoldersAreAProblem(t *testing.T) {
	root := repo(t)
	withSkills(t, root, rigtest.Skills{Agents: map[string]rigtest.Agent{"a": {Dir: "~/skills"}, "b": {Dir: "~/skills/inner"}, "c": {Dir: "~/skills/"}}})
	_, err := config.LoadSkills(root, "lin")
	if err == nil || !strings.Contains(err.Error(), "skills ~/skills/inner overlaps ~/skills of the m.skills call at rig.ts:") {
		t.Errorf("LoadSkills = %v", err)
	}
}

// One misspelt name in the exclude of agents() is one problem, though every agent's call holds it.
// A sync that commits a deleted skill makes a name in exclude stale on every machine, so only the
// check reports it, and loading the profile, as apply does, goes on. One misspelt name of agents()
// is one problem, though each agent's call holds it. A key of requires is a name, never a pattern.
func TestANameThatIsNoSkillOfTheSourceIsAProblemOnlyForTheCheck(t *testing.T) {
	root := repo(t)
	write(t, root, "common/agents/skills/review/SKILL.md", "# review\n")
	write(t, root, "rig.ts", `import { profile, rig } from "aqt-rig";
const agent = (m: Parameters<Parameters<typeof profile>[1]>[0], dir: string) =>
  m.skills(dir as never, "common/agents/skills", { only: ["review", "rev*"], exclude: ["deleted", "[x]"], requires: { "rev*": "gh" } } as never);
export default rig({ profiles: { lin: profile("linux", (m) => {
  agent(m, "~/.claude/skills");
  agent(m, "~/.agents/skills");
}) } });
`)
	build(t, root)
	if _, err := config.Load(root, "lin", config.Linux); err != nil {
		t.Errorf("Load = %v", err)
	}
	if _, err := config.LoadSkills(root, "lin"); err != nil {
		t.Errorf("LoadSkills = %v", err)
	}
	want := []string{
		"rig.ts:3: skills: exclude: deleted is not a skill in common/agents/skills",
		"rig.ts:3: skills: requires: rev* is not a skill in common/agents/skills",
	}
	if got := problemsOf(root); !slices.Equal(got, want) {
		t.Errorf("problems:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

// A skill in a group is named by its name or by its folder, and two skills whose links would have
// one name are one problem, though two agents take skills from their source.
func TestTheCheckKnowsSkillsInGroupsAndTwoWithOneName(t *testing.T) {
	root := repo(t)
	write(t, root, "common/agents/skills/review/SKILL.md", "# review\n")
	write(t, root, "common/agents/skills/tstack/lint/SKILL.md", "# lint\n")
	write(t, root, "common/agents/skills/pstack/Review/SKILL.md", "# review\n")
	write(t, root, "rig.ts", `import { profile, rig } from "aqt-rig";
const agent = (m: Parameters<Parameters<typeof profile>[1]>[0], dir: string) =>
  m.skills(dir as never, "common/agents/skills", { only: ["lint", "tstack/lint"], exclude: ["pstack/*"], requires: { lint: "gh" } } as never);
export default rig({ profiles: { lin: profile("linux", (m) => {
  agent(m, "~/.claude/skills");
  agent(m, "~/.agents/skills");
}) } });
`)
	build(t, root)
	want := []string{"rig.ts:3: skills: pstack/Review and review in common/agents/skills would both be linked as review; rename one"}
	if got := problemsOf(root); !slices.Equal(got, want) {
		t.Errorf("problems:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

// A machine records one source of skills, so the calls of a profile name one; another profile may
// name another.
func TestTheSkillsCallsOfAProfileTakeOneSource(t *testing.T) {
	root := repo(t)
	write(t, root, "common/agents/skills/review/SKILL.md", "# review\n")
	write(t, root, "mac/skills/xcode/SKILL.md", "# xcode\n")
	write(t, root, "rig.ts", `import { profile, rig } from "aqt-rig";
export default rig({ profiles: {
  lin: profile("linux", (m) => {
    m.skills("~/.claude/skills", "common/agents/skills");
    m.skills("~/.agents/skills", "mac/skills");
  }),
  mac: profile("mac", (m) => m.skills("~/.claude/skills", "mac/skills")),
  win: profile("windows", (m) => {
    agent(m, "~/.claude/skills", "common/agents/skills");
    agent(m, "~/.agents/skills", "mac/skills");
  }),
} });
const agent = (m: Parameters<Parameters<typeof profile>[1]>[0], dir: string, from: string) => m.skills(dir as never, from as never);
`)
	build(t, root)
	want := []string{
		"rig.ts:5: skills ~/.agents/skills takes its skills from mac/skills, and skills ~/.claude/skills of the m.skills call at rig.ts:4 from common/agents/skills; every m.skills call of a profile takes them from one folder",
		"rig.ts:13: two agents() calls of this profile take skills from common/agents/skills and mac/skills; give each the same skills: { from }",
	}
	if got := problemsOf(root); !slices.Equal(got, want) {
		t.Errorf("problems:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

func TestFoldersThatDifferOnlyInCaseOverlapOnEveryOS(t *testing.T) {
	root := repo(t)
	withSkills(t, root, rigtest.Skills{Agents: map[string]rigtest.Agent{"a": {Dir: "~/Skills"}, "b": {Dir: "~/skills/inner"}}})
	if _, err := config.LoadSkills(root, "lin"); err == nil || !strings.Contains(err.Error(), "skills ~/skills/inner overlaps ~/Skills of the m.skills call") {
		t.Errorf("LoadSkills = %v", err)
	}
	// The two small sigmas and the capital one are one letter to such a file system.
	withSkills(t, root, rigtest.Skills{Agents: map[string]rigtest.Agent{"a": {Dir: "~/Σ"}, "b": {Dir: "~/ς/inner"}}})
	if _, err := config.LoadSkills(root, "lin"); err == nil || !strings.Contains(err.Error(), "overlaps") {
		t.Errorf("LoadSkills with sigmas = %v", err)
	}
}

func TestAnAgentFolderALinkOrAqtRigsOwnFoldersHoldIsAProblem(t *testing.T) {
	root := t.TempDir()
	write(t, root, "rig.yaml", "")
	write(t, root, "base/agents/skills/review/SKILL.md", "# review\n")
	write(t, root, "common/agents/skills/review/SKILL.md", "# review\n")
	rigtest.Write(t, root, rigtest.Config{
		Profiles: map[string]rigtest.Profile{"lin": {OS: config.Linux, Use: []string{"lin"}}, "mac": {OS: config.Mac, Use: []string{"mac"}}},
		Modules: []rigtest.Module{
			{Dir: "lin", Link: rigtest.Paths{{"~/.cursor", "../base/agents"}}},
			{Dir: "mac", Link: rigtest.Paths{{"~/.Claude/skills", "../base/agents/skills"}}},
		},
		Skills: &rigtest.Skills{Agents: map[string]rigtest.Agent{
			"claude": {}, "cursor": {}, "own": {Dir: "~/.Config/aqt-rig"}, "x": {Dir: "~/.claude/skills/x"},
		}},
	})
	want := []string{
		"rig.ts:12: skills ~/.claude/skills/x overlaps ~/.claude/skills of the m.skills call at rig.ts:9; give each its own folder",
		"rig.ts:19: skills ~/.claude/skills/x overlaps ~/.claude/skills of the m.skills call at rig.ts:16; give each its own folder",
		"rig.ts:10: skills ~/.cursor/skills is inside ~/.cursor, which profile lin links into the repo at lin/rig.ts:4, so its skills would be linked in the repo",
		"rig.ts:16: skills ~/.claude/skills is also linked by profile mac; drop one of them",
		"rig.ts:18: skills ~/.Config/aqt-rig is ~/.config/aqt-rig, where aqt-rig keeps its own files",
		"rig.ts:19: skills ~/.claude/skills/x is inside ~/.Claude/skills, which profile mac links into the repo at mac/rig.ts:4, so its skills would be linked in the repo",
	}
	if got := problemsOf(root); !slices.Equal(got, want) {
		t.Errorf("problems:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

// No path of the repo is written under the repo root as a folder of skills, so sync would find no
// skill there.
func TestASourceOutsideTheRepoOrAtItsRootStopsTheSkills(t *testing.T) {
	root := repo(t)
	for from, problem := range map[string]string{"../skills": "from: ../skills is outside the repo", "./": "from: . must be a folder inside the repo, not the repo root"} {
		withSkills(t, root, rigtest.Skills{From: from, Agents: map[string]rigtest.Agent{"claude": {}}})
		if _, err := config.LoadSkills(root, "lin"); err == nil || !strings.Contains(err.Error(), problem) {
			t.Errorf("%s: LoadSkills = %v", from, err)
		}
	}
}

// A source that is no folder fails apply, so the check reports it, and sync stops on one that is a
// file as on a config that is not valid. A new folder skill install --local fills in is no problem
// for loading.
func TestASourceThatIsNoFolderIsAProblem(t *testing.T) {
	root := repo(t)
	write(t, root, "common/agents/skills/review/SKILL.md", "# review\n")
	for _, c := range []struct{ from, problem string }{
		{"common/agents/skils", "skills: from: common/agents/skils does not exist; did you mean common/agents/skills?"},
		{"common/agents/new", "skills: from: common/agents/new does not exist; to keep a folder without skills, add common/agents/new/.gitkeep"},
		{"common/agents/skills/review/SKILL.md", "skills: from: common/agents/skills/review/SKILL.md is a file, not a folder of skills"},
	} {
		withSkills(t, root, rigtest.Skills{From: c.from, Agents: map[string]rigtest.Agent{"claude": {}}})
		if _, err := config.LoadSkills(root, "lin"); err != nil {
			t.Errorf("%s: LoadSkills = %v", c.from, err)
		}
		if got := problemsOf(root); !slices.ContainsFunc(got, func(p string) bool { return strings.HasSuffix(p, c.problem) }) {
			t.Errorf("%s: problems:\n%s\nwant one that ends with %s", c.from, strings.Join(got, "\n"), c.problem)
		}
	}
	var problem *config.Error
	if _, err := config.NewScope(root); !errors.As(err, &problem) {
		t.Errorf("NewScope with a file as the source = %v, want a problem of the config", err)
	}
}

func problemsOf(root string) []string {
	_, list := config.Check(root)
	var problems []string
	for _, e := range list {
		problems = append(problems, e.Error())
	}
	return problems
}

// A key that sync() wraps takes the value its file in preferences/ holds, which the plan reads it
// from, and a file that holds a value sync() does not allow fails the load and validate.
func TestAKeySyncWrapsTakesTheValueTheRepoShares(t *testing.T) {
	root := t.TempDir()
	write(t, root, "rig.yaml", "")
	rigtest.Write(t, root, rigtest.Config{
		Profiles: map[string]rigtest.Profile{"p": {OS: config.Linux, Use: []string{"base"}}},
		Modules:  []rigtest.Module{{Dir: "base", Files: []rigtest.File{{Target: "~/.app.json", JSON: map[string]any{"ui": map[string]any{"theme": rigtest.Sync("dark", "dark", "light")}}}}}},
	})
	key := []string{"ui", "theme"}
	file := config.PreferenceFile("~/.app.json", key)
	theme := func() (string, []string, error) {
		plan, err := config.Load(root, "p", config.Linux)
		if err != nil {
			return "", nil, err
		}
		return string(plan.Calls[0].Doc.Leaves()[0].Value.Raw), plan.Inputs, nil
	}
	if got, inputs, err := theme(); err != nil || got != `"dark"` || !slices.Contains(inputs, file) {
		t.Fatalf("without a shared value: %s, inputs %v, %v", got, inputs, err)
	}
	share := func(value string) {
		data, err := config.Preference{Target: "~/.app.json", Key: key, Value: []byte(value)}.Encode()
		if err != nil {
			t.Fatal(err)
		}
		write(t, root, file, string(data))
	}
	share(`"light"`)
	if got, inputs, err := theme(); err != nil || got != `"light"` || !slices.Contains(inputs, file) {
		t.Errorf("with light shared: %s, inputs %v, %v", got, inputs, err)
	}
	write(t, root, file, `{"target": "~/.app.json", "key": ["ui", "theme"], "value": "light"} {}`)
	if _, _, err := theme(); err == nil || !strings.HasSuffix(err.Error(), "does not name that file and key") {
		t.Errorf("a file with more after its value: %v", err)
	}
	long := `"` + strings.Repeat(`\"`, 2100) + `"`
	if data, err := (config.Preference{Target: "~/.app.json", Key: key, Value: []byte(long)}).Encode(); err == nil {
		t.Errorf("encoded a file of %d bytes, longer than any preference file read back", len(data))
	}
	share(`"dim"`)
	want := file + `: is the shared value of ui.theme in file ~/.app.json at base/rig.ts:4, and holds "dim", which sync() there does not allow`
	if _, _, err := theme(); err == nil || err.Error() != want {
		t.Errorf("with dim shared: %v\nwant: %s", err, want)
	}
	if got := problemsOf(root); !slices.Equal(got, []string{want}) {
		t.Errorf("problems:\n%s\nwant:\n%s", strings.Join(got, "\n"), want)
	}
}
