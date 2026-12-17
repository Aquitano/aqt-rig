package skills_test

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/Aquitano/aqt-rig/internal/config"
	"github.com/Aquitano/aqt-rig/internal/links"
	"github.com/Aquitano/aqt-rig/internal/skills"
	"github.com/Aquitano/aqt-rig/internal/state"
)

type fixture struct {
	home, repo, source string
	profiles           config.Skills
	// records are the skill links apply recorded.
	records []state.Link
}

func setup(t *testing.T) *fixture {
	t.Helper()
	f := &fixture{home: t.TempDir(), repo: links.Canonical(t.TempDir())}
	const source = "common/agents/skills"
	f.source = filepath.Join(f.repo, filepath.FromSlash(source))
	f.profiles = config.Skills{Source: source, Agents: []config.SkillAgent{
		{Dir: "~/.agents/skills", From: source, Exclude: []string{"synced"}, Requires: map[string]string{}},
		{Dir: "~/.claude/skills", From: source, Exclude: []string{"synced"}, Requires: map[string]string{}},
	}}
	for _, name := range []string{"alpha", "beta"} {
		f.skill(t, name)
	}
	return f
}

func (f *fixture) skill(t *testing.T, name string) {
	t.Helper()
	mkdir(t, filepath.Join(f.source, name))
	if err := os.WriteFile(filepath.Join(f.source, name, "SKILL.md"), []byte("# "+name+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
}

func (f *fixture) plan(t *testing.T) skills.Plan {
	t.Helper()
	plan, err := skills.MakePlan(f.home, f.repo, f.profiles, func(string) bool { return false })
	if err != nil {
		t.Fatal(err)
	}
	return plan
}

func (f *fixture) links(plan skills.Plan) []links.Entry {
	return links.Plan(links.Input{Home: f.home, Repo: f.repo, Want: plan.Wants(f.home), Recorded: f.records, Skills: true})
}

// apply links and unlinks as apply does, keeps the records, and never replaces what is in the way.
func (f *fixture) apply(t *testing.T) skills.Plan {
	t.Helper()
	plan := f.plan(t)
	results := links.Execute(f.links(plan), false)
	for _, r := range results {
		if r.Failed() {
			t.Fatalf("%s: %v", r.Target, r.Err)
		}
	}
	f.records = links.Made(results, f.records)
	return plan
}

func (f *fixture) action(t *testing.T, path string) links.Action {
	t.Helper()
	for _, e := range f.links(f.plan(t)) {
		if e.Path == path {
			return e.Action
		}
	}
	return -1
}

func (f *fixture) link(agent, skill string) string {
	return filepath.Join(f.home, "."+agent, "skills", skill)
}

func mkdir(t *testing.T, dir string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
}

func linksTo(path, target string) bool {
	got, ok := links.Target(path)
	return ok && links.SamePath(links.Canonical(got), links.Canonical(target))
}

// status is what happens to skill in ~/.<agent>/skills.
func status(plan skills.Plan, agent, skill string) skills.Status {
	for _, a := range plan.Agents {
		for _, s := range a.Skills {
			if a.Name == "~/."+agent+"/skills" && s.Name == skill {
				return s.Status
			}
		}
	}
	return -1
}

func TestLinksEachSkill(t *testing.T) {
	f := setup(t)
	f.apply(t)
	for _, agent := range []string{"agents", "claude"} {
		for _, skill := range []string{"alpha", "beta"} {
			if !linksTo(f.link(agent, skill), filepath.Join(f.source, skill)) {
				t.Errorf("%s/%s is not linked", agent, skill)
			}
		}
	}
	if a := f.action(t, f.link("claude", "alpha")); a != links.InPlace {
		t.Errorf("second plan says %v, want InPlace", a)
	}
}

func TestAHomeReachedThroughALinkWorksTheSame(t *testing.T) {
	f := setup(t)
	f.home = filepath.Join(t.TempDir(), "linked-home")
	if err := os.Symlink(t.TempDir(), f.home); err != nil {
		t.Fatal(err)
	}
	f.apply(t)
	mkdir(t, filepath.Join(f.home, ".agents", "skills"))
	if err := os.Symlink(filepath.Join(f.home, ".claude", "skills", "gone"), f.link("agents", "gone")); err != nil {
		t.Fatal(err)
	}
	f.profiles.Agents[1].Exclude = []string{"beta"}
	f.apply(t)
	if a := f.action(t, f.link("claude", "alpha")); a != links.InPlace {
		t.Errorf("alpha: %v, want InPlace", a)
	}
	if links.Exists(f.link("claude", "beta")) {
		t.Error("the link of an excluded skill stayed")
	}
	if !links.Exists(f.link("agents", "gone")) {
		t.Error("a dead link aqt-rig did not make was removed")
	}
}

func TestAnAgentFolderLinkedElsewhereIsLeftAlone(t *testing.T) {
	f := setup(t)
	elsewhere := t.TempDir()
	mkdir(t, filepath.Join(f.home, ".claude"))
	if err := os.Symlink(elsewhere, filepath.Join(f.home, ".claude", "skills")); err != nil {
		t.Fatal(err)
	}
	plan := f.apply(t)
	for _, agent := range plan.Agents {
		if agent.Name == "~/.claude/skills" && !agent.Blocked {
			t.Error("the claude folder is not reported as blocked")
		}
	}
	if target, ok := links.Target(filepath.Join(f.home, ".claude", "skills")); !ok || !links.SamePath(links.Canonical(target), links.Canonical(elsewhere)) {
		t.Error("the unrelated folder link was replaced")
	}
	if entries, _ := os.ReadDir(elsewhere); len(entries) > 0 {
		t.Error("skills were linked into an unrelated folder")
	}
}

func TestSkillsThatShouldNotBeLinkedLoseTheirLinks(t *testing.T) {
	f := setup(t)
	f.skill(t, "gamma")
	f.apply(t)
	if err := os.RemoveAll(filepath.Join(f.source, "beta")); err != nil {
		t.Fatal(err)
	}
	for _, agent := range f.profiles.Agents {
		agent.Requires["alpha"] = "no-such-command"
	}
	f.profiles.Agents[1].Exclude = []string{"synced", "gam*", "alpha"}
	plan := f.apply(t)
	if s := status(plan, "agents", "alpha"); s != skills.CommandMissing {
		t.Errorf("alpha for agents: %v, want CommandMissing", s)
	}
	if s := status(plan, "claude", "alpha"); s != skills.Excluded {
		t.Errorf("alpha for claude, excluded and without its command: %v, want Excluded", s)
	}
	if s := status(plan, "claude", "gamma"); s != skills.Excluded {
		t.Errorf("gamma for claude: %v, want Excluded", s)
	}
	if s := status(plan, "agents", "gamma"); s != skills.Link {
		t.Errorf("gamma for agents: %v, want Link", s)
	}
	for _, path := range []string{f.link("agents", "alpha"), f.link("claude", "alpha"), f.link("agents", "beta"), f.link("claude", "gamma")} {
		if links.Exists(path) {
			t.Errorf("%s is still linked", path)
		}
	}
	if !linksTo(f.link("agents", "gamma"), filepath.Join(f.source, "gamma")) {
		t.Error("gamma lost its link for the agent that does not exclude it")
	}
}

func TestAnAgentGetsTheSkillsItsOnlyMatchesAndItsExcludeDoesNot(t *testing.T) {
	f := setup(t)
	f.skill(t, "gamma")
	f.profiles.Agents[0].Only = []string{"alpha", "gam*"}
	f.profiles.Agents[0].Exclude = []string{"gamma"}
	plan := f.plan(t)
	for skill, want := range map[string]skills.Status{"alpha": skills.Link, "beta": skills.Excluded, "gamma": skills.Excluded} {
		if s := status(plan, "agents", skill); s != want {
			t.Errorf("%s for agents: %v, want %v", skill, s, want)
		}
	}
	if s := status(plan, "claude", "beta"); s != skills.Link {
		t.Errorf("beta for claude, which has no only: %v, want Link", s)
	}
}

// A skill in a group is linked under its own name, and moving a skill into a group points its link
// at the new folder.
func TestASkillInAGroupIsLinkedUnderItsName(t *testing.T) {
	f := setup(t)
	f.apply(t)
	mkdir(t, filepath.Join(f.source, "tstack"))
	if err := os.Rename(filepath.Join(f.source, "alpha"), filepath.Join(f.source, "tstack", "alpha")); err != nil {
		t.Fatal(err)
	}
	f.skill(t, "tstack/gamma")
	f.apply(t)
	for _, skill := range []string{"alpha", "gamma"} {
		if !linksTo(f.link("claude", skill), filepath.Join(f.source, "tstack", skill)) {
			t.Errorf("%s is not linked to its folder in the group", skill)
		}
	}
	if links.Exists(f.link("claude", "tstack")) {
		t.Error("the group is linked as a skill")
	}
}

func TestAPatternWithTheGroupNamesEverySkillOfIt(t *testing.T) {
	f := setup(t)
	f.skill(t, "pstack/gamma")
	f.skill(t, "pstack/delta")
	f.profiles.Agents[0].Exclude = []string{"pstack/*"}
	f.profiles.Agents[1].Only = []string{"pstack/*", "alpha"}
	plan := f.plan(t)
	for skill, want := range map[string][2]skills.Status{
		"alpha": {skills.Link, skills.Link},
		"beta":  {skills.Link, skills.Excluded},
		"gamma": {skills.Excluded, skills.Link},
		"delta": {skills.Excluded, skills.Link},
	} {
		if got := [2]skills.Status{status(plan, "agents", skill), status(plan, "claude", skill)}; got != want {
			t.Errorf("%s for agents and claude: %v, want %v", skill, got, want)
		}
	}
}

func TestTwoSkillsWithOneNameAreRefused(t *testing.T) {
	f := setup(t)
	f.skill(t, "tstack/Alpha")
	if _, err := skills.MakePlan(f.home, f.repo, f.profiles, func(string) bool { return false }); err == nil || !strings.Contains(err.Error(), "tstack/Alpha") {
		t.Errorf("MakePlan: %v, want an error that names tstack/Alpha", err)
	}
}

func TestAnExcludedSkillLosesALinkAnEarlierVersionMadeBelowAJunction(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("junctions exist only on Windows")
	}
	f := setup(t)
	elsewhere := filepath.Join(f.home, "dotfiles", "deeper", "claude")
	mkdir(t, filepath.Join(elsewhere, "skills"))
	if err := links.Make(filepath.Join(f.home, ".claude"), elsewhere); err != nil {
		t.Fatal(err)
	}
	link := f.link("claude", "alpha")
	rel, err := filepath.Rel(filepath.Dir(link), filepath.Join(f.source, "alpha"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(rel, link); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(link, "SKILL.md")); err != nil {
		t.Fatalf("the link an earlier version made does not open: %v", err)
	}
	f.records = skills.Records(state.State{Skills: &state.SkillLayout{Source: f.source, Dirs: []string{filepath.Dir(link)}}}, f.home)
	f.profiles.Agents[1].Exclude = []string{"synced", "alpha"}
	f.apply(t)
	if links.Exists(link) {
		t.Error("the excluded skill kept its link")
	}
}

func TestWhatIsInTheWayOfASkillLinkIsLeftToPackageLinks(t *testing.T) {
	f := setup(t)
	old := t.TempDir()
	mkdir(t, filepath.Join(old, "alpha"))
	mkdir(t, f.link("claude", "alpha"))
	mkdir(t, filepath.Join(f.home, ".agents", "skills"))
	if err := os.Symlink(filepath.Join(old, "alpha"), f.link("agents", "alpha")); err != nil {
		t.Fatal(err)
	}
	plan := f.apply(t)
	for _, agent := range []string{"agents", "claude"} {
		if s := status(plan, agent, "alpha"); s != skills.Link {
			t.Errorf("%s/alpha: %v, want Link", agent, s)
		}
		if a := f.action(t, f.link(agent, "alpha")); a != links.InTheWay {
			t.Errorf("%s/alpha: %v, want InTheWay", agent, a)
		}
	}
	if linksTo(f.link("claude", "alpha"), filepath.Join(f.source, "alpha")) || !linksTo(f.link("agents", "alpha"), filepath.Join(old, "alpha")) {
		t.Error("something in the way was replaced without a yes")
	}
	if !linksTo(f.link("claude", "beta"), filepath.Join(f.source, "beta")) {
		t.Error("one path in the way stopped the other links")
	}
}

func TestAJunctionToTheSkillCountsAsLinked(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("junctions exist only on Windows")
	}
	f := setup(t)
	mkdir(t, filepath.Join(f.home, ".claude", "skills"))
	if out, err := exec.Command("cmd", "/c", "mklink", "/J", f.link("claude", "alpha"), filepath.Join(f.source, "alpha")).CombinedOutput(); err != nil {
		t.Fatalf("mklink: %v %s", err, out)
	}
	if a := f.action(t, f.link("claude", "alpha")); a != links.InPlace {
		t.Errorf("action %v, want InPlace", a)
	}
	f.records = []state.Link{{Path: f.link("claude", "alpha"), Source: filepath.Join(f.source, "alpha")}}
	f.profiles.Agents[1].Exclude = []string{"alpha"}
	f.apply(t)
	if links.Exists(f.link("claude", "alpha")) || !links.Exists(filepath.Join(f.source, "alpha", "SKILL.md")) {
		t.Error("the stale junction was not removed, or its target went with it")
	}
}

func TestAnAgentFolderThatLeadsOutOfHomeThroughALinkIsRefused(t *testing.T) {
	f := setup(t)
	outside := t.TempDir()
	if err := links.Make(filepath.Join(f.home, ".shared"), outside); err != nil {
		t.Fatal(err)
	}
	f.profiles.Agents[0].Dir = "~/.shared/skills"
	if _, err := skills.MakePlan(f.home, f.repo, f.profiles, func(string) bool { return false }); err == nil || !strings.Contains(err.Error(), "leads out of the home folder") {
		t.Errorf("MakePlan = %v", err)
	}
}

func TestAgentsWhoseFoldersMeetThroughALinkAreRefused(t *testing.T) {
	f := setup(t)
	mkdir(t, filepath.Join(f.home, ".a", "skills"))
	if err := links.Make(filepath.Join(f.home, ".b"), filepath.Join(f.home, ".a")); err != nil {
		t.Fatal(err)
	}
	f.profiles.Agents = []config.SkillAgent{{Dir: "~/.a/skills"}, {Dir: "~/.b/skills"}}
	if _, err := skills.MakePlan(f.home, f.repo, f.profiles, func(string) bool { return false }); err == nil || !strings.Contains(err.Error(), "~/.a/skills and ~/.b/skills link into the same folder") {
		t.Errorf("MakePlan = %v", err)
	}
}

func TestAgentFoldersNestedButForCaseMeetWhereCaseIsIgnored(t *testing.T) {
	if runtime.GOOS != "darwin" && runtime.GOOS != "windows" {
		t.Skip("this file system tells the two names apart")
	}
	f := setup(t)
	mkdir(t, filepath.Join(f.home, "Skills", "inner"))
	f.profiles.Agents = []config.SkillAgent{{Dir: "~/Skills"}, {Dir: "~/skills/inner"}}
	if _, err := skills.MakePlan(f.home, f.repo, f.profiles, func(string) bool { return false }); err == nil {
		t.Error("MakePlan accepted nested agent folders that differ only in case")
	}
}

// A recorded link the plan no longer wants is not removed through a folder that became a link since:
// what lies behind it is elsewhere. An agent's folder that is a link refuses the removal, and a
// folder that leads out of the home folder holds its records back.
func TestARecordedLinkBehindAFolderThatBecameALinkStays(t *testing.T) {
	f := setup(t)
	elsewhere, outside := t.TempDir(), t.TempDir()
	mkdir(t, filepath.Join(outside, "skills"))
	for _, path := range []string{filepath.Join(elsewhere, "alpha"), filepath.Join(outside, "skills", "alpha")} {
		if err := os.Symlink(filepath.Join(f.source, "alpha"), path); err != nil {
			t.Skipf("this machine cannot make links: %v", err)
		}
	}
	mkdir(t, filepath.Join(f.home, ".old"))
	retired, gone := filepath.Join(f.home, ".old", "skills"), filepath.Join(f.home, ".gone")
	for path, target := range map[string]string{retired: elsewhere, gone: outside} {
		if err := os.Symlink(target, path); err != nil {
			t.Fatal(err)
		}
	}
	plan := f.plan(t)
	decided, held, out := plan.Hold([]state.Link{
		{Path: filepath.Join(retired, "alpha"), Source: filepath.Join(f.source, "alpha")},
		{Path: filepath.Join(gone, "skills", "alpha"), Source: filepath.Join(f.source, "alpha")},
	}, f.home)
	if len(held) != 1 || len(out) != 1 || !links.SamePath(out[0], filepath.Join(gone, "skills")) {
		t.Errorf("held %v and named %v, want the record behind ~/.gone", held, out)
	}
	f.records = decided
	var failed []links.Result
	for _, r := range links.Execute(f.links(plan), false) {
		if r.Failed() {
			failed = append(failed, r)
		}
	}
	var onTheWay *links.LinkOnTheWayError
	if len(failed) != 1 || !errors.As(failed[0].Err, &onTheWay) || onTheWay.Folder != "~/.old/skills" {
		t.Errorf("failed %v, want the recorded link behind ~/.old/skills, named so", failed)
	}
	for _, path := range []string{filepath.Join(elsewhere, "alpha"), filepath.Join(outside, "skills", "alpha")} {
		if _, err := os.Lstat(path); err != nil {
			t.Errorf("a link behind a folder that became a link was removed: %v", err)
		}
	}
	if adopted := skills.Records(state.State{Skills: &state.SkillLayout{Source: f.source, Dirs: []string{filepath.Join(gone, "skills")}}}, f.home); len(adopted) > 0 {
		t.Errorf("adopted %v from a folder that leads out of the home folder", adopted)
	}
	if err := os.Remove(filepath.Join(outside, "skills", "alpha")); err != nil {
		t.Fatal(err)
	}
	if _, held, out := plan.Hold(held, f.home); len(held)+len(out) > 0 {
		t.Errorf("held %v and named %v once the owner removed the link by hand", held, out)
	}
}

// A link the owner put in place of one aqt-rig made stays the owner's, also once the profile takes
// the skills from the folder it points into.
func TestALinkThatReplacedAqtRigsStaysTheOwnersWhenTheSourceMovesToIt(t *testing.T) {
	f := setup(t)
	f.apply(t)
	other := filepath.Join(f.repo, "other", "skills")
	mkdir(t, filepath.Join(other, "alpha"))
	if err := os.WriteFile(filepath.Join(other, "alpha", "SKILL.md"), []byte("# alpha\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	mine := f.link("claude", "alpha")
	if err := os.Remove(mine); err != nil {
		t.Fatal(err)
	}
	if err := links.Make(mine, filepath.Join(other, "alpha")); err != nil {
		t.Fatal(err)
	}
	f.profiles = config.Skills{Source: "other/skills", Agents: []config.SkillAgent{{Dir: "~/.claude/skills", From: "other/skills", Requires: map[string]string{}}}}
	f.apply(t)
	f.profiles.Agents[0].Exclude = []string{"alpha"}
	f.apply(t)
	if !linksTo(mine, filepath.Join(other, "alpha")) {
		t.Error("aqt-rig took the owner's link as its own and removed it")
	}
}

func TestAFolderIsInsideTheRootOfItsDrive(t *testing.T) {
	folder := t.TempDir()
	root := filepath.VolumeName(folder) + string(filepath.Separator)
	if !skills.Inside(root, folder) || skills.Inside(folder, root) || skills.Inside(folder, folder) {
		t.Errorf("inside(%q, %q) is wrong", root, folder)
	}
}

// When the profile takes the skills from another folder, the links aqt-rig made follow, those of a
// folder no agent has any more go, and a link the owner made into the new folder stays.
func TestAqtRigsLinksFollowTheSourceAndLeaveTheOwnersAlone(t *testing.T) {
	f := setup(t)
	f.apply(t)
	other := filepath.Join(f.repo, "other", "skills")
	for _, name := range []string{"alpha", "gamma"} {
		mkdir(t, filepath.Join(other, name))
		if err := os.WriteFile(filepath.Join(other, name, "SKILL.md"), []byte("# "+name+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	own := f.link("claude", "gamma")
	if err := os.Symlink(filepath.Join(other, "gamma"), own); err != nil {
		t.Skipf("this machine cannot make links: %v", err)
	}
	f.profiles = config.Skills{Source: "other/skills", Agents: []config.SkillAgent{{Dir: "~/.agents/skills", From: "other/skills", Requires: map[string]string{}}}}
	f.apply(t)
	if !linksTo(f.link("agents", "alpha"), filepath.Join(other, "alpha")) || !linksTo(f.link("agents", "gamma"), filepath.Join(other, "gamma")) {
		t.Error("the agent's links do not point into the new folder")
	}
	if links.Exists(f.link("claude", "alpha")) || links.Exists(f.link("claude", "beta")) || links.Exists(f.link("agents", "beta")) {
		t.Error("a link aqt-rig made into the old folder stayed")
	}
	if !linksTo(own, filepath.Join(other, "gamma")) {
		t.Error("the owner's link into the new folder was removed")
	}
}
