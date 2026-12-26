package sync_test

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Aquitano/aqt-rig/internal/apply"
	"github.com/Aquitano/aqt-rig/internal/config"
	"github.com/Aquitano/aqt-rig/internal/doc"
	"github.com/Aquitano/aqt-rig/internal/lock"
	"github.com/Aquitano/aqt-rig/internal/rigtest"
	"github.com/Aquitano/aqt-rig/internal/state"
	"github.com/Aquitano/aqt-rig/internal/status"
	"github.com/Aquitano/aqt-rig/internal/sync"
)

func TestASecondRunWhileTheLockIsHeldChangesNothing(t *testing.T) {
	pc := setup(t).pc
	pc.write(ownA, "own-a PC\n")
	held, err := lock.Take(sync.LockFile(state.Open(pc.home)))
	if err != nil {
		t.Fatal(err)
	}
	before := pc.snapshot()
	_, err = sync.Run(context.Background(), sync.Env{Apply: pc.applyEnv(), Machine: "pc"}, sync.Options{})
	if !errors.Is(err, sync.ErrBusy) || pc.snapshot() != before || pc.state().Sync != nil {
		t.Errorf("a run that found the lock held: err %v, state %+v", err, pc.state().Sync)
	}
	if err := held.Release(); err != nil {
		t.Fatal(err)
	}
	if result := pc.sync(); result.State != state.SyncOK || len(result.Committed) != 1 {
		t.Errorf("after the lock is released: %s", reason(result))
	}
}

func TestARunThatIsCutOffDoesNotLeaveOK(t *testing.T) {
	pc := setup(t).pc
	if result := pc.sync(); result.State != state.SyncOK {
		t.Fatalf("first run: %s", reason(result))
	}
	pc.write(ownA, "own-a PC\n")
	var during *state.SyncRecord
	env := pc.applyEnv()
	env.Print = func(apply.Level, string, string) {
		if during == nil {
			during = pc.state().Sync
		}
	}
	if _, err := sync.Run(context.Background(), sync.Env{Apply: env, Machine: "pc"}, sync.Options{}); err != nil {
		t.Fatal(err)
	}
	if during == nil || during.Last.State != state.SyncError || during.Last.Reason.Code != state.ReasonUnfinished {
		t.Errorf("while a run is under way, the saved state is %+v", during)
	}
}

func TestAnInterruptedRunIsAnErrorNotOffline(t *testing.T) {
	pc := setup(t).pc
	pc.write(ownA, "own-a PC\n")
	pc.write(ownB, "own-b PC\n")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	env := pc.applyEnv()
	env.Print = func(_ apply.Level, label, _ string) {
		if label == "commit" {
			cancel()
		}
	}
	result, err := sync.Run(ctx, sync.Env{Apply: env, Machine: "pc"}, sync.Options{})
	if err != nil {
		t.Fatal(err)
	}
	saved := pc.state().Sync.Last
	if result.State != state.SyncError || saved.State != state.SyncError || saved.Reason.Code != state.ReasonUnfinished {
		t.Errorf("an interrupted run: %s %s, saved %s %s", result.State, reason(result.SyncResult), saved.State, reason(saved))
	}
	if len(result.Committed) != 1 {
		t.Errorf("an interrupted run went on committing: %v", skillNames(result.Committed))
	}
}

func TestADryRunChangesNothing(t *testing.T) {
	m := setup(t)
	pc := m.pc
	m.mac.write(skills+"/new-skill/SKILL.md", "from mac\n")
	m.mac.sync()
	pc.write(ownB, "own-b committed by hand\n")
	pc.git("commit", "-qam", "own-b by hand")
	pc.write(ownA, "own-a ready to commit\n")
	pc.git("fetch", "-q")
	pc.git("config", "core.splitIndex", "true")
	if err := os.RemoveAll(state.Open(pc.home).Dir()); err != nil {
		t.Fatal(err)
	}
	repo, git, home := pc.snapshot(), listing(t, filepath.Join(pc.repo, ".git")), listing(t, pc.home)
	result := pc.syncWith(sync.Options{DryRun: true})
	if pc.snapshot() != repo || !reflect.DeepEqual(listing(t, filepath.Join(pc.repo, ".git")), git) || !reflect.DeepEqual(listing(t, pc.home), home) {
		t.Error("a dry run changed the checkout, its git folder or the home folder")
	}
	if !reflect.DeepEqual(skillNames(result.Committed), []string{"own-a"}) || result.Committed[0].Hash != "" {
		t.Errorf("committed %+v", result.Committed)
	}
	if result.Update != state.MergeCommit || result.Pushed != 3 || !pc.printed("would merge") || !pc.printed("would push 3 commits") {
		t.Errorf("the plan: %+v\n%s", result, strings.Join(pc.lines, "\n"))
	}
	if !pc.printed("apply would run") {
		t.Errorf("the plan does not say apply would run:\n%s", strings.Join(pc.lines, "\n"))
	}
}

func TestADryRunUpdatesFromTheCommitsItPlans(t *testing.T) {
	t.Parallel()
	cases := map[string]struct {
		incoming, local string
		state           state.SyncState
		update          state.Update
		pushed          int
	}{
		"another skill":                  {ownB, ownA, state.SyncOK, state.MergeCommit, 2},
		"another file of the same skill": {skills + "/own-a/notes.md", ownA, state.SyncOK, state.MergeCommit, 2},
		"the same file":                  {ownA, ownA, state.SyncConflict, "", 0},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			m := setup(t)
			m.mac.write(c.incoming, "from mac\n")
			m.mac.commitAll("chore: from mac")
			m.mac.git("push", "-q", "origin", "main")
			m.pc.write(c.local, "from pc\n")
			preview, result := m.pc.syncWith(sync.Options{DryRun: true}), m.pc.sync()
			for run, got := range map[string]state.SyncResult{"dry run": preview, "real run": result} {
				if got.State != c.state || got.Update != c.update || got.Pushed != c.pushed {
					t.Errorf("%s: %s, update %q, pushed %d", run, reason(got), got.Update, got.Pushed)
				}
			}
		})
	}
}

func TestADryRunPredictsALocalChangeInTheWay(t *testing.T) {
	m := setup(t)
	m.mac.write("zshrc", "alias from mac\n")
	m.mac.commitAll("chore: zshrc")
	m.mac.git("push", "-q", "origin", "main")
	m.pc.write("zshrc", "alias local\n")
	if result := m.pc.syncWith(sync.Options{DryRun: true}); result.State != state.SyncBlocked {
		t.Errorf("dry run: %s", reason(result))
	}
	if result := m.pc.sync(); result.State != state.SyncBlocked {
		t.Errorf("real run: %s", reason(result))
	}
}

func TestADryRunPredictsAnUpdateOfADeletedFile(t *testing.T) {
	m := setup(t)
	m.mac.write("zshrc", "alias from mac\n")
	m.mac.commitAll("chore: zshrc")
	m.mac.git("push", "-q", "origin", "main")
	m.pc.remove("zshrc")
	for _, dryRun := range []bool{true, false} {
		if result := m.pc.syncWith(sync.Options{DryRun: dryRun}); result.Update != state.FastForward {
			t.Errorf("dry run %v: %s, update %q", dryRun, reason(result), result.Update)
		}
	}
}

func TestADryRunPredictsAnEmptyFolderInTheWay(t *testing.T) {
	m := setup(t)
	m.mac.write("zshrc", "alias from mac\n")
	m.mac.commitAll("chore: zshrc")
	m.mac.git("push", "-q", "origin", "main")
	m.pc.remove("zshrc")
	if err := os.Mkdir(filepath.Join(m.pc.repo, "zshrc"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, dryRun := range []bool{true, false} {
		if result := m.pc.syncWith(sync.Options{DryRun: dryRun}); result.State != state.SyncBlocked {
			t.Errorf("dry run %v: %s, update %q", dryRun, reason(result), result.Update)
		}
	}
}

func TestAnIgnoredLocalFileBlocksAnIncomingFileOfTheSameName(t *testing.T) {
	m := setup(t)
	if err := os.WriteFile(filepath.Join(m.pc.repo, ".git", "info", "exclude"), []byte("local.txt\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	m.pc.write("local.txt", "only on this machine\n")
	m.mac.write("local.txt", "incoming\n")
	m.mac.commitAll("chore: track local.txt")
	m.mac.git("push", "-q", "origin", "main")
	if result := m.pc.syncWith(sync.Options{DryRun: true}); result.State != state.SyncBlocked {
		t.Errorf("dry run: %s", reason(result))
	}
	before := m.pc.snapshot()
	if result := m.pc.sync(); result.State != state.SyncBlocked || m.pc.snapshot() != before {
		t.Errorf("real run: %s, local.txt %q", reason(result), m.pc.read("local.txt"))
	}
}

func TestThePushFollowsTheManifestItTakesIn(t *testing.T) {
	m := setup(t)
	m.mac.write(manifest, `{"sources": [{"skills": {"own-a": "skills/own-a"}}]}`)
	m.mac.commitAll("chore: own-a is copied now")
	m.mac.git("push", "-q", "origin", "main")
	m.pc.write(ownA, "own-a PC\n")
	result := m.pc.sync()
	if result.Pushed != 0 || strings.Contains(m.pc.git("show", "origin/main:"+ownA), "own-a PC") {
		t.Errorf("a skill the new manifest lists as copied was pushed: %+v", result)
	}
}

func TestThePushSendsNoTagsWhateverTheOwnersConfigSays(t *testing.T) {
	pc := setup(t).pc
	pc.git("config", "push.followTags", "true")
	pc.git("tag", "-a", "-m", "local only", "local-only")
	pc.write(ownA, "own-a PC\n")
	if result := pc.sync(); result.Pushed != 1 {
		t.Fatalf("the skill was not pushed: %+v", result)
	}
	if tags := gitIn(t, pc.w.remote, "tag", "--list"); tags != "" {
		t.Errorf("the push published tags: %s", tags)
	}
}

func TestGitBusyDuringTheUpdateIsAnError(t *testing.T) {
	m := setup(t)
	m.pc.write(ownA, "own-a PC\n")
	m.pc.sync()
	lock := filepath.Join(m.mac.repo, ".git", "index.lock")
	if err := os.WriteFile(lock, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if result := m.mac.sync(); result.State != state.SyncError {
		t.Errorf("git busy while sync fast-forwards: %s", reason(result))
	}
	if err := os.Remove(lock); err != nil {
		t.Fatal(err)
	}
	if result := m.mac.sync(); result.State != state.SyncOK || m.mac.read(ownA) != "own-a PC\n" {
		t.Errorf("the next run: %s", reason(result))
	}
}

func TestNoPushCommitsAndKeepsTheCommitsLocal(t *testing.T) {
	pc := setup(t).pc
	pc.write(ownA, "own-a PC\n")
	result := pc.syncWith(sync.Options{NoPush: true})
	if result.State != state.SyncOK || len(result.Committed) != 1 || result.Pushed != 0 {
		t.Errorf("--no-push: %+v", result)
	}
	if strings.Contains(pc.git("show", "origin/main:"+ownA), "own-a PC") || pc.git("rev-list", "--count", "@{u}..HEAD") != "1" {
		t.Error("--no-push pushed")
	}
	if preview := pc.syncWith(sync.Options{DryRun: true, NoPush: true}); preview.Pushed != 0 || !pc.printed("not pushed (--no-push)") {
		t.Errorf("a preview with --no-push predicts a push: %+v", preview)
	}
	if preview := pc.syncWith(sync.Options{DryRun: true}); preview.Pushed != 1 {
		t.Errorf("a preview without --no-push: %+v", preview)
	}
	if pc.sync().Pushed != 1 {
		t.Error("the next run without --no-push does not push")
	}
}

func TestTheQuietPeriodCountsFromTheWorldsClock(t *testing.T) {
	pc := setup(t).pc
	pc.w.clock = pc.w.clock.Add(-time.Hour)
	pc.writeAged(ownA, "half written\n", 5*time.Second)
	if result := pc.sync(); len(result.Committed) > 0 || !slices.Contains(waitingPaths(result), ownA) {
		t.Errorf("a test that stalled for an hour aged its fixture: %+v", result)
	}
}

func TestARepoWithoutItsOwnGitFolderLeavesTheCheckoutAroundItAlone(t *testing.T) {
	t.Parallel()
	for name, own := range map[string]func(dot string) error{
		"missing": func(string) error { return nil },
		"empty":   func(dot string) error { return os.Mkdir(dot, 0o755) },
	} {
		t.Run(name, func(t *testing.T) {
			w := setup(t)
			pc := w.pc
			outer, dot := filepath.Dir(pc.repo), filepath.Join(pc.repo, ".git")
			if err := os.Rename(dot, filepath.Join(outer, ".git")); err != nil {
				t.Fatal(err)
			}
			if err := own(dot); err != nil {
				t.Fatal(err)
			}
			pc.writeAged(ownA, "line1\nline2 own-a v2\nline3\n", 2*quiet)
			head, remote := gitIn(t, outer, "rev-parse", "HEAD"), gitIn(t, w.remote, "rev-parse", "main")
			result := pc.sync()
			if result.State != state.SyncError || !strings.Contains(reason(result), "no .git of its own") {
				t.Errorf("a repo inside another checkout: %s", reason(result))
			}
			if gitIn(t, outer, "rev-parse", "HEAD") != head || gitIn(t, w.remote, "rev-parse", "main") != remote {
				t.Error("sync committed or pushed through the checkout around the repo")
			}
		})
	}
}

func TestAFolderWithoutASkillFileIsNeitherCommittedNorPushed(t *testing.T) {
	pc := setup(t).pc
	cache, draft := skills+"/.cache/index.json", skills+"/draft/skill.md"
	pc.write(cache, "{}\n")
	pc.write(draft, "not a skill yet\n")
	result := pc.sync()
	if len(result.Committed) > 0 || result.Pushed > 0 || pc.tryGit("cat-file", "-e", "origin/main:"+cache) == nil {
		t.Errorf("a folder without SKILL.md was committed or pushed: %+v", result)
	}
	want := []state.Waiting{{Path: cache, Why: state.WaitOutside}, {Path: draft, Why: state.WaitOutside}}
	if !reflect.DeepEqual(result.Waiting, want) {
		t.Errorf("waiting %+v, want %+v", result.Waiting, want)
	}
	env := pc.applyEnv()
	s, err := status.Collect(context.Background(), status.Env{Home: pc.home, Repo: pc.repo, OS: env.OS, Profile: env.Profile, Getenv: env.Getenv, Now: env.Now})
	if err != nil || s.Waiting.OutsideSkills != 2 || len(s.Waiting.OwnSkillsReady) > 0 {
		t.Errorf("status shows %+v, %v", s.Waiting, err)
	}
}

func TestAnOwnerCommitOfAFolderWithoutASkillFileHoldsThePush(t *testing.T) {
	pc := setup(t).pc
	tool := skills + "/tool-state/state.json"
	pc.write(tool, "{}\n")
	pc.commitAll("chore: tool state")
	pc.write(ownA, "own-a PC\n")
	result := pc.sync()
	if result.Pushed > 0 || result.Held != 2 || !reflect.DeepEqual(result.HeldBy, []string{tool}) || pc.tryGit("cat-file", "-e", "origin/main:"+tool) == nil {
		t.Errorf("a commit of a folder without SKILL.md was pushed: %+v", result)
	}
}

// listing is every file under root with its size and time.
func listing(t *testing.T, root string) map[string]string {
	t.Helper()
	found := map[string]string{}
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.Name() == "FETCH_HEAD" {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		found[p] = "folder"
		if !d.IsDir() {
			found[p] = fmt.Sprintf("%v %d", info.ModTime(), info.Size())
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return found
}

func TestFilesThatWaitForValuesBringApplyBack(t *testing.T) {
	m := setup(t)
	m.pc.sync()
	if err := state.Open(m.pc.home).Update(func(st *state.State) { st.Apply.Waiting = []string{"gitconfig"} }); err != nil {
		t.Fatal(err)
	}
	m.pc.syncWith(sync.Options{DryRun: true})
	if !m.pc.printed("would run, files waited for values last time") {
		t.Errorf("apply would not run again:\n%s", strings.Join(m.pc.lines, "\n"))
	}
}

func TestAStagedNewFileBlocksAnUpdateThatTurnsItsFolderIntoAFile(t *testing.T) {
	w := setup(t)
	pc, mac := w.pc, w.mac
	mac.write("swap", "incoming file\n")
	mac.commitAll("feat: swap is a file")
	mac.git("push", "-q", "origin", "main")
	pc.write("swap/inner.txt", "my work\n")
	pc.git("add", "swap/inner.txt")
	before := pc.snapshot()
	result := pc.sync()
	if result.State != state.SyncBlocked || pc.snapshot() != before || pc.read("swap/inner.txt") != "my work\n" {
		t.Errorf("a staged new file under an incoming file blocks the update and stays: %s, swap/inner.txt = %q", reason(result), pc.read("swap/inner.txt"))
	}
	if pc.git("status", "--porcelain") != "A  swap/inner.txt" {
		t.Errorf("status = %q, the file stays staged", pc.git("status", "--porcelain"))
	}
}

func TestASkillThatHoldsAGitRepositoryWaitsUntilItsGitFolderIsGone(t *testing.T) {
	w := setup(t)
	pc := w.pc
	pc.write(skills+"/cloned/SKILL.md", "# cloned\n")
	inner := filepath.Join(pc.repo, filepath.FromSlash(skills), "cloned")
	gitIn(t, inner, "init", "-q")
	gitIn(t, inner, "add", "-A")
	gitIn(t, inner, "commit", "-q", "-m", "upstream")
	pc.settle(skills + "/cloned")
	result := pc.sync()
	if len(result.Committed) != 0 || !slices.ContainsFunc(result.Waiting, func(f state.Waiting) bool { return f.Why == state.WaitNestedRepo }) {
		t.Fatalf("a skill with its own .git waits: committed %v, waiting %v", result.Committed, result.Waiting)
	}
	if err := os.RemoveAll(filepath.Join(inner, ".git")); err != nil {
		t.Fatal(err)
	}
	pc.settle(skills + "/cloned")
	pc.sync()
	w.mac.sync()
	if !w.mac.exists(skills + "/cloned/SKILL.md") {
		t.Errorf("without its .git the skill travels with its files: %s", strings.Join(pc.lines, "; "))
	}
}

// Only what rig.ts builds tells an own skill from config, so a rig.ts that does not build stops the
// run before it commits a quiet skill, as a config that is not valid.
func TestARigTSThatDoesNotBuildStopsSyncBeforeItCommits(t *testing.T) {
	pc := setup(t).pc
	if result := pc.sync(); result.State != state.SyncOK {
		t.Fatalf("the first sync: %s", reason(result))
	}
	pc.write(ownA, "own-a PC\n")
	head := pc.head()
	pc.buildFails = true
	result := pc.sync()
	if result.State != state.SyncError || result.Reason == nil || result.Reason.Code != state.ReasonConfigInvalid || len(result.Committed) > 0 || pc.head() != head {
		t.Errorf("a rig.ts that does not build commits nothing and is a config that is not valid: %s %+v\n%s", reason(result), result.Committed, strings.Join(pc.lines, "\n"))
	}
}

// rig.ts may need the release the checkout pins, so one that does not build under a pin this
// release does not meet holds for the pin rather than stopping as a config that is not valid.
func TestARigTSThatDoesNotBuildUnderAnUnmetPinHoldsForThePin(t *testing.T) {
	pc := setup(t).pc
	pc.write("rig.yaml", rigYAML+"rig: \"0.7.0\"\n")
	pc.version = "0.6.0 (commit abc)"
	pc.buildFails = true
	if result := pc.sync(); result.State != state.SyncBlocked || result.Reason == nil || result.Reason.Code != state.ReasonRigVersion {
		t.Errorf("a rig.ts that does not build under an unmet pin: %s", reason(result))
	}
}

// Sync commits the skills of the folder rig.ts takes them from, whatever its name, and leaves those
// of any other folder to the owner.
func TestSyncCommitsTheSkillsOfTheFolderRigTSNames(t *testing.T) {
	pc := setup(t).pc
	declared := worldConfig(t, settings, gitconfig)
	declared.Skills.From = "shared/skills"
	files, _, err := rigtest.Files(declared)
	if err != nil {
		t.Fatal(err)
	}
	pc.write("rig.ts", string(files["rig.ts"]))
	pc.commitAll("feat: take the skills from shared/skills")
	pc.write("shared/skills/review/SKILL.md", "# review\n")
	pc.write(ownA, "own-a PC\n")
	result := pc.sync()
	if len(result.Committed) != 1 || result.Committed[0].Skill != "review" || !slices.Contains(result.Waiting, state.Waiting{Path: ownA, Why: state.WaitOutside}) {
		t.Errorf("committed %+v, waiting %+v\n%s", result.Committed, result.Waiting, strings.Join(pc.lines, "\n"))
	}
}

func (w *world) pin(rule string) {
	w.t.Helper()
	w.pc.write("rig.yaml", rigYAML+"rig: "+rule+"\n")
	w.pc.commitAll("chore: pin aqt-rig " + rule)
	w.pc.git("push", "-q", "origin", "main")
}

func TestAnIncomingPinThisReleaseDoesNotMatchHoldsTheCheckoutThePushAndTheApply(t *testing.T) {
	w := setup(t)
	w.pin(`"0.7.0"`)
	pinned := w.pc.head()
	w.mac.write(ownA, "own-a mac\n")
	for _, m := range []*machine{w.mac, w.devbox} {
		m.version = "0.6.0 (commit abc)"
		applied := m.state().Apply.At
		result := m.sync()
		if result.State != state.SyncBlocked || result.Reason.Code != state.ReasonRigVersion || result.WantedRelease != "0.7.0" || !strings.Contains(result.Reason.Message, "0.7.0") {
			t.Errorf("%s: %s %s", m.name, result.State, reason(result))
		}
		if m.tryGit("merge-base", "--is-ancestor", pinned, "HEAD") == nil || m.read("rig.yaml") == w.pc.read("rig.yaml") || m.state().Apply.At != applied {
			t.Errorf("%s moved its checkout or applied", m.name)
		}
		if !m.printed("aqt-rig self-upgrade 0.7.0") {
			t.Errorf("%s does not say how to install 0.7.0:\n%s", m.name, strings.Join(m.lines, "\n"))
		}
	}
	if gitIn(t, w.remote, "rev-parse", "main") != pinned || w.mac.git("rev-list", "--count", "origin/main..HEAD") != "1" {
		t.Error("the skill mac committed was pushed, or not committed")
	}
	w.mac.version = "0.7.0 (commit def)"
	if result := w.mac.sync(); result.State != state.SyncOK || result.Update != state.MergeCommit || result.WantedRelease != "" || w.mac.read("rig.yaml") != w.pc.read("rig.yaml") {
		t.Errorf("with the pinned release: %s %s", result.State, reason(result))
	}
}

func TestAMinimumPinHoldsAnOlderReleaseAndLetsALaterOneThrough(t *testing.T) {
	w := setup(t)
	w.pin(`">=0.7.0"`)
	w.mac.version = "0.6.9"
	result := w.mac.sync()
	if result.State != state.SyncBlocked || result.Reason.Code != state.ReasonRigVersion || result.WantedRelease != ">=0.7.0" || !w.mac.printed("needs release 0.7.0 or later") {
		t.Errorf("0.6.9 under >=0.7.0: %s %s\n%s", result.State, reason(result), strings.Join(w.mac.lines, "\n"))
	}
	w.mac.version = "0.10.0"
	if result := w.mac.sync(); result.State != state.SyncOK || result.WantedRelease != "" || w.mac.read("rig.yaml") != w.pc.read("rig.yaml") {
		t.Errorf("0.10.0 under >=0.7.0: %s %s", result.State, reason(result))
	}
}

func TestAPinThisReleaseDoesNotMatchHoldsTheCheckoutAndTheApply(t *testing.T) {
	t.Parallel()
	incoming := func(w *world) *machine { return w.mac }
	pulled := func(w *world) *machine { w.mac.git("pull", "-q", "--ff-only"); return w.mac }
	for _, c := range []struct {
		name, rule, shows string
		// on readies the machine that syncs.
		on     func(w *world) *machine
		dryRun bool
	}{
		{"a checkout already on the pin", `"0.7.0"`, "pins release 0.7.0", pulled, false},
		{"an incoming pin with a key this release does not know", `"0.7.0"` + "\nunknown: true", "pins release 0.7.0", incoming, false},
		{"a checkout on that pin after a sync held for it", `"0.7.0"` + "\nunknown: true", "pins release 0.7.0", func(w *world) *machine { w.mac.sync(); return pulled(w) }, false},
		{"a dry run of an incoming pin", `"0.7.0"`, "pins release 0.7.0", incoming, true},
		{"a local-only repo", `"0.7.0"`, "pins release 0.7.0", func(w *world) *machine { w.pc.git("remote", "remove", "origin"); return w.pc }, false},
		{"an incoming rig: this release cannot read", `{release: "0.7.0"}`, "which release 0.6.0 cannot read", incoming, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			w := setup(t)
			w.pin(c.rule)
			w.pc.version, w.mac.version = "0.6.0", "0.6.0"
			m := c.on(w)
			before, applied := m.head(), m.state().Apply.At
			result := m.syncWith(sync.Options{DryRun: c.dryRun})
			if result.State != state.SyncBlocked || result.Reason == nil || result.Reason.Code != state.ReasonRigVersion || m.head() != before || m.state().Apply.At != applied || !m.printed(c.shows) {
				t.Errorf("%s %s, head moved %v\n%s", result.State, reason(result), m.head() != before, strings.Join(m.lines, "\n"))
			}
		})
	}
}

// A release that cannot read the checkout holds for its pin before it fetches. HEAD has to have that
// pin, since a draft of it never reaches the machine on its own.
func TestOnlyAPinHeadHasAsksForANewerRelease(t *testing.T) {
	w := setup(t)
	w.mac.version = "0.6.0"
	newer := func() string {
		t.Helper()
		result, err := sync.Run(context.Background(), sync.Env{Apply: w.mac.applyEnv(), Machine: "mac", Version: w.mac.version}, sync.Options{Scheduled: true})
		if err != nil || result.State != state.SyncBlocked {
			t.Fatalf("%s, %v", result.State, err)
		}
		return result.NewerRelease
	}
	w.mac.write("rig.yaml", rigYAML+"rig: \"0.7.0\"\nunknown: true\n")
	if release := newer(); release != "" {
		t.Errorf("a draft asks for %q", release)
	}
	w.mac.commitAll("chore: pin aqt-rig 0.7.0")
	if release := newer(); release != "0.7.0" {
		t.Errorf("the pin of HEAD asks for %q", release)
	}
	w.mac.version = "0.8.0"
	if release := newer(); release != "" {
		t.Errorf("a pin of an older release asks for %q", release)
	}
}

func TestADevBuildFollowsAPinWithAWarning(t *testing.T) {
	w := setup(t)
	w.pin(`"0.7.0"`)
	w.mac.version = "dev (commit abc)"
	if result := w.mac.sync(); result.State != state.SyncOK || w.mac.head() != w.pc.head() {
		t.Errorf("a dev build: %s %s", result.State, reason(result))
	}
	if !w.mac.printed("pins release 0.7.0 and this is a dev build") {
		t.Errorf("no warning:\n%s", strings.Join(w.mac.lines, "\n"))
	}
}

func TestARunThatStopsBeforeThePinKeepsTheReleaseTheLastOneHeldFor(t *testing.T) {
	w := setup(t)
	w.pin(`"0.7.0"`)
	w.mac.version = "0.6.0"
	w.mac.sync()
	w.mac.git("remote", "set-url", "origin", filepath.Join(t.TempDir(), "gone.git"))
	if result := w.mac.sync(); result.State != state.SyncOffline || w.mac.state().Sync.Last.WantedRelease != "0.7.0" {
		t.Errorf("a sync that stopped before the pin: %s %s, wanted %q", result.State, reason(result), w.mac.state().Sync.Last.WantedRelease)
	}
}

func TestARunCutOffBeforeThePinKeepsTheReleaseTheLastOneHeldFor(t *testing.T) {
	w := setup(t)
	w.pin(`"0.7.0"`)
	w.mac.version = "0.6.0"
	w.mac.sync()
	var during *state.SyncRecord
	env := w.mac.applyEnv()
	env.Print = func(apply.Level, string, string) {
		if during == nil {
			during = w.mac.state().Sync
		}
	}
	if _, err := sync.Run(context.Background(), sync.Env{Apply: env, Machine: "mac", Version: "0.6.0"}, sync.Options{}); err != nil {
		t.Fatal(err)
	}
	if during == nil || during.Last.Reason.Code != state.ReasonUnfinished || during.Last.WantedRelease != "0.7.0" {
		t.Errorf("while a run is under way, the saved state is %+v", during)
	}
}

// A draft that git status hides counts by what was read, also when it is gone before git compares.
func TestADraftDiscardedWhileGitComparesIsNotAppliedUnattended(t *testing.T) { //nolint:paralleltest // It puts a git of its own on PATH.
	if runtime.GOOS == "windows" {
		t.Skip("the git of this test is a shell script")
	}
	pc := newWorld(t).pc
	system, err := config.CurrentOS()
	if err != nil {
		t.Fatal(err)
	}
	key := doc.Path{"theme"}
	preference, err := config.Preference{Target: "~/theme.json", Key: key, Value: []byte(`"stable"`)}.Encode()
	if err != nil {
		t.Fatal(err)
	}
	shared := config.PreferenceFile("~/theme.json", key)
	for file, text := range map[string]string{
		"rig.ts": fmt.Sprintf(`import { profile, rig, sync } from "aqt-rig";
import "./empty.ts";
import word from "./word.ts";
import data from "./data.toml";
const extra = await import("./extra.ts").then((found) => found.default, () => "none");
const main = (name) => profile(%q, (m) => {
  m.text("~/greeting", ["stable", word, data.word, extra, globalThis.draft ?? "stable", name].join(" "));
  m.json("~/theme.json", { theme: sync("default", ["default", "editing", "stable"]) });
});
export default rig({ profiles: { stable: main("stable"), editing: main("editing") }, default: { %s: "editing" } });
`, system, system),
		"empty.ts": "", "word.ts": "export default \"stable\";\n", "extra.ts": "export default \"stable\";\n",
		"data.toml": "word = \"stable\"\n", "machines.yaml": "pc: stable\n", shared: string(preference),
	} {
		pc.write(file, text)
	}
	const greeting = "stable stable stable stable stable stable"
	run := func(message string) *apply.Report {
		t.Helper()
		pc.lines = nil
		env := pc.applyEnv()
		env.Profile, env.Machine.ID = "", "pc"
		result, err := sync.Run(t.Context(), sync.Env{Apply: env, Machine: pc.name}, sync.Options{Scheduled: true, NoPush: true})
		if err != nil || result.Report == nil {
			t.Fatalf("%s: %+v, %v\n%s", message, result.Reason, err, strings.Join(pc.lines, "\n"))
		}
		if got, theme := pc.readHome("greeting"), pc.homeJSON("theme.json")["theme"]; got != greeting || theme != "stable" {
			t.Errorf("%s: greeting %q, theme %q", message, got, theme)
		}
		return result.Report
	}
	pc.commitAll("stable")
	run("the stable config")

	installed, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	programs, path := t.TempDir(), os.Getenv("PATH")
	kept, restored := filepath.Join(programs, "kept"), filepath.Join(programs, "restored")
	for _, c := range []struct{ file, draft string }{
		{"rig.ts", ""},
		{"word.ts", ""},
		{"data.toml", ""},
		{"empty.ts", "globalThis.draft = \"editing\";\n"},
		{"extra.ts", "gone"},
		{"rig.yaml", rigYAML + "# editing\n"},
		{"machines.yaml", ""},
		{shared, ""},
	} {
		pc.write("note", c.file)
		pc.commitAll("so that the next sync applies")
		committed := pc.read(c.file)
		if err := os.WriteFile(kept, []byte(committed), 0o600); err != nil {
			t.Fatal(err)
		}
		script := fmt.Sprintf("#!/bin/sh\ncase \" $* \" in *' ls-tree '*) if mkdir '%s' 2>/dev/null; then cp '%s' '%s' || exit 1; fi;; esac\nexec '%s' \"$@\"\n",
			restored, kept, filepath.Join(pc.repo, filepath.FromSlash(c.file)), installed)
		if err := os.WriteFile(filepath.Join(programs, "git"), []byte(script), 0o700); err != nil {
			t.Fatal(err)
		}
		pc.git("update-index", "--skip-worktree", c.file)
		switch c.draft {
		case "":
			pc.write(c.file, strings.Replace(committed, "stable", "editing", 1))
		case "gone":
			pc.remove(c.file)
		default:
			pc.write(c.file, c.draft)
		}
		t.Setenv("PATH", programs+string(os.PathListSeparator)+path)
		report := run("the draft of " + c.file)
		t.Setenv("PATH", path)
		if pc.read(c.file) != committed || !slices.Equal(report.HeldBack, []string{c.file}) || !pc.printed(c.file+" differs from HEAD") {
			t.Errorf("%s: held back %v\n%s", c.file, report.HeldBack, strings.Join(pc.lines, "\n"))
		}
		if err := os.Remove(restored); err != nil {
			t.Fatal(err)
		}
		pc.git("update-index", "--no-skip-worktree", c.file)
		if report := run(c.file + " without the draft"); len(report.HeldBack) > 0 {
			t.Errorf("%s: still held back %v", c.file, report.HeldBack)
		}
	}
}
