package sync_test

import (
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Aquitano/aqt-rig/internal/apply"
	"github.com/Aquitano/aqt-rig/internal/links"
	"github.com/Aquitano/aqt-rig/internal/rigtest"
	"github.com/Aquitano/aqt-rig/internal/state"
	"github.com/Aquitano/aqt-rig/internal/sync"
	"github.com/Aquitano/aqt-rig/internal/validate"
	"github.com/Aquitano/aqt-rig/internal/values"
)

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
	if !dev.printed("settings.json: put back model, theme, which changed outside aqt-rig") || dev.setting("model") != "opus" || dev.setting("theme") != "dark" {
		t.Errorf("an app edit of an enforced key is put back and named:\n%s", strings.Join(dev.lines, "\n"))
	}
	dev.writeHome("settings.json", `{"model":"sonnet","env":{"TIMEOUT":"120000"},"theme":"light"}`)
	pc.declare(`{"model": "opus", "env": {"TIMEOUT": "600000", "NEW": "1"}, "theme": "dim"}`, "[user]\n  name = me\n[pull]\n  rebase = true\n")
	pc.commitAll("feat: settings")
	pc.git("push", "-q", "origin", "main")
	dev.sync()
	env, _ := dev.setting("env").(map[string]any)
	if !reflect.DeepEqual(env, map[string]any{"TIMEOUT": "600000", "NEW": "1"}) || dev.setting("model") != "opus" || dev.setting("theme") != "dim" {
		t.Errorf("a changed declaration arrives on a machine whose file an app edited, and the app's edits are put back: %s", dev.readHome("settings.json"))
	}
	waiting := "gitconfig: changed outside aqt-rig, kept; an update waits (aqt-rig diff, apply --overwrite '~/gitconfig')"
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
		t.Error("a machine with untouched files just gets the new content")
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

func Test_s24_draft_declaration(t *testing.T) {
	pc := setup(t).pc
	pc.declareAged(0, `{"model": "draft"}`, gitconfig)
	pc.write(ownA, "own skill edit\n")
	result := pc.sync()
	if pc.setting("model") != "opus" || result.Apply == nil || !slices.Contains(result.Apply.HeldBack, module) || !pc.printed("common/rig.ts differs from HEAD") {
		t.Errorf("a timer run does not write a file whose declaration has uncommitted changes: %+v\n%s", result.Apply, strings.Join(pc.lines, "\n"))
	}
	pc.apply()
	if pc.setting("model") != "draft" {
		t.Error("a run from the terminal does write it")
	}
}

func Test_s25_broken_live_json(t *testing.T) {
	m := setup(t)
	pc, mac := m.pc, m.mac
	mac.writeHome("settings.json", `{"model":`)
	pc.declare(`{"model": "updated"}`, gitconfig)
	pc.commitAll("feat: update settings")
	pc.git("push", "-q", "origin", "main")
	mac.sync()
	if mac.readHome("settings.json") != `{"model":` || mac.state().Apply == nil || len(mac.state().Apply.Failed) == 0 {
		t.Error("a half-written settings file is kept and the failure is recorded")
	}
	mac.writeHome("settings.json", settings)
	again := mac.sync()
	if again.Apply == nil || mac.setting("model") != "updated" {
		t.Error("once the file is valid again the next run writes the new content")
	}
}

func Test_s26_json_types(t *testing.T) {
	pc := setup(t).pc
	pc.declare(`{"value": 1}`, gitconfig)
	pc.commitAll("feat: value 1")
	pc.sync()
	pc.writeHome("settings.json", `{"value": true}`)
	pc.declareLocal(`{"value": 2}`, gitconfig)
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
	pc.writeAged("rig.ts", "export default rig({ half written", 0)
	mac.declare(`{"model": "updated", "env": {"TIMEOUT": "120000"}, "theme": "dark"}`, gitconfig)
	mac.commitAll("feat: model")
	mac.git("push", "-q", "origin", "main")
	result := pc.sync()
	if pc.setting("model") != "opus" || result.State != state.SyncError || result.Reason == nil || result.Reason.Code != state.ReasonConfigInvalid {
		t.Errorf("while rig.ts is half edited, a timer run stops before it takes anything in: %s", reason(result))
	}
	pc.git("checkout", "--", "rig.ts")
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

func Test_s31_local_build(t *testing.T) {
	w := setup(t)
	pc, mac, dev := w.pc, w.mac, w.devbox
	dev.buildFails = true
	if mac.setting("model") != "opus" {
		t.Errorf("each machine runs rig.ts itself and applies: %v", mac.setting("model"))
	}
	sonnet, haiku := strings.Replace(settings, "opus", "sonnet", 1), strings.Replace(settings, "opus", "haiku", 1)
	pc.write("rig.ts", pc.read("rig.ts")+"// from pc\n")
	pc.commitAll("feat: rig.ts on pc")
	pc.git("push", "-q", "origin", "main")
	mac.declare(sonnet, gitconfig)
	mac.commitAll("feat: module on mac")
	result := mac.sync()
	if result.State != state.SyncOK || !strings.Contains(mac.read("rig.ts"), "from pc") {
		t.Errorf("config edits on two machines merge with plain git: %s", reason(result))
	}
	if result.Apply == nil || len(result.Apply.HeldBack) > 0 || mac.setting("model") != "sonnet" {
		t.Errorf("the merged sources are built and applied: %+v", result.Apply)
	}
	mac.git("push", "-q", "origin", "main")
	if result = pc.sync(); result.Apply == nil || pc.setting("model") != "sonnet" {
		t.Errorf("the other machine takes the merge and applies it: %+v", result.Apply)
	}

	result = dev.sync()
	if result.State != state.SyncError || result.Reason == nil || result.Reason.Code != state.ReasonConfigInvalid || dev.setting("model") != "opus" {
		t.Errorf("a rig.ts that does not build applies nothing and is a config that is not valid: %s", reason(result))
	}
	if again := dev.sync(); again.Reason == nil || again.Reason.Code != state.ReasonConfigInvalid {
		t.Errorf("every sync runs rig.ts again: %s", reason(again))
	}
	dev.buildFails = false
	if result := dev.sync(); result.Apply == nil || dev.setting("model") != "sonnet" {
		t.Errorf("once rig.ts builds, the next sync applies: %+v", result.Apply)
	}

	mac.declare(haiku, gitconfig)
	pc.write("rig.ts", pc.read("rig.ts")+"// from pc again\n")
	pc.commitAll("feat: rig.ts on pc again")
	pc.git("push", "-q", "origin", "main")
	result = mac.sync()
	if result.Apply == nil || !slices.Contains(result.Apply.HeldBack, module) || mac.setting("model") != "sonnet" {
		t.Errorf("an uncommitted edit of a file rig.ts loads holds the run back: %+v\n%s", result.Apply, strings.Join(mac.lines, "\n"))
	}
}

const signingConfig = "[gpg]\n  format = ssh\n"

// signingWorld is a world where pc declares ~/signing, which holds where GIT_SIGNING_FORMAT is
// ssh, and pushes it. It returns mac, which has not pulled it yet.
func signingWorld(t *testing.T, required string) *machine {
	t.Helper()
	w := setup(t)
	pc := w.pc
	pc.write(".env.schema", "# ---\n\n# @sensitive=false "+required+" @type=enum(ssh, gpg)\nGIT_SIGNING_FORMAT=\n")
	pc.declare(settings, gitconfig, rigtest.File{Target: "~/signing", Text: []any{signingConfig}, When: &rigtest.Cond{Env: "GIT_SIGNING_FORMAT", Is: "ssh"}})
	pc.commitAll("feat: ssh signing")
	pc.git("push", "-q", "origin", "main")
	return w.mac
}

func Test_s32_when_holds(t *testing.T) {
	mac := signingWorld(t, "@optional")
	mac.write(values.Local, "GIT_SIGNING_FORMAT=ssh\n")
	result := mac.sync()
	if result.Apply == nil || mac.readHome("signing") != signingConfig {
		t.Errorf("a file whose condition holds here is written: %+v\n%s", result.Apply, strings.Join(mac.lines, "\n"))
	}
}

func Test_s33_when_does_not_hold(t *testing.T) {
	mac := signingWorld(t, "@optional")
	mac.write(values.Local, "GIT_SIGNING_FORMAT=gpg\n")
	result := mac.sync()
	if _, err := os.Lstat(mac.homeFile("signing")); err == nil || result.Apply == nil || len(result.Apply.Failed) > 0 || !mac.printed("skipped, since") {
		t.Errorf("a file whose condition does not hold here is skipped, and nothing fails: %+v\n%s", result.Apply, strings.Join(mac.lines, "\n"))
	}
	if again := mac.sync(); again.Apply != nil {
		t.Errorf("a skipped file makes no later run apply again: %+v", again.Apply)
	}
}

func Test_s34_when_undecided(t *testing.T) {
	mac := signingWorld(t, "@required")
	result := mac.sync()
	if _, err := os.Lstat(mac.homeFile("signing")); err == nil || result.Apply == nil || len(result.Apply.Failed) > 0 || !mac.printed("waits for GIT_SIGNING_FORMAT") {
		t.Errorf("a condition whose value this machine lacks waits for it: %+v\n%s", result.Apply, strings.Join(mac.lines, "\n"))
	}
	mac.write(values.Local, "GIT_SIGNING_FORMAT=ssh\n")
	if again := mac.sync(); again.Apply == nil || mac.readHome("signing") != signingConfig {
		t.Errorf("once the value is there, the next run writes the file although nothing new arrived: %+v\n%s", again.Apply, strings.Join(mac.lines, "\n"))
	}
}

func Test_s35_when_optional_unset(t *testing.T) {
	mac := signingWorld(t, "@optional")
	result := mac.sync()
	if _, err := os.Lstat(mac.homeFile("signing")); err == nil || result.Apply == nil || len(result.Apply.Failed) > 0 || !mac.printed("skipped, since") || mac.printed("waits for") {
		t.Errorf("a condition on an optional value left unset does not hold, and nothing waits: %+v\n%s", result.Apply, strings.Join(mac.lines, "\n"))
	}
	if again := mac.sync(); again.Apply != nil {
		t.Errorf("an unset optional value makes no later run apply again: %+v", again.Apply)
	}
}

func Test_s36_when_after_step(t *testing.T) {
	w := setup(t)
	pc, mac := w.pc, w.mac
	pc.write(".env.schema", "# ---\n\n# @sensitive=false @required @type=enum(ssh, gpg)\nGIT_SIGNING_FORMAT=\n")
	declared := worldConfig(t, settings, gitconfig, rigtest.File{Target: "~/signing", Text: []any{signingConfig}, When: &rigtest.Cond{Env: "GIT_SIGNING_FORMAT", Is: "ssh"}})
	declared.Modules[0].Install = append(declared.Modules[0].Install, rigtest.Step{
		Name: "signing-format", Check: `grep -qs GIT_SIGNING_FORMAT "$DOTFILES/.env.local"`, Run: `echo GIT_SIGNING_FORMAT=ssh >> "$DOTFILES/.env.local"`,
	})
	files, _, err := rigtest.Files(declared)
	if err != nil {
		t.Fatal(err)
	}
	pc.writeAged(module, string(files[module]), 2*quiet)
	pc.commitAll("feat: a step writes how this machine signs")
	pc.git("push", "-q", "origin", "main")
	result := mac.sync()
	if _, err := os.Lstat(mac.homeFile("signing")); err == nil || result.Apply == nil || !mac.printed("waits for GIT_SIGNING_FORMAT") {
		t.Errorf("a condition whose value a step writes waits on the run that writes it: %+v\n%s", result.Apply, strings.Join(mac.lines, "\n"))
	}
	if again := mac.sync(); again.Apply == nil || mac.readHome("signing") != signingConfig || len(again.Apply.Waiting) > 0 {
		t.Errorf("the next run reads the value the step wrote and holds: %+v\n%s", again.Apply, strings.Join(mac.lines, "\n"))
	}
}

func (m *machine) declareTool(tool map[string]any) {
	m.w.t.Helper()
	m.declare(settings, gitconfig, rigtest.File{Target: "~/tool.json", JSON: tool})
	m.commitAll("feat: tool settings")
	m.git("push", "-q", "origin", "main")
}

func Test_s40_first_apply_keeps_app_keys(t *testing.T) {
	m := setup(t)
	pc, mac := m.pc, m.mac
	mac.writeHome("tool.json", `{"app": {"window": 3}, "telemetry": false}`)
	pc.declareTool(map[string]any{"telemetry": false, "editor": map[string]any{"tab": 2}})
	mac.sync()
	want := map[string]any{"app": map[string]any{"window": 3.0}, "telemetry": false, "editor": map[string]any{"tab": 2.0}}
	if got := mac.homeJSON("tool.json"); !reflect.DeepEqual(got, want) {
		t.Errorf("the first apply on a file that exists adds the profile's keys and touches nothing else: %v", got)
	}
	before := mac.readHome("tool.json")
	mac.apply()
	if mac.readHome("tool.json") != before || !mac.printed("tool.json: up to date") {
		t.Errorf("a second apply changes nothing:\n%s", strings.Join(mac.lines, "\n"))
	}
}

func Test_s41_leaf_in_the_way(t *testing.T) {
	m := setup(t)
	pc, mac := m.pc, m.mac
	mac.writeHome("tool.json", `{"app": 1, "model": "sonnet"}`)
	pc.declareTool(map[string]any{"model": "opus", "added": 1})
	mac.sync()
	want := map[string]any{"app": 1.0, "model": "sonnet", "added": 1.0}
	if got := mac.homeJSON("tool.json"); !reflect.DeepEqual(got, want) || !mac.printed("tool.json: keeps the file's own model") {
		t.Errorf("a leaf the file holds with another value is kept and reported, the others are written: %v\n%s", got, strings.Join(mac.lines, "\n"))
	}
	before := mac.readHome("tool.json")
	mac.apply()
	if mac.readHome("tool.json") != before || !mac.printed("tool.json: keeps the file's own model") || mac.printed("wrote the other keys") {
		t.Errorf("a second apply changes nothing and still reports the kept leaf:\n%s", strings.Join(mac.lines, "\n"))
	}
}

func Test_s42_app_changes_owned_leaf(t *testing.T) {
	m := setup(t)
	pc, dev := m.pc, m.devbox
	dev.writeHome("settings.json", `{"model": "opus", "env": {"TIMEOUT": "1"}, "theme": "dark", "app": "mine"}`)
	pc.declareLocal(`{"model": "opus", "env": {"TIMEOUT": "120000"}, "theme": "dim"}`, gitconfig)
	pc.commitAll("feat: dim theme")
	pc.git("push", "-q", "origin", "main")
	dev.sync()
	env, _ := dev.setting("env").(map[string]any)
	if env["TIMEOUT"] != "1" || dev.setting("theme") != "dim" || !dev.printed("settings.json: changed by an app, kept: env.TIMEOUT") {
		t.Errorf("the app's change to a leaf aqt-rig wrote is kept and reported, the profile's change arrives: %s\n%s", dev.readHome("settings.json"), strings.Join(dev.lines, "\n"))
	}
	if dev.setting("app") != "mine" {
		t.Error("the app's own key is never touched")
	}
}

func Test_s43_removed_line(t *testing.T) {
	m := setup(t)
	pc, mac := m.pc, m.mac
	mac.writeHome("settings.json", `{"model": "opus", "env": {"TIMEOUT": "120000"}, "theme": "light"}`)
	pc.declare(`{"model": "opus", "env": {"TIMEOUT": "120000"}}`, gitconfig)
	pc.commitAll("feat: no theme")
	pc.git("push", "-q", "origin", "main")
	pc.sync()
	if pc.setting("theme") != "dark" || !pc.printed("settings.json: up to date; stopped managing theme, kept in place") {
		t.Errorf("a leaf the profile no longer sets keeps the value aqt-rig wrote: %s\n%s", pc.readHome("settings.json"), strings.Join(pc.lines, "\n"))
	}
	mac.sync()
	if mac.setting("theme") != "light" || !mac.printed("settings.json: up to date; stopped managing theme, kept in place") {
		t.Errorf("one the app changed since keeps the app's value: %s\n%s", mac.readHome("settings.json"), strings.Join(mac.lines, "\n"))
	}
	mac.apply()
	if mac.printed("theme") {
		t.Errorf("a second apply still reports the theme:\n%s", strings.Join(mac.lines, "\n"))
	}
}

func Test_s44_overwrite(t *testing.T) {
	pc := setup(t).pc
	pc.writeHome("settings.json", `{"model": "sonnet", "env": {"TIMEOUT": "120000"}, "theme": "light", "app": "mine"}`)
	pc.declareLocal(`{"model": "opus", "env": {"TIMEOUT": "120000"}}`, gitconfig)
	pc.apply()
	if pc.setting("model") != "sonnet" {
		t.Error("without --overwrite the app's values stay")
	}
	pc.applyWith(apply.Options{Overwrite: []string{"~/settings.json"}})
	want := map[string]any{"model": "opus", "env": map[string]any{"TIMEOUT": "120000"}, "theme": "light", "app": "mine"}
	if got := pc.homeJSON("settings.json"); !reflect.DeepEqual(got, want) {
		t.Errorf("--overwrite takes the profile's value for every leaf it sets and touches no other key; a leaf the app changed after its line went is the app's: %v", got)
	}
}

func Test_s45_overwrite_keeps_what_is_in_the_way(t *testing.T) {
	pc := setup(t).pc
	pc.writeHome("settings.json", `{"model": "opus", "env": {"TIMEOUT": "120000"}, "theme": {"appPreference": 1}}`)
	pc.applyWith(apply.Options{Overwrite: []string{"~/settings.json"}})
	want := map[string]any{"appPreference": 1.0}
	if got := pc.setting("theme"); !reflect.DeepEqual(got, want) || !pc.printed("settings.json: keeps what is in the way of theme; clear it by hand") {
		t.Errorf("--overwrite never removes a leaf at another path: the app's object where the profile sets a leaf stays and is reported: %v\n%s", got, strings.Join(pc.lines, "\n"))
	}
}

func Test_s46_deleted_file(t *testing.T) {
	pc := setup(t).pc
	if err := os.Remove(pc.homeFile("settings.json")); err != nil {
		t.Fatal(err)
	}
	pc.apply()
	want := map[string]any{"model": "opus", "env": map[string]any{"TIMEOUT": "120000"}, "theme": "dark"}
	if got := pc.homeJSON("settings.json"); !reflect.DeepEqual(got, want) || !pc.printed("settings.json: created") {
		t.Errorf("a file aqt-rig wrote key by key that the owner deleted is created again from what the profile wants: %v\n%s", got, strings.Join(pc.lines, "\n"))
	}
}

func Test_s49_created_file_goes(t *testing.T) {
	m := setup(t)
	pc, mac := m.pc, m.mac
	mac.writeHome("other.json", `{"app": 1}`)
	pc.declare(settings, gitconfig, rigtest.File{Target: "~/tool.json", JSON: map[string]any{"added": 1}}, rigtest.File{Target: "~/other.json", JSON: map[string]any{"added": 1}})
	pc.commitAll("feat: tool settings")
	pc.git("push", "-q", "origin", "main")
	mac.sync()
	if got := mac.homeJSON("tool.json"); !reflect.DeepEqual(got, map[string]any{"added": 1.0}) {
		t.Fatalf("a file written key by key that did not exist is created: %v\n%s", got, strings.Join(mac.lines, "\n"))
	}
	pc.declare(settings, gitconfig)
	pc.commitAll("feat: no tool settings")
	pc.git("push", "-q", "origin", "main")
	mac.sync()
	if got := mac.homeJSON("tool.json"); !reflect.DeepEqual(got, map[string]any{"added": 1.0}) || !mac.printed("tool.json: up to date; stopped managing added, kept in place") {
		t.Errorf("a JSON file aqt-rig created stays with its keys once their lines go: %v\n%s", got, strings.Join(mac.lines, "\n"))
	}
	if got := mac.homeJSON("other.json"); !reflect.DeepEqual(got, map[string]any{"app": 1.0, "added": 1.0}) {
		t.Errorf("a file that existed before stays with what it holds: %v", got)
	}
	if _, ok, _ := state.Open(mac.home).Records("~/tool.json"); ok {
		t.Error("the records of the released keys are left")
	}
}

func Test_s47_sync_gives_back(t *testing.T) {
	m := setup(t)
	pc, mac := m.pc, m.mac
	mac.writeHome("tool.json", `{"app": 1, "cache": "~/mine"}`)
	pc.declareTool(map[string]any{"cache": "~/new", "added": 1})
	mac.sync()
	want := map[string]any{"app": 1.0, "cache": "~/mine", "added": 1.0}
	if got := mac.homeJSON("tool.json"); !reflect.DeepEqual(got, want) {
		t.Errorf("an unattended sync writes what nothing holds and keeps a value in the way: %v", got)
	}
	pc.declare(settings, gitconfig)
	pc.commitAll("feat: no tool settings")
	pc.git("push", "-q", "origin", "main")
	result := mac.sync()
	if got := mac.homeJSON("tool.json"); !reflect.DeepEqual(got, want) || result.State != state.SyncOK || !mac.printed("tool.json: up to date; stopped managing added, kept in place") {
		t.Errorf("after a pull removed the lines, an unattended sync stops managing the keys and leaves every value: %v, %s\n%s", got, reason(result), strings.Join(mac.lines, "\n"))
	}
	if _, ok, _ := state.Open(mac.home).Records("~/tool.json"); ok {
		t.Error("and no record is left")
	}
}

const toolDoc = "{\n  \"editor\": {\n    \"tab\": 2\n  },\n  \"theme\": \"dark\"\n}\n"

// twowayWorld is a world where pc links ~/zshrc to common/zshrc, marked sync: true, and every
// machine has synced it.
func twowayWorld(t *testing.T) *world {
	t.Helper()
	w := setup(t)
	pc := w.pc
	pc.write("common/zshrc", "alias v1\n")
	declared := worldConfig(t, settings, gitconfig)
	declared.Modules[0].Link, declared.Modules[0].LinkSync = rigtest.Paths{{"~/zshrc", "zshrc"}}, true
	files, _, err := rigtest.Files(declared)
	if err != nil {
		t.Fatal(err)
	}
	pc.write(module, string(files[module]))
	pc.commitAll("feat: files that travel")
	pc.git("push", "-q", "origin", "main")
	for _, m := range w.all() {
		m.sync()
	}
	return w
}

func committedFile(result state.SyncResult, path string) bool {
	return slices.ContainsFunc(result.Committed, func(c state.Commit) bool { return c.File == path })
}

func Test_s51_marked_link_travels(t *testing.T) {
	w := twowayWorld(t)
	pc, mac := w.pc, w.mac
	pc.write("common/zshrc", "alias v2 from pc\n")
	result := pc.sync()
	if !committedFile(result, "common/zshrc") || result.Pushed == 0 || pc.git("log", "-1", "--format=%s") != "chore(files): sync common/zshrc from pc" {
		t.Errorf("a change to a marked link's source is committed after the quiet period and pushed: %+v, %s\n%s", result.Committed, reason(result), strings.Join(pc.lines, "\n"))
	}
	mac.sync()
	if got := mac.readHome("zshrc"); got != "alias v2 from pc\n" {
		t.Errorf("and reaches the other machine through its link: %q", got)
	}
}

func Test_s52_marked_link_quiet(t *testing.T) {
	w := twowayWorld(t)
	pc := w.pc
	pc.writeAged("common/zshrc", "alias half typed\n", 0)
	result := pc.sync()
	waits := slices.Contains(result.Waiting, state.Waiting{Path: "common/zshrc", Why: state.WaitQuiet})
	if committedFile(result, "common/zshrc") || !waits || result.Pushed != 0 {
		t.Errorf("a marked file changed within the quiet period is not committed: %+v, %+v", result.Committed, result.Waiting)
	}
	if !slices.ContainsFunc(pc.lines, func(line string) bool {
		return strings.Contains(line, "1 file marked sync: true and changed within the quiet period")
	}) {
		t.Errorf("and sync names it a marked file, not a file of own skills:\n%s", strings.Join(pc.lines, "\n"))
	}
}

// markedFolderWorld is a world where pc links ~/gitdir to the folder common/git, marked sync:
// true, and, when inside is set, ~/tool.json to common/git/tool.json, marked too, and every
// machine has synced it.
func markedFolderWorld(t *testing.T, inside bool) *world {
	t.Helper()
	w := setup(t)
	pc := w.pc
	pc.write("common/git/tool.json", toolDoc)
	pc.write("common/git/ignore", "*.log\n")
	declared := worldConfig(t, settings, gitconfig)
	declared.Modules[0].Link, declared.Modules[0].LinkSync = rigtest.Paths{{"~/gitdir", "git"}}, true
	if inside {
		declared.Modules[0].Link = append(declared.Modules[0].Link, [2]string{"~/tool.json", "git/tool.json"})
	}
	files, _, err := rigtest.Files(declared)
	if err != nil {
		t.Fatal(err)
	}
	pc.write(module, string(files[module]))
	pc.commitAll("feat: a marked folder")
	pc.git("push", "-q", "origin", "main")
	for _, m := range w.all() {
		m.sync()
	}
	return w
}

func Test_s60_one_mark_per_path(t *testing.T) {
	w := markedFolderWorld(t, true)
	pc := w.pc
	if problems := validate.Check(pc.repo); !slices.ContainsFunc(problems, func(p validate.Problem) bool {
		return strings.Contains(p.String(), "link ~/tool.json: marks common/git/tool.json with sync: true, and link ~/gitdir")
	}) {
		t.Errorf("the build refuses a repo path under two marks: %v", problems)
	}
	pc.write("common/git/ignore", "*.log\n*.tmp\n")
	result := pc.sync()
	if committedFile(result, "common/git") || !slices.ContainsFunc(result.Waiting, func(w state.Waiting) bool { return w.Path == "common/git/ignore" }) || result.Pushed != 0 {
		t.Errorf("a repo path under two marks is under neither, so sync commits nothing of it: %+v, %+v\n%s", result.Committed, result.Waiting, strings.Join(pc.lines, "\n"))
	}
}

// A marked folder that holds a staged file with a change on top waits, and sync leaves the
// index as the owner left it.
func TestAMarkedFolderWithAStagedFileWaits(t *testing.T) {
	w := markedFolderWorld(t, false)
	pc := w.pc
	pc.write("common/git/tool.json", strings.Replace(toolDoc, "dark", "staged", 1))
	pc.git("add", "common/git/tool.json")
	pc.write("common/git/tool.json", strings.Replace(toolDoc, "dark", "unfinished", 1))
	pc.write("common/git/ignore", "*.log\n*.tmp\n")
	index := pc.git("ls-files", "--stage")
	head := pc.head()
	result := pc.sync()
	waits := slices.Contains(result.Waiting, state.Waiting{Path: "common/git/tool.json", Why: state.WaitStaged}) && slices.Contains(result.Waiting, state.Waiting{Path: "common/git/ignore", Why: state.WaitStaged})
	if committedFile(result, "common/git") || !waits || pc.head() != head {
		t.Errorf("a marked folder with a staged file waits and commits nothing: %+v, %+v", result.Committed, result.Waiting)
	}
	if got := pc.git("ls-files", "--stage"); got != index {
		t.Errorf("and the index is as the owner left it:\n%s\nwant\n%s", got, index)
	}
}

// A link marked sync: true around the skills folder would commit a copied skill, or a staged one
// with the change on top, under the mark's guards, so it is refused and marks nothing.
func TestAMarkAroundTheSkillsFolderCommitsNoSkill(t *testing.T) {
	w := setup(t)
	pc := w.pc
	pc.write("common/agents/README.md", "agents\n")
	declared := worldConfig(t, settings, gitconfig)
	declared.Modules[0].Link, declared.Modules[0].LinkSync = rigtest.Paths{{"~/agentsdir", "agents"}}, true
	files, _, err := rigtest.Files(declared)
	if err != nil {
		t.Fatal(err)
	}
	pc.write(module, string(files[module]))
	pc.commitAll("feat: a marked folder around the skills")
	pc.git("push", "-q", "origin", "main")
	pc.sync()
	if problems := validate.Check(pc.repo); !slices.ContainsFunc(problems, func(p validate.Problem) bool {
		return strings.Contains(p.String(), "marks common/agents with sync: true, and an m.skills call takes skills from "+skills)
	}) {
		t.Errorf("the build refuses a mark around a folder of skills: %v", problems)
	}
	pc.write("common/agents/README.md", "agents v2\n")
	pc.write(skills+"/own-a/SKILL.md", "staged\n")
	pc.git("add", skills+"/own-a/SKILL.md")
	pc.write(skills+"/own-a/SKILL.md", "staged\nunfinished\n")
	pc.write(skills+"/copied/SKILL.md", "a local edit of a copied skill\n")
	head := pc.head()
	result := pc.sync()
	if len(result.Committed) > 0 || pc.head() != head {
		t.Errorf("sync commits no skill under the mark's guards: %+v\n%s", result.Committed, strings.Join(pc.lines, "\n"))
	}
}

// undoTool installs ~/tool, and its undo removes it unless ~/UNDO_FAILS exists.
var undoTool = rigtest.Step{Name: "tool", Check: `test -e "$HOME/tool"`, Run: `touch "$HOME/tool"`, Undo: `test ! -e "$HOME/UNDO_FAILS" && rm "$HOME/tool"`}

// declareSteps commits and pushes the world's config with more steps.
func (m *machine) declareSteps(message string, install ...rigtest.Step) {
	m.w.t.Helper()
	declared := worldConfig(m.w.t, settings, gitconfig)
	declared.Modules[0].Install = append(declared.Modules[0].Install, install...)
	files, _, err := rigtest.Files(declared)
	if err != nil {
		m.w.t.Fatal(err)
	}
	m.writeAged(module, string(files[module]), 2*quiet)
	m.commitAll(message)
	m.git("push", "-q", "origin", "main")
}

func (m *machine) hasTool() bool {
	_, err := os.Lstat(m.homeFile("tool"))
	return err == nil
}

func toolWorld(t *testing.T) *world {
	t.Helper()
	w := setup(t)
	w.pc.declareSteps("feat: install tool", undoTool)
	return w
}

func Test_s61_step_undone(t *testing.T) {
	w := toolWorld(t)
	pc, mac := w.pc, w.mac
	pc.sync()
	mac.sync()
	if !pc.hasTool() || !mac.hasTool() {
		t.Fatal("a step with an undo installs on every machine")
	}
	pc.declareSteps("feat: no tool")
	first := mac.sync()
	waits := first.Apply != nil && slices.Equal(first.Apply.UndoWaiting, []string{"tool"}) && len(first.Apply.Failed) == 0
	if !mac.hasTool() || !waits || !mac.printed("tool: undo waits for aqt-rig apply run by hand, since the line that set it is gone") || len(mac.state().Installed) != 1 {
		t.Errorf("a committed removal reaches the others through sync, where the undo waits for apply run by hand: %+v\n%s", first.Apply, strings.Join(mac.lines, "\n"))
	}
	if again := mac.sync(); again.Apply != nil {
		t.Errorf("a waiting undo does not make sync apply again: %+v", again.Apply)
	}
	mac.apply()
	if mac.hasTool() || !mac.printed("tool: undone, since the line that set it is gone") || len(mac.state().Installed) > 0 || len(mac.state().Apply.UndoWaiting) > 0 {
		t.Errorf("apply run by hand undoes what aqt-rig installed there:\n%s", strings.Join(mac.lines, "\n"))
	}
}

func Test_s62_step_found_in_place(t *testing.T) {
	w := toolWorld(t)
	pc, mac := w.pc, w.mac
	mac.writeHome("tool", "the owner's\n")
	pc.sync()
	mac.sync()
	pc.declareSteps("feat: no tool")
	mac.sync()
	mac.apply()
	if mac.readHome("tool") != "the owner's\n" || mac.printed("undone") {
		t.Errorf("a step whose check passed without aqt-rig running anything is never undone, also by apply run by hand:\n%s", strings.Join(mac.lines, "\n"))
	}
}

func Test_s63_undo_fails(t *testing.T) {
	w := toolWorld(t)
	pc, mac := w.pc, w.mac
	pc.sync()
	mac.sync()
	mac.writeHome("UNDO_FAILS", "x")
	pc.declareSteps("feat: no tool")
	mac.sync()
	mac.apply()
	if last := mac.state().Apply; !slices.Equal(last.Failed, []string{"tool"}) || !mac.hasTool() || len(mac.state().Installed) != 1 {
		t.Errorf("a failed undo fails the run and keeps its record: %+v\n%s", last, strings.Join(mac.lines, "\n"))
	}
	if err := os.Remove(mac.homeFile("UNDO_FAILS")); err != nil {
		t.Fatal(err)
	}
	if again := mac.sync(); again.Apply == nil || !mac.hasTool() || !slices.Equal(again.Apply.UndoWaiting, []string{"tool"}) {
		t.Errorf("sync applies again since the last apply failed, and the undo still waits for apply run by hand: %+v\n%s", again.Apply, strings.Join(mac.lines, "\n"))
	}
	mac.apply()
	if mac.hasTool() || len(mac.state().Installed) > 0 {
		t.Errorf("the next apply run by hand tries it again, though nothing new arrived:\n%s", strings.Join(mac.lines, "\n"))
	}
}

func Test_s64_step_renamed(t *testing.T) {
	w := toolWorld(t)
	pc, mac := w.pc, w.mac
	pc.sync()
	mac.sync()
	renamed := undoTool
	renamed.Name = "tool2"
	pc.declareSteps("refactor: rename tool", renamed)
	result := mac.sync()
	installed := mac.state().Installed
	if !mac.hasTool() || result.Apply == nil || len(result.Apply.UndoWaiting) > 0 || len(installed) != 1 || installed[0].Name != "tool2" || !mac.printed("tool: now step tool2, kept installed") {
		t.Errorf("a renamed step keeps the record of what it installed, and no undo waits: %+v, %+v\n%s", result.Apply, installed, strings.Join(mac.lines, "\n"))
	}
	mac.apply()
	if !mac.hasTool() || mac.printed("undone") {
		t.Errorf("apply run by hand undoes nothing for it:\n%s", strings.Join(mac.lines, "\n"))
	}
}

func TestRevertedConfigStillHoldsOutgoingHistory(t *testing.T) {
	pc := setup(t).pc
	original := pc.read("zshrc")
	pc.write("zshrc", "private draft")
	pc.commitAll("edit shell")
	pc.write("zshrc", original)
	pc.commitAll("restore shell")
	pc.write(ownA, "publish this skill")
	if result := pc.sync(); result.Held != 3 || result.Pushed != 0 {
		t.Fatalf("sync leaked history: %s", reason(result))
	}
}

func TestMergeDiscardingUpstreamConfigIsHeld(t *testing.T) {
	w := setup(t)
	w.pc.write("zshrc", "remote config\n")
	w.pc.commitAll("change shell config")
	w.pc.git("push", "-q", "origin", "main")
	mac := w.mac
	mac.write(ownB, "edit skill\n")
	mac.commitAll("change skill")
	mac.git("fetch", "-q")
	mac.git("merge", "-s", "ours", "--no-edit", "@{u}")
	if result := mac.sync(); result.Pushed != 0 || !slices.Contains(result.HeldBy, "zshrc") {
		t.Fatalf("merge reverted remote config: %+v", result)
	}
}

func Test_s72_sync_puts_enforced_settings_back(t *testing.T) {
	m := setup(t)
	pc, dev := m.pc, m.devbox
	pc.declareTool(map[string]any{"model": "opus", "editor": rigtest.Local("vim")})
	dev.sync()
	edited := `{"model": "sonnet", "editor": "emacs"}`
	dev.writeHome("tool.json", edited)
	dev.syncWith(sync.Options{DryRun: true})
	if dev.readHome("tool.json") != edited || !dev.printed("would put back model, which changed outside aqt-rig") {
		t.Errorf("a dry run says what it would put back and writes nothing: %s\n%s", dev.readHome("tool.json"), strings.Join(dev.lines, "\n"))
	}
	result := dev.sync()
	want := map[string]any{"model": "opus", "editor": "emacs"}
	if got := dev.homeJSON("tool.json"); !reflect.DeepEqual(got, want) || result.Apply != nil || !dev.printed("kept: editor; put back model") {
		t.Errorf("with no new commit, sync puts back the enforced key and keeps the local one: %v, apply %+v\n%s", got, result.Apply, strings.Join(dev.lines, "\n"))
	}
}

func Test_s73_skill_in_group_travels(t *testing.T) {
	m := setup(t)
	grouped := skills + "/tstack/own-c/SKILL.md"
	m.pc.write(grouped, "# own-c\n")
	if result := m.pc.sync(); !reflect.DeepEqual(skillNames(result.Committed), []string{"own-c"}) || result.Pushed == 0 {
		t.Errorf("a new skill in a group is committed and pushed as an own skill: %+v", result)
	}
	m.devbox.sync()
	if m.devbox.read(grouped) != "# own-c\n" || !m.devbox.linked("own-c") || m.devbox.linked("tstack") {
		t.Error("the devbox takes in the skill and links it under its own name, not the group's")
	}
}

func Test_s75_unrecorded_skill_link_follows_a_move(t *testing.T) {
	m := setup(t)
	dev := m.devbox
	if err := state.Open(dev.home).Update(func(st *state.State) { st.SkillLinks = nil }); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(m.pc.repo, skills, "pstack"), 0o755); err != nil {
		t.Fatal(err)
	}
	m.pc.git("mv", skills+"/own-a", skills+"/pstack/own-a")
	m.pc.commitAll("refactor: own-a moves into a group")
	m.pc.git("push", "-q", "origin", "main")
	dev.sync()
	path := dev.homeFile(".agents/skills/own-a")
	target, _ := links.Target(path)
	recorded := slices.ContainsFunc(dev.state().SkillLinks, func(l state.Link) bool { return links.SamePath(l.Path, path) })
	if !links.SamePath(target, filepath.Join(dev.repo, skills, "pstack", "own-a")) || !recorded {
		t.Errorf("an unattended sync repoints a link aqt-rig did not record to the moved skill and records it: points at %s, recorded %v\n%s", target, recorded, strings.Join(dev.lines, "\n"))
	}
}

func Test_s76_imported_data_is_a_build_input(t *testing.T) {
	w := setup(t)
	pc, mac := w.pc, w.mac
	const input = "common/values.toml"
	pc.write(module, "import cfg from \"./values.toml\";\n"+strings.Replace(pc.read(module), `"opus"`, "cfg.model", 1))
	pc.write(input, "model = 'sonnet'\n")
	pc.commitAll("feat: read model from TOML")
	pc.git("push", "-q", "origin", "main")
	if result := mac.sync(); result.State != state.SyncOK || mac.setting("model") != "sonnet" {
		t.Fatalf("sync with a new input: %s, model %v", reason(result), mac.setting("model"))
	}
	mac.write(input, "model = 'haiku'\n")
	pc.write("rig.ts", pc.read("rig.ts")+"// from pc\n")
	pc.commitAll("feat: rig.ts on pc")
	pc.git("push", "-q", "origin", "main")
	result := mac.sync()
	if result.Apply == nil || !slices.Contains(result.Apply.HeldBack, input) || mac.setting("model") != "sonnet" {
		t.Errorf("sync should hold back local data: %+v, model %v", result.Apply, mac.setting("model"))
	}
}
