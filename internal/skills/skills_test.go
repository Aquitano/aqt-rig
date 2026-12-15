package skills_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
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
	return links.Plan(links.Input{Home: f.home, Repo: f.repo, Want: plan.Wants(f.home)})
}

// apply prunes and links as apply does, and never replaces what is in the way.
func (f *fixture) apply(t *testing.T) skills.Plan {
	t.Helper()
	plan := f.plan(t)
	if _, errs := skills.Prune(plan); len(errs) > 0 {
		t.Fatal(errs)
	}
	for _, r := range links.Execute(f.links(plan), false) {
		if r.Failed() {
			t.Fatalf("%s: %v", r.Target, r.Err)
		}
	}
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
	mkdir(t, filepath.Join(f.home, ".agents", "skills"))
	mkdir(t, filepath.Join(f.home, ".claude", "skills"))
	if err := os.Symlink(filepath.Join(f.home, ".agents", "skills", "gone"), f.link("claude", "gone")); err != nil {
		t.Fatal(err)
	}
	f.apply(t)
	for _, agent := range []string{"agents", "claude"} {
		for _, skill := range []string{"alpha", "beta"} {
			if !linksTo(f.link(agent, skill), filepath.Join(f.source, skill)) {
				t.Errorf("%s/%s is not linked", agent, skill)
			}
		}
	}
	if links.Exists(f.link("claude", "gone")) {
		t.Error("a dangling link was kept")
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
	if links.Exists(f.link("claude", "beta")) || links.Exists(f.link("agents", "gone")) {
		t.Error("a stale or dangling link stayed")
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
	for dir, selected := range plan.Layout(f.repo).Selected {
		if filepath.Base(filepath.Dir(dir)) == ".claude" && slices.Contains(selected, "alpha") {
			t.Errorf("the layout records excluded alpha as selected for claude: %v", selected)
		}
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
	f.profiles.Agents[1].Exclude = []string{"synced", "alpha"}
	f.apply(t)
	if links.Exists(link) {
		t.Error("the excluded skill kept its link")
	}
}

func TestASkillLinkWhoseTargetCannotBeReadIsNotPruned(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("needs a folder this user cannot search")
	}
	f := setup(t)
	locked := filepath.Join(f.home, ".agents", "skills")
	mkdir(t, filepath.Join(locked, "gone"))
	mkdir(t, filepath.Dir(f.link("claude", "gone")))
	if err := os.Symlink(filepath.Join(locked, "gone"), f.link("claude", "gone")); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(locked, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(locked, 0o755) })
	if _, errs := skills.Prune(f.plan(t)); len(errs) > 0 {
		t.Fatal(errs)
	}
	if !links.Exists(f.link("claude", "gone")) {
		t.Error("a link whose target exists but cannot be read was pruned as dangling")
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

func TestCleanupLeavesALinkNamedOtherThanItsSkill(t *testing.T) {
	f := setup(t)
	bin := filepath.Join(f.home, "bin")
	mkdir(t, bin)
	mine := filepath.Join(bin, "quick-review")
	if err := os.Symlink(filepath.Join(f.source, "alpha"), mine); err != nil {
		t.Skipf("this machine cannot make links: %v", err)
	}
	f.profiles.Agents = []config.SkillAgent{{Dir: "~/bin", Exclude: []string{"*"}}}
	f.apply(t)
	if _, err := os.Lstat(mine); err != nil {
		t.Errorf("cleanup removed the owner's link: %v", err)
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

func TestARetiredFolderThatIsALinkIsNotCleaned(t *testing.T) {
	f := setup(t)
	elsewhere := t.TempDir()
	if err := os.Symlink(filepath.Join(f.source, "alpha"), filepath.Join(elsewhere, "alpha")); err != nil {
		t.Skipf("this machine cannot make links: %v", err)
	}
	retired := filepath.Join(f.home, ".old")
	if err := os.Symlink(elsewhere, retired); err != nil {
		t.Fatal(err)
	}
	before := &state.SkillLayout{Source: links.Canonical(f.source), Dirs: []string{retired}}
	_, errs := skills.Retire(before, f.plan(t), f.home, f.repo)
	if len(errs) != 1 || !strings.Contains(errs[0].Error(), "is not cleaned") {
		t.Errorf("Retire = %v", errs)
	}
	if _, err := os.Lstat(filepath.Join(elsewhere, "alpha")); err != nil {
		t.Errorf("a link behind a retired folder that is a link was removed: %v", err)
	}
}

func TestAnAgentFolderThatBecameALinkIsNotCleanedOfAnOldSource(t *testing.T) {
	f := setup(t)
	oldSource := filepath.Join(t.TempDir(), "skills")
	mkdir(t, filepath.Join(oldSource, "alpha"))
	elsewhere := t.TempDir()
	if err := os.Symlink(filepath.Join(oldSource, "alpha"), filepath.Join(elsewhere, "alpha")); err != nil {
		t.Skipf("this machine cannot make links: %v", err)
	}
	mkdir(t, filepath.Join(f.home, ".claude"))
	agent := filepath.Join(f.home, ".claude", "skills")
	if err := os.Symlink(elsewhere, agent); err != nil {
		t.Fatal(err)
	}
	before := &state.SkillLayout{Source: links.Canonical(oldSource), Dirs: []string{agent}}
	_, errs := skills.Retire(before, f.plan(t), f.home, f.repo)
	if len(errs) != 1 || !strings.Contains(errs[0].Error(), "is not cleaned") {
		t.Errorf("Retire = %v", errs)
	}
	if _, err := os.Lstat(filepath.Join(elsewhere, "alpha")); err != nil {
		t.Errorf("a link outside the home folder was removed through an agent folder that became a link: %v", err)
	}
}

func TestAFolderIsInsideTheRootOfItsDrive(t *testing.T) {
	folder := t.TempDir()
	root := filepath.VolumeName(folder) + string(filepath.Separator)
	if !skills.Inside(root, folder) || skills.Inside(folder, root) || skills.Inside(folder, folder) {
		t.Errorf("inside(%q, %q) is wrong", root, folder)
	}
}

func TestTheLayoutLeavesOutABlockedAgent(t *testing.T) {
	f := setup(t)
	mkdir(t, filepath.Join(f.home, ".claude"))
	blocked := filepath.Join(f.home, ".claude", "skills")
	if err := os.Symlink(t.TempDir(), blocked); err != nil {
		t.Skipf("this machine cannot make links: %v", err)
	}
	layout := f.plan(t).Layout(f.repo)
	if slices.ContainsFunc(layout.Dirs, func(d string) bool { return links.SamePath(d, blocked) }) {
		t.Errorf("layout %v holds the blocked agent's folder", layout.Dirs)
	}
}

// Retiring follows the recorded source only: a folder no agent keeps loses aqt-rig's links into it,
// and keeps a link shaped like them into the source the profile names now, which aqt-rig did not make.
func TestARetiredFolderKeepsALinkIntoTheNewSource(t *testing.T) {
	f := setup(t)
	before := f.apply(t).Layout(f.repo)
	other := filepath.Join(f.repo, "other", "skills")
	mkdir(t, filepath.Join(other, "gamma"))
	if err := os.WriteFile(filepath.Join(other, "gamma", "SKILL.md"), []byte("# gamma\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	own := f.link("claude", "gamma")
	if err := os.Symlink(filepath.Join(other, "gamma"), own); err != nil {
		t.Skipf("this machine cannot make links: %v", err)
	}
	f.profiles = config.Skills{Source: "other/skills", Agents: []config.SkillAgent{{Dir: "~/.agents/skills", From: "other/skills", Requires: map[string]string{}}}}
	removed, errs := skills.Retire(&before, f.plan(t), f.home, f.repo)
	if len(errs) > 0 || len(removed) != 4 {
		t.Errorf("Retire removed %v, %v", removed, errs)
	}
	if !linksTo(own, filepath.Join(other, "gamma")) {
		t.Error("a retired folder lost a link into the new source")
	}
	if layout := (skills.Plan{}).Layout(f.repo); layout.Source != "" {
		t.Errorf("the layout of a profile without skills records the source %s", layout.Source)
	}
}
