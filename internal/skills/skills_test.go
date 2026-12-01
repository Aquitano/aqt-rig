package skills_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/Aquitano/aqt-rig/internal/links"
	"github.com/Aquitano/aqt-rig/internal/skills"
)

type fixture struct {
	home, repo, source string
	profiles           skills.Profiles
}

func setup(t *testing.T) *fixture {
	t.Helper()
	f := &fixture{home: t.TempDir(), repo: links.Canonical(t.TempDir())}
	f.source = filepath.Join(f.repo, filepath.FromSlash(skills.Source))
	f.profiles = skills.Profiles{Exclude: map[string][]string{"agents": {"synced"}, "claude": {"synced"}}, Requires: map[string]string{}}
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

func (f *fixture) apply(t *testing.T) skills.Plan {
	t.Helper()
	plan, err := skills.MakePlan(f.home, f.repo, f.profiles, func(string) bool { return false })
	if err != nil {
		t.Fatal(err)
	}
	if errs := skills.Execute(plan); len(errs) > 0 {
		t.Fatal(errs)
	}
	return plan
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
	return ok && links.SamePath(links.Canonical(got), target)
}

func status(plan skills.Plan, agent, skill string) skills.Status {
	for _, a := range plan.Agents {
		for _, s := range a.Skills {
			if a.Name == agent && s.Name == skill {
				return s.Status
			}
		}
	}
	return -1
}

func TestLinksEachSkillAndReplacesTheOldFolderLink(t *testing.T) {
	f := setup(t)
	mkdir(t, filepath.Join(f.home, ".agents"))
	mkdir(t, filepath.Join(f.home, ".claude", "skills"))
	if err := os.Symlink(f.source, filepath.Join(f.home, ".agents", "skills")); err != nil {
		t.Fatal(err)
	}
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
	if _, isLink := links.Target(filepath.Join(f.home, ".agents", "skills")); isLink {
		t.Error("the old folder link is still there")
	}
	if links.Exists(f.link("claude", "gone")) {
		t.Error("a dangling link was kept")
	}
	again, _ := skills.MakePlan(f.home, f.repo, f.profiles, func(string) bool { return false })
	if s := status(again, "claude", "alpha"); s != skills.Linked {
		t.Errorf("second plan says %v, want Linked", s)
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
	f.profiles.Exclude["claude"] = []string{"beta"}
	plan := f.apply(t)
	if s := status(plan, "claude", "alpha"); s != skills.Linked {
		t.Errorf("alpha: %v, want Linked", s)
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
		if agent.Name == "claude" && !agent.Blocked {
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
	f.profiles.Requires["alpha"] = "no-such-command"
	f.profiles.Exclude["claude"] = []string{"synced", "gam*"}
	plan := f.apply(t)
	if s := status(plan, "claude", "alpha"); s != skills.CommandMissing {
		t.Errorf("alpha: %v, want CommandMissing", s)
	}
	if s := status(plan, "claude", "gamma"); s != skills.Excluded {
		t.Errorf("gamma for claude: %v, want Excluded", s)
	}
	if s := status(plan, "agents", "gamma"); s != skills.Linked {
		t.Errorf("gamma for agents: %v, want Linked", s)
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

func TestARealFolderInTheWayIsReportedNeverReplaced(t *testing.T) {
	f := setup(t)
	mkdir(t, f.link("claude", "alpha"))
	plan := f.apply(t)
	if s := status(plan, "claude", "alpha"); s != skills.InTheWay {
		t.Errorf("status %v, want InTheWay", s)
	}
	if _, isLink := links.Target(f.link("claude", "alpha")); isLink {
		t.Error("the local folder was replaced")
	}
	if !linksTo(f.link("claude", "beta"), filepath.Join(f.source, "beta")) || !linksTo(f.link("agents", "alpha"), filepath.Join(f.source, "alpha")) {
		t.Error("one folder in the way stopped the other links")
	}
}

func TestTheSyncedFolderMovesIntoClaudesSkills(t *testing.T) {
	f := setup(t)
	mkdir(t, filepath.Join(f.source, "synced", "note"))
	plan := f.apply(t)
	if plan.Synced == nil || plan.Synced.Blocked {
		t.Fatalf("plan = %+v", plan.Synced)
	}
	if !links.Exists(filepath.Join(f.home, ".claude", "skills", "synced", "note")) || links.Exists(filepath.Join(f.source, "synced")) {
		t.Error("synced did not move")
	}
	mkdir(t, filepath.Join(f.source, "synced"))
	plan = f.apply(t)
	if plan.Synced == nil || !plan.Synced.Blocked || !links.Exists(filepath.Join(f.source, "synced")) {
		t.Errorf("a second synced folder was moved over the first: %+v", plan.Synced)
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
	plan, _ := skills.MakePlan(f.home, f.repo, f.profiles, func(string) bool { return false })
	if s := status(plan, "claude", "alpha"); s != skills.Linked {
		t.Errorf("status %v, want Linked", s)
	}
	f.profiles.Exclude["claude"] = []string{"alpha"}
	f.apply(t)
	if links.Exists(f.link("claude", "alpha")) || !links.Exists(filepath.Join(f.source, "alpha", "SKILL.md")) {
		t.Error("the stale junction was not removed, or its target went with it")
	}
}
