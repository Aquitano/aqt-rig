package sync_test

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Aquitano/aqt-rig/internal/config"
	"github.com/Aquitano/aqt-rig/internal/state"
	"github.com/Aquitano/aqt-rig/internal/status"
	"github.com/Aquitano/aqt-rig/internal/sync"
)

// Each test is the scenario of sim/sim.py with the same name, and each check is one of its
// checks, with the model's promise as the message.

func Test_s01_edit_travels(t *testing.T) {
	m := setup(t)
	m.pc.write(ownA, "line1\nline2 own-a PC\nline3\n")
	m.rounds(2)
	if m.devbox.read(ownA) != m.pc.read(ownA) || !m.sameHead() {
		t.Error("an own-skill edit on the pc reaches mac and devbox")
	}
	before := []string{m.pc.head(), m.mac.head(), m.devbox.head()}
	m.rounds(2)
	if after := []string{m.pc.head(), m.mac.head(), m.devbox.head()}; !reflect.DeepEqual(before, after) {
		t.Error("further runs create no commits")
	}
}

func Test_s02_quiet_period(t *testing.T) {
	pc := setup(t).pc
	pc.writeAged(ownA, "half written\n", 5*time.Second)
	first := pc.sync()
	if len(first.Committed) > 0 || !slices.Contains(waitingPaths(first), ownA) {
		t.Errorf("a skill edited seconds ago is not committed: %+v", first)
	}
	pc.write(ownA, "finished\n")
	pc.writeAged(skills+"/own-a/notes.md", "still typing\n", 5*time.Second)
	if second := pc.sync(); len(second.Committed) > 0 {
		t.Error("one fresh file holds the whole skill back")
	}
	pc.write(skills+"/own-a/notes.md", "done\n")
	if third := pc.sync(); !reflect.DeepEqual(skillNames(third.Committed), []string{"own-a"}) || third.Pushed == 0 {
		t.Errorf("once quiet, the skill is committed and pushed: %+v", third)
	}
}

func Test_s03_copied_skills(t *testing.T) {
	m := setup(t)
	m.pc.write(copied, "half-done upstream update\n")
	m.pc.write(skills+"/copied/feedback.md", "agent note\n")
	result := m.pc.sync()
	if len(result.Committed) > 0 || result.Pushed > 0 || len(result.Waiting) != 2 {
		t.Errorf("a skill listed in the manifest is never committed by sync: %+v", result)
	}
	m.mac.write(copied, "proper update from upstream\n")
	m.mac.commitAll("feat(skills): bump copied")
	m.mac.git("push", "-q", "origin", "main")
	before := m.pc.snapshot()
	result = m.pc.sync()
	if result.State != state.SyncBlocked || m.pc.snapshot() != before {
		t.Errorf("an incoming update to a file with a local edit blocks, tree untouched: %s", reason(result))
	}
}

func Test_s04_conflict_and_resolution(t *testing.T) {
	m := setup(t)
	m.pc.write(ownA, "line1\nline2 own-a PC\nline3\n")
	m.mac.write(ownA, "line1\nline2 own-a MAC\nline3\n")
	m.pc.sync()
	result := m.mac.sync()
	if result.State != state.SyncConflict || !slices.Contains(result.Reason.Files, ownA) {
		t.Errorf("the second machine reports a conflict and names the file: %s", reason(result))
	}
	if m.mac.markers() != 0 || m.mac.mergeOpen() {
		t.Error("no conflict markers, no merge left in progress")
	}
	if !strings.Contains(m.mac.git("show", "HEAD:"+ownA), "MAC") {
		t.Error("its own version is safe in a local commit")
	}
	m.pc.write(ownB, "own-b PC\n")
	m.mac.write(skills+"/own-b/extra.md", "mac extra\n")
	m.rounds(1)
	if m.mac.read(ownB) == "own-b PC\n" || m.devbox.exists(skills+"/own-b/extra.md") {
		t.Error("while it lasts, the machine neither receives nor pushes")
	}
	_ = m.mac.tryGit("merge", "--no-edit", "@{u}")
	if mid := m.mac.sync(); mid.State != state.SyncBlocked || len(mid.Committed) > 0 {
		t.Errorf("a sync during the open merge touches nothing: %s", reason(mid))
	}
	m.mac.write(ownA, "line1\nline2 own-a PC and MAC\nline3\n")
	m.mac.commitAll("merge: resolve own-a")
	m.rounds(2)
	if !m.sameHead() || !strings.Contains(m.devbox.read(ownA), "PC and MAC") {
		t.Error("after the resolution all three converge")
	}
}

func Test_s05_push_rule(t *testing.T) {
	m := setup(t)
	pc := m.pc
	pc.write("zshrc", "alias v2\n")
	pc.commitAll("chore: zshrc")
	pc.write(ownA, "own-a PC\n")
	result := pc.sync()
	remoteHas := strings.Contains(pc.git("show", "origin/main:"+ownA), "own-a PC")
	if result.Pushed > 0 || result.Held != 2 || remoteHas {
		t.Errorf("a commit outside skills is never pushed by sync: %+v", result)
	}
	if pc.read(ownA) != "own-a PC\n" || remoteHas {
		t.Error("consequence: this machine's skill edits wait behind it")
	}
	pc.git("push", "-q", "origin", "main")
	m.rounds(2)
	if !m.sameHead() {
		t.Error("after the owner pushes, everything converges")
	}
}

func Test_s06_blocked_states(t *testing.T) {
	pc := setup(t).pc
	pc.write(ownA, "own-a PC\n")
	pc.git("checkout", "-q", "-b", "wip")
	before := pc.snapshot()
	if result := pc.sync(); result.State != state.SyncBlocked || result.Reason == nil || result.Reason.Code != state.ReasonNotOnBranch || pc.snapshot() != before {
		t.Errorf("on another branch: nothing committed, nothing touched: %s", reason(result))
	}
	pc.git("checkout", "-q", "--detach", "main")
	before = pc.snapshot()
	if result := pc.sync(); result.State != state.SyncBlocked || result.Reason == nil || result.Reason.Code != state.ReasonDetached || pc.snapshot() != before {
		t.Errorf("detached HEAD: nothing touched: %s", reason(result))
	}
	pc.git("checkout", "-q", "main")
	pc.git("branch", "--unset-upstream")
	before = pc.snapshot()
	if result := pc.sync(); result.State != state.SyncBlocked || result.Reason == nil || result.Reason.Code != state.ReasonNoUpstream || pc.snapshot() != before {
		t.Errorf("no upstream: nothing touched: %s", reason(result))
	}
}

func Test_s07_offline(t *testing.T) {
	m := setup(t)
	pc := m.pc
	url := pc.git("remote", "get-url", "origin")
	pc.git("remote", "set-url", "origin", filepath.Join(m.base, "nowhere.git"))
	pc.write(ownA, "own-a offline\n")
	if result := pc.sync(); result.State != state.SyncOffline || !reflect.DeepEqual(skillNames(result.Committed), []string{"own-a"}) {
		t.Errorf("without network the state is offline, the edit is committed locally: %+v", result)
	}
	pc.git("remote", "set-url", "origin", url)
	m.rounds(2)
	if m.devbox.read(ownA) != "own-a offline\n" {
		t.Error("back online it is pushed and arrives")
	}
}

func Test_s08_two_at_once(t *testing.T) {
	m := setup(t)
	m.pc.write(ownA, "own-a PC\n")
	m.mac.write(ownB, "own-b MAC\n")
	m.devbox.write(skills+"/new-skill/SKILL.md", "from devbox\n")
	m.rounds(3)
	if !m.sameHead() || m.pc.read(skills+"/new-skill/SKILL.md") != "from devbox\n" {
		t.Error("three machines editing different skills converge")
	}
	count := m.pc.git("rev-list", "--count", "HEAD")
	m.rounds(2)
	if count != m.pc.git("rev-list", "--count", "HEAD") {
		t.Error("no merge ping-pong afterwards")
	}
	if !m.pc.linked("new-skill") {
		t.Error("the new skill is linked on the pc")
	}
}

func Test_s09_delete_skill(t *testing.T) {
	m := setup(t)
	m.pc.remove(skills + "/own-b")
	m.pc.settle(skills)
	m.rounds(2)
	if m.devbox.exists(ownB) || m.devbox.linked("own-b") {
		t.Error("a skill deleted on one machine disappears everywhere, links included")
	}
}

func Test_s10_local_edit_no_overlap(t *testing.T) {
	m := setup(t)
	m.mac.write("zshrc", "alias local wip\n")
	m.pc.write(ownA, "own-a PC\n")
	m.pc.sync()
	result := m.mac.sync()
	if result.State != state.SyncOK || m.mac.read(ownA) != "own-a PC\n" || m.mac.read("zshrc") != "alias local wip\n" {
		t.Errorf("an uncommitted edit elsewhere does not stop the update and is kept: %s", reason(result))
	}
}

func Test_s11_generated_files(t *testing.T) {
	m := setup(t)
	dev, pc := m.devbox, m.pc
	dev.writeHome("settings.json", `{"model":"sonnet","env":{"TIMEOUT":"120000"},"theme":"light"}`)
	dev.writeHome("gitconfig", "[user]\n  name = me\n[credential]\n  helper = gh\n")
	dev.apply()
	if !dev.printed("settings.json: changed by an app, kept") || dev.setting("model") != "sonnet" {
		t.Errorf("an app edit with an unchanged template is kept:\n%s", strings.Join(dev.lines, "\n"))
	}
	pc.write(template, `{"model": "opus", "env": {"TIMEOUT": "600000", "NEW": "1"}, "theme": "dim"}`)
	pc.write("common/gitconfig.template", "[user]\n  name = me\n[pull]\n  rebase = true\n")
	pc.commitAll("feat: settings")
	pc.git("push", "-q", "origin", "main")
	dev.sync()
	env, _ := dev.setting("env").(map[string]any)
	if !reflect.DeepEqual(env, map[string]any{"TIMEOUT": "600000", "NEW": "1"}) || dev.setting("model") != "sonnet" {
		t.Errorf("template change arrives on a machine whose file an app edited: %s", dev.readHome("settings.json"))
	}
	if dev.setting("theme") != "light" || !dev.printed("both changed theme") {
		t.Errorf("a key both changed keeps the app value and is reported:\n%s", strings.Join(dev.lines, "\n"))
	}
	waiting := "gitconfig: changed outside aqt-rig, kept; a template update waits"
	if !dev.printed(waiting) || !strings.Contains(dev.readHome("gitconfig"), "credential") {
		t.Errorf("a non-JSON file both changed is kept and reported as waiting:\n%s", strings.Join(dev.lines, "\n"))
	}
	merged := dev.readHome("settings.json")
	dev.apply()
	if dev.readHome("settings.json") != merged || !dev.printed(waiting) {
		t.Error("a second apply changes nothing and still reports the waiting file")
	}
	m.mac.sync()
	if m.mac.setting("theme") != "dim" || !strings.Contains(m.mac.readHome("gitconfig"), "rebase") {
		t.Error("a machine with untouched files just gets the new template")
	}
}

func Test_s12_apply_retry(t *testing.T) {
	m := setup(t)
	dev := m.devbox
	dev.writeHome("FAIL_STEP", "x")
	m.pc.write(ownA, "own-a PC\n")
	m.pc.sync()
	first, second := dev.sync(), dev.sync()
	if first.Apply == nil || !reflect.DeepEqual(first.Apply.Failed, []string{"flaky"}) || second.Apply == nil {
		t.Errorf("a failed step is retried on the next run although nothing new arrived: %+v, %+v", first.Apply, second.Apply)
	}
	if err := os.Remove(dev.homeFile("FAIL_STEP")); err != nil {
		t.Fatal(err)
	}
	third, fourth := dev.sync(), dev.sync()
	if third.Apply == nil || len(third.Apply.Failed) > 0 || fourth.Apply != nil {
		t.Errorf("once it passes, apply stops re-running: %+v, %+v", third.Apply, fourth.Apply)
	}
}

func Test_s13_push_race(t *testing.T) {
	m := setup(t)
	m.pc.write(ownA, "own-a PC\n")
	m.mac.write(ownB, "own-b MAC\n")
	m.mac.git("fetch", "-q")
	m.pc.sync()
	mac := m.mac
	mac.git("add", "-A", "--", skills+"/own-b")
	mac.git("commit", "-qm", "sync: skills from mac", "--", skills+"/own-b")
	rejected := mac.tryGit("push", "-q", "origin", "main") != nil
	result := mac.sync()
	if !rejected || result.Pushed == 0 || result.State != state.SyncOK {
		t.Errorf("a rejected push is healed by the next run: rejected %v, %+v", rejected, result)
	}
}

func Test_s14_staged_file_stays_out(t *testing.T) {
	pc := setup(t).pc
	pc.write("zshrc", "alias staged\n")
	pc.git("add", "zshrc")
	pc.write(ownA, "own-a PC\n")
	pc.sync()
	files := strings.Split(pc.git("show", "--format=", "--name-only", "HEAD"), "\n")
	if !reflect.DeepEqual(files, []string{ownA}) || !strings.Contains(pc.git("diff", "--cached", "--name-only"), "zshrc") {
		t.Errorf("a staged file outside skills is not swept into the sync commit: %v", files)
	}
}

func Test_s15_upstream_deletes_edited_skill(t *testing.T) {
	m := setup(t)
	m.pc.remove(skills + "/own-b")
	m.pc.settle(skills)
	m.pc.sync()
	m.mac.write(ownB, "mac keeps editing own-b\n")
	result := m.mac.sync()
	if result.State != state.SyncConflict || m.mac.read(ownB) != "mac keeps editing own-b\n" || m.mac.markers() != 0 {
		t.Errorf("delete on one machine, edit on another: reported as a conflict, the edit survives: %s", reason(result))
	}
}

func Test_s16_hand_merge_is_held(t *testing.T) {
	m := setup(t)
	pc, mac := m.pc, m.mac
	pc.write(ownA, "own-a PC\n")
	pc.sync()
	mac.write(ownB, "own-b MAC\n")
	mac.commitAll("skill")
	mac.git("fetch", "-q")
	mac.git("merge", "--no-commit", "--no-ff", "@{u}")
	mac.write("zshrc", "alias changed inside the merge\n")
	mac.commitAll("merge by hand, with a zshrc change")
	result := mac.sync()
	if result.Pushed > 0 || result.Held == 0 || strings.Contains(mac.git("show", "origin/main:zshrc"), "inside the merge") {
		t.Errorf("a merge commit that also changes a file outside skills is not pushed: %+v", result)
	}
}

func Test_s17_cut_off_runs(t *testing.T) {
	m := setup(t)
	pc, mac, dev := m.pc, m.mac, m.devbox
	pc.write(ownA, "own-a PC\n")
	pc.git("add", "-A", "--", skills)
	pc.git("commit", "-qm", "sync: skills from pc", "--", skills)
	if pc.sync().Pushed == 0 {
		t.Error("cut off after the commit: the next run pushes it")
	}
	dev.git("fetch", "-q")
	dev.git("merge", "-q", "--ff-only", "@{u}")
	if dev.sync().Apply == nil {
		t.Error("cut off after the update, before apply: the next run applies")
	}
	mac.write(ownB, "own-b MAC\n")
	result := mac.sync()
	parents := len(strings.Fields(mac.git("rev-list", "--parents", "-n", "1", "HEAD"))) - 1
	if result.State != state.SyncOK || parents != 2 || mac.mergeOpen() {
		t.Errorf("sync's own merge never opens a merge in the working tree: %s, %d parents", reason(result), parents)
	}
}

func Test_s18_copied_commit_held(t *testing.T) {
	pc := setup(t).pc
	pc.write(copied, "locally committed copied skill\n")
	pc.commitAll("wip: copied skill")
	if result := pc.sync(); result.Pushed > 0 || result.Held != 1 {
		t.Errorf("a hand-made commit to a copied skill is not pushed by sync: %+v", result)
	}
}

func Test_s19_ownership_changes_upstream(t *testing.T) {
	m := setup(t)
	pc, mac := m.pc, m.mac
	pc.write(ownA, "local edit before the manifest changed\n")
	mac.write(manifest, `{"sources": [{"skills": {"copied": "skills/copied", "own-a": "skills/own-a"}}]}`)
	mac.commitAll("chore: mark own-a copied")
	mac.git("push", "-q", "origin", "main")
	result := pc.sync()
	if result.Pushed > 0 || strings.Contains(pc.git("show", "origin/main:"+ownA), "local edit") {
		t.Errorf("a skill that upstream has just listed as copied is not pushed: %+v", result)
	}
}

func Test_s20_staged_version_kept(t *testing.T) {
	pc := setup(t).pc
	pc.write(ownA, "staged version\n")
	pc.git("add", "--", ownA)
	pc.write(ownA, "unfinished second version\n")
	result := pc.sync()
	if pc.git("show", ":"+ownA) != "staged version" || len(result.Committed) > 0 {
		t.Errorf("a skill with a staged version is left alone: %+v", result)
	}
}

func Test_s21_fresh_deletion_waits(t *testing.T) {
	pc := setup(t).pc
	pc.remove(ownB)
	first := pc.sync()
	stillThere := pc.tryGit("cat-file", "-e", "origin/main:"+ownB) == nil
	if !stillThere || len(first.Committed) > 0 {
		t.Errorf("a deletion made seconds ago is not committed: %+v", first)
	}
	pc.settle(skills)
	if second := pc.sync(); !reflect.DeepEqual(skillNames(second.Committed), []string{"own-b"}) || second.Pushed == 0 {
		t.Errorf("once quiet, the deletion is committed and pushed: %+v", second)
	}
}

func Test_s22_path_collision(t *testing.T) {
	m := setup(t)
	pc, mac := m.pc, m.mac
	mac.write("newcfg", "untracked file\n")
	pc.write("newcfg/settings.json", "{}\n")
	pc.commitAll("feat: add config directory")
	pc.git("push", "-q", "origin", "main")
	before := mac.snapshot()
	result := mac.sync()
	if result.State != state.SyncBlocked || mac.state().Sync.Last.State != state.SyncBlocked || mac.snapshot() != before {
		t.Errorf("git refusing the update is recorded as blocked, tree untouched: %s", reason(result))
	}
}

func Test_s23_push_keeps_failing(t *testing.T) {
	m := setup(t)
	pc := m.pc
	pc.git("remote", "set-url", "--push", "origin", filepath.Join(m.base, "missing.git"))
	pc.write(ownA, "cannot publish\n")
	var result state.SyncResult
	for range 3 {
		result = pc.sync()
	}
	if result.State != state.SyncPushFailed {
		t.Errorf("a push that keeps failing is not recorded as ok: %s", reason(result))
	}
}

func Test_s24_draft_template(t *testing.T) {
	pc := setup(t).pc
	pc.writeAged(template, `{"model": "draft"}`, 0)
	pc.write(ownA, "own skill edit\n")
	result := pc.sync()
	if pc.setting("model") != "opus" || result.Apply == nil || !slices.Contains(result.Apply.HeldBack, template) || !pc.printed("uncommitted") {
		t.Errorf("a timer run does not render a template with uncommitted changes: %+v\n%s", result.Apply, strings.Join(pc.lines, "\n"))
	}
	pc.apply()
	if pc.setting("model") != "draft" {
		t.Error("a run from the terminal does render it")
	}
}

func Test_s25_broken_live_json(t *testing.T) {
	m := setup(t)
	pc, mac := m.pc, m.mac
	mac.writeHome("settings.json", `{"model":`)
	pc.write(template, `{"model": "updated"}`)
	pc.commitAll("feat: update template")
	pc.git("push", "-q", "origin", "main")
	mac.sync()
	if mac.readHome("settings.json") != `{"model":` || mac.state().Apply == nil || len(mac.state().Apply.Failed) == 0 {
		t.Error("a half-written settings file is kept and the failure is recorded")
	}
	mac.writeHome("settings.json", settings)
	again := mac.sync()
	if again.Apply == nil || mac.setting("model") != "updated" {
		t.Error("once the file is valid again the next run applies the template")
	}
}

func Test_s26_json_types(t *testing.T) {
	pc := setup(t).pc
	pc.write(template, `{"value": 1}`)
	pc.commitAll("feat: value 1")
	pc.sync()
	pc.writeHome("settings.json", `{"value": true}`)
	pc.write(template, `{"value": 2}`)
	pc.commitAll("feat: value 2")
	pc.sync()
	if pc.setting("value") != true {
		t.Errorf("true and 1 are different values: the app's true survives: %s", pc.readHome("settings.json"))
	}
}

func Test_s27_busy_index(t *testing.T) {
	pc := setup(t).pc
	pc.write(ownA, "edited while another git command runs\n")
	lock := filepath.Join(pc.repo, ".git", "index.lock")
	if err := os.WriteFile(lock, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	before := pc.snapshot()
	result := pc.sync()
	if result.State != state.SyncError || pc.state().Sync.Last.State != state.SyncError || pc.snapshot() != before {
		t.Errorf("git being busy is saved as an error, never as ok, and nothing changes: %s", reason(result))
	}
	if err := os.Remove(lock); err != nil {
		t.Fatal(err)
	}
	if again := pc.sync(); again.State != state.SyncOK || again.Pushed == 0 {
		t.Errorf("the next run goes through: %s", reason(again))
	}
}

func Test_s28_draft_config(t *testing.T) {
	m := setup(t)
	pc, mac := m.pc, m.mac
	pc.writeAged("common/config.yaml", "install: [half written", 0)
	mac.write(template, `{"model": "updated", "env": {"TIMEOUT": "120000"}, "theme": "dark"}`)
	mac.commitAll("feat: model")
	mac.git("push", "-q", "origin", "main")
	result := pc.sync()
	if pc.setting("model") != "opus" || result.Apply == nil || !slices.Contains(result.Apply.HeldBack, "common/config.yaml") {
		t.Errorf("while a config file is half edited, a timer run renders nothing: %+v", result.Apply)
	}
	pc.git("checkout", "--", "common/config.yaml")
	again := pc.sync()
	if again.Apply == nil || pc.setting("model") != "updated" {
		t.Error("once the edit is gone, the next run catches up although nothing new arrived")
	}
}

func Test_s29_local_only(t *testing.T) {
	pc := setup(t).pc
	pc.git("remote", "remove", "origin")
	pc.write(ownA, "own-a local only\n")
	result := pc.sync()
	if result.State != state.SyncOK || !result.LocalOnly || !reflect.DeepEqual(skillNames(result.Committed), []string{"own-a"}) ||
		result.Pushed > 0 || result.Held > 0 || result.Apply == nil || !pc.printed("local only") {
		t.Errorf("without a remote, own skills are committed and applied, and the run is ok: %+v", result)
	}
	before := pc.head()
	if again := pc.sync(); again.State != state.SyncOK || pc.head() != before || again.Apply != nil {
		t.Errorf("the next run commits and applies nothing: %+v", again)
	}
	pc.git("checkout", "-q", "-b", "wip")
	if result := pc.sync(); result.State != state.SyncBlocked || result.Reason == nil || result.Reason.Code != state.ReasonNotOnBranch {
		t.Errorf("on another branch it is still blocked: %s", reason(result))
	}
	pc.git("checkout", "-q", "main")
	pc.git("remote", "add", "origin", pc.w.remote)
	if result := pc.sync(); result.State != state.SyncBlocked || result.Reason == nil || result.Reason.Code != state.ReasonNoUpstream {
		t.Errorf("a remote without an upstream blocks again: %s", reason(result))
	}
	pc.remove(".git")
	pc.git("init", "-q")
	result = pc.sync()
	if result.State != state.SyncOK || len(result.Committed) > 0 || pc.tryGit("rev-parse", "-q", "--verify", "HEAD") == nil ||
		!pc.printed("not committed before the first commit") {
		t.Errorf("before the first commit, sync commits nothing and the run is ok: %+v\n%s", result, strings.Join(pc.lines, "\n"))
	}
}

func Test_s30_rebuilt_lock_in_the_way(t *testing.T) {
	m := typeScript(t)
	system, _ := config.CurrentOS()
	rebuiltOnMac := func() {
		m.mac.write("rig.ts", m.mac.read("rig.ts")+"// edited\n")
		m.mac.commitAll("feat: rig.ts without a build")
		m.mac.git("push", "-q", "origin", "main")
		m.mac.build(system)
	}
	incomingLockChange := func() {
		m.pc.git("pull", "-q", "--ff-only")
		m.pc.write("rig.ts", m.pc.read("rig.ts")+"// from pc\n")
		m.pc.build(system)
		m.pc.commitAll("feat: rig.ts and its lock file from pc")
		m.pc.git("push", "-q", "origin", "main")
	}

	rebuiltOnMac()
	incomingLockChange()
	predicted := m.mac.syncWith(sync.Options{DryRun: true})
	if predicted.State == state.SyncBlocked || !m.mac.printed("would put back rig.lock.yaml from HEAD") {
		t.Errorf("a dry run predicts the lock file is put back: %s", reason(predicted))
	}
	result := m.mac.sync()
	if result.State != state.SyncOK || !strings.HasSuffix(m.mac.read("rig.ts"), "// from pc\n") || !m.mac.printed("put back rig.lock.yaml from HEAD, since a build nobody committed was in the way") {
		t.Errorf("a fresh, unstaged lock file in the way is put back and the update goes ahead: %s", reason(result))
	}
	if m.mac.git("status", "--porcelain", "--", "rig.lock.yaml") != "" {
		t.Error("the lock file is HEAD's afterwards")
	}

	rebuiltOnMac()
	m.mac.git("add", "rig.lock.yaml")
	incomingLockChange()
	if result := m.mac.sync(); result.State != state.SyncBlocked {
		t.Errorf("a staged lock file stays and blocks: %s", reason(result))
	}
	m.mac.git("reset", "-q", "--", "rig.lock.yaml")

	m.mac.write("rig.lock.yaml", "built from something else\n")
	if result := m.mac.sync(); result.State != state.SyncBlocked {
		t.Errorf("a stale lock file stays and blocks: %s", reason(result))
	}

	m.mac.build(system)
	m.mac.write("zshrc", "alias mac edit\n")
	m.pc.git("pull", "-q", "--ff-only")
	m.pc.write("zshrc", "alias pc edit\n")
	m.pc.commitAll("feat: zshrc from pc")
	m.pc.git("push", "-q", "origin", "main")
	if result := m.mac.sync(); result.State != state.SyncBlocked || m.mac.git("status", "--porcelain", "--", "rig.lock.yaml") == "" {
		t.Errorf("with another local edit in the way, sync blocks and leaves the lock file alone: %s", reason(result))
	}

	m.mac.git("checkout", "-q", "--", "zshrc", "rig.lock.yaml")
	m.mac.git("pull", "-q", "--ff-only")
	m.mac.git("rm", "-q", "--cached", "rig.lock.yaml")
	m.mac.git("commit", "-q", "-m", "chore: stop tracking the lock file")
	m.mac.git("push", "-q", "origin", "main")
	m.mac.build(system)
	m.pc.git("pull", "-q", "--ff-only")
	m.pc.write("rig.ts", m.pc.read("rig.ts")+"// tracked again\n")
	m.pc.build(system)
	m.pc.git("add", "-f", "rig.ts", "rig.lock.yaml")
	m.pc.commitAll("chore: track the lock file again")
	m.pc.git("push", "-q", "origin", "main")
	predicted = m.mac.syncWith(sync.Options{DryRun: true})
	if result := m.mac.sync(); result.State != state.SyncBlocked || predicted.State != state.SyncBlocked {
		t.Errorf("an untracked lock file in the way blocks, and the dry run says so: %s, predicted %s", reason(result), reason(predicted))
	}
}

func Test_s31_local_lock(t *testing.T) {
	w := localTypeScript(t)
	pc, mac, dev := w.pc, w.mac, w.devbox
	dev.noRuntime = true
	system, _ := config.CurrentOS()
	fresh := func(m *machine) bool {
		status, err := config.CheckLock(m.repo)
		return err == nil && status.State == config.LockFresh
	}
	linked := func(m *machine) bool {
		_, err := os.Lstat(m.homeFile("a.conf"))
		return err == nil
	}
	pc.sync()
	mac.sync()
	if !fresh(mac) || !mac.exists(config.LocalLockFile) || !linked(mac) || len(mac.state().Apply.HeldBack) > 0 {
		t.Errorf("a machine with a runtime builds its own lock file and applies: %+v\n%s", mac.state().Apply, strings.Join(mac.lines, "\n"))
	}
	if tracked := pc.git("ls-files", "--", config.LocalLockFile, config.LockFile); tracked != "" {
		t.Errorf("the lock file is never tracked: %s", tracked)
	}

	pc.write("rig.ts", "// profiles from pc\n\n\n\n// the end\n")
	pc.commitAll("feat: rig.ts on pc")
	pc.git("push", "-q", "origin", "main")
	mac.write("mods/b.ts", "export const b = 2;\n")
	mac.commitAll("feat: module on mac")
	result := mac.sync()
	if result.State != state.SyncOK || !strings.Contains(mac.read("rig.ts"), "from pc") || !strings.Contains(mac.read("mods/b.ts"), "b = 2") {
		t.Errorf("config edits on two machines merge with plain git: %s", reason(result))
	}
	if !fresh(mac) || result.Apply == nil || len(result.Apply.HeldBack) > 0 {
		t.Errorf("the merged sources are built and applied: %+v", result.Apply)
	}
	mac.git("push", "-q", "origin", "main")
	result = pc.sync()
	if !fresh(pc) || pc.read(config.LocalLockFile) != mac.read(config.LocalLockFile) || result.Apply == nil || len(result.Apply.HeldBack) > 0 {
		t.Errorf("the other machine takes the merge and builds the same lock file: %+v", result.Apply)
	}

	result = dev.sync()
	want := ".rig/rig.lock.yaml is missing and could not be built here: node@26.14.0 is not installed; run mise install node@26.14.0, or set runtime: install: auto in rig.yaml"
	if result.Apply == nil || result.Apply.Stale != want || !slices.Equal(result.Apply.HeldBack, []string{config.LocalLockFile}) || linked(dev) || len(result.Apply.Failed) > 0 {
		t.Errorf("without a runtime the apply holds back with the reason and applies nothing: %+v", result.Apply)
	}
	collected, err := status.Collect(context.Background(), status.Env{Home: dev.home, Repo: dev.repo, OS: system, Profile: "main", Getenv: os.Getenv, Now: time.Now, Brief: true})
	if line := status.Brief(collected, time.Now()); err != nil || line != "aqt-rig: "+want {
		t.Errorf("status --brief says why: %q %v", line, err)
	}
	if again := dev.sync(); again.Apply == nil || again.Apply.Stale != want {
		t.Errorf("every sync tries the build again: %+v", again.Apply)
	}
	dev.noRuntime = false
	if result := dev.sync(); !fresh(dev) || !linked(dev) || result.Apply == nil || len(result.Apply.HeldBack) > 0 {
		t.Errorf("once a runtime is there, the next sync builds and applies: %+v", result.Apply)
	}

	mac.sync()
	mac.remove(config.LocalLockFile)
	if result := mac.sync(); result.Apply == nil || !fresh(mac) {
		t.Errorf("a local lock file that is gone makes the next sync apply and build it: %+v", result.Apply)
	}

	stale := mac.read(config.LocalLockFile)
	mac.write("mods/b.ts", "export const b = 3; // half edited\n")
	pc.write("rig.ts", "// profiles from pc again\n\n\n\n// the end\n")
	pc.commitAll("feat: rig.ts on pc again")
	pc.git("push", "-q", "origin", "main")
	result = mac.sync()
	if mac.read(config.LocalLockFile) != stale || result.Apply == nil || !slices.Contains(result.Apply.HeldBack, "mods/b.ts") {
		t.Errorf("an uncommitted edit of the TypeScript holds back without a build: %+v", result.Apply)
	}
}
