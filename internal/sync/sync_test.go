package sync_test

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Aquitano/aqt-rig/internal/apply"
	"github.com/Aquitano/aqt-rig/internal/lock"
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
		t.Errorf("an interrupted run: %s %s, saved %s %s", result.State, reason(result), saved.State, reason(saved))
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

func TestThePushFollowsTheManifestAnIncomingRigYAMLNames(t *testing.T) {
	m := setup(t)
	m.mac.write("rig.yaml", rigYAML("  quiet: 10m\n  manifest: copied.json\n"))
	m.mac.write("copied.json", `{"sources": [{"skills": {"own-a": "skills/own-a"}}]}`)
	m.mac.commitAll("chore: move the manifest; own-a is copied now")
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

func TestAnApplyThatCannotStartIsAnError(t *testing.T) {
	m := setup(t)
	m.pc.write("rig.yaml", "profiles: {main: {os: [not, an, os]}}\n")
	m.pc.commitAll("break the profile")
	m.pc.git("push", "-q", "origin", "main")
	result := m.mac.sync()
	if result.State != state.SyncError || result.Apply == nil || result.Apply.Error == "" || m.mac.state().Apply.Error == "" {
		t.Errorf("an apply that stops before it finishes: %s, %+v", reason(result), result.Apply)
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

func TestASyncWithNothingToApplySaysWhenRigTsDoesNotBuild(t *testing.T) {
	pc := setup(t).pc
	if result := pc.sync(); result.State != state.SyncOK {
		t.Fatalf("the first sync: %s", reason(result))
	}
	pc.buildFails = true
	result := pc.sync()
	if result.State != state.SyncError || result.Reason == nil || result.Reason.Code != state.ReasonConfigInvalid {
		t.Errorf("a rig.ts that does not build, with nothing to apply, is a config that is not valid: %s\n%s", reason(result), strings.Join(pc.lines, "\n"))
	}
}

func (w *world) pin(more string) {
	w.t.Helper()
	w.pc.write("rig.yaml", rigYAML("  quiet: 10m\n")+"rig: \"0.7.0\"\n"+more)
	w.pc.commitAll("chore: pin aqt-rig 0.7.0")
	w.pc.git("push", "-q", "origin", "main")
}

func TestAnIncomingPinThisReleaseDoesNotMatchHoldsTheCheckoutThePushAndTheApply(t *testing.T) {
	w := setup(t)
	w.pin("")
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
		if !m.printed("mise use -g github:Aquitano/aqt-rig@0.7.0") {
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
	w.pc.write("rig.yaml", rigYAML("  quiet: 10m\n")+"rig: \">=0.7.0\"\n")
	w.pc.commitAll("chore: need aqt-rig 0.7.0 or later")
	w.pc.git("push", "-q", "origin", "main")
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

func TestACheckoutAlreadyOnAPinThisReleaseDoesNotMatchHoldsTheApply(t *testing.T) {
	w := setup(t)
	w.pin("")
	w.mac.git("pull", "-q", "--ff-only")
	w.mac.version = "0.6.0"
	applied := w.mac.state().Apply.At
	if result := w.mac.sync(); result.State != state.SyncBlocked || result.Reason.Code != state.ReasonRigVersion || w.mac.state().Apply.At != applied {
		t.Errorf("a checkout already on the pin: %s %s", result.State, reason(result))
	}
}

func TestADevBuildFollowsAPinWithAWarning(t *testing.T) {
	w := setup(t)
	w.pin("")
	w.mac.version = "dev (commit abc)"
	if result := w.mac.sync(); result.State != state.SyncOK || w.mac.head() != w.pc.head() {
		t.Errorf("a dev build: %s %s", result.State, reason(result))
	}
	if !w.mac.printed("pins release 0.7.0 and this is a dev build") {
		t.Errorf("no warning:\n%s", strings.Join(w.mac.lines, "\n"))
	}
}

func TestAPinHoldsBeforeTheOtherProblemsOfItsRigYAML(t *testing.T) {
	w := setup(t)
	w.pin("unknown: true\n")
	w.mac.version = "0.6.0"
	if result := w.mac.sync(); result.Reason == nil || result.Reason.Code != state.ReasonRigVersion {
		t.Errorf("an incoming pin with a key this release does not know: %s", reason(result))
	}
	w.mac.git("pull", "-q", "--ff-only")
	if result := w.mac.sync(); result.Reason == nil || result.Reason.Code != state.ReasonRigVersion {
		t.Errorf("a checkout already on it: %s", reason(result))
	}
}

func TestADryRunHoldsForAnIncomingPin(t *testing.T) {
	w := setup(t)
	w.pin("")
	w.mac.version = "0.6.0"
	before := w.mac.head()
	result := w.mac.syncWith(sync.Options{DryRun: true})
	if result.Reason == nil || result.Reason.Code != state.ReasonRigVersion || w.mac.head() != before || !w.mac.printed("pins release 0.7.0") {
		t.Errorf("a dry run: %s, head moved %v\n%s", reason(result), w.mac.head() != before, strings.Join(w.mac.lines, "\n"))
	}
}

func TestALocalOnlyRepoHoldsForItsPin(t *testing.T) {
	pc := setup(t).pc
	pc.git("remote", "remove", "origin")
	pc.write("rig.yaml", rigYAML("  quiet: 10m\n")+"rig: \"0.7.0\"\n")
	pc.commitAll("chore: pin aqt-rig 0.7.0")
	pc.version = "0.6.0"
	applied := pc.state().Apply.At
	if result := pc.sync(); result.Reason == nil || result.Reason.Code != state.ReasonRigVersion || pc.state().Apply.At != applied {
		t.Errorf("a local-only repo: %s", reason(result))
	}
}

func TestARunThatStopsBeforeThePinKeepsTheReleaseTheLastOneHeldFor(t *testing.T) {
	w := setup(t)
	w.pin("")
	w.mac.version = "0.6.0"
	w.mac.sync()
	w.mac.git("remote", "set-url", "origin", filepath.Join(t.TempDir(), "gone.git"))
	if result := w.mac.sync(); result.State != state.SyncOffline || w.mac.state().Sync.Last.WantedRelease != "0.7.0" {
		t.Errorf("a sync that stopped before the pin: %s %s, wanted %q", result.State, reason(result), w.mac.state().Sync.Last.WantedRelease)
	}
}

func TestAPinThisReleaseCannotReadHoldsBeforeTheCheckoutMoves(t *testing.T) {
	w := setup(t)
	w.pc.write("rig.yaml", rigYAML("  quiet: 10m\n")+"rig: {release: \"0.7.0\"}\n")
	w.pc.commitAll("chore: pin aqt-rig 0.7.0 in a later form")
	w.pc.git("push", "-q", "origin", "main")
	w.mac.version = "0.6.0"
	before := w.mac.head()
	if result := w.mac.sync(); result.Reason == nil || result.Reason.Code != state.ReasonRigVersion || w.mac.head() != before {
		t.Errorf("an incoming rig: this release cannot read: %s, head moved %v", reason(result), w.mac.head() != before)
	}
}

func TestARunCutOffBeforeThePinKeepsTheReleaseTheLastOneHeldFor(t *testing.T) {
	w := setup(t)
	w.pin("")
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
