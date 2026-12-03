package sync_test

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Aquitano/aqt-rig/internal/config"
	"github.com/Aquitano/aqt-rig/internal/git"
	"github.com/Aquitano/aqt-rig/internal/links"
	"github.com/Aquitano/aqt-rig/internal/state"
	"github.com/Aquitano/aqt-rig/internal/status"
	"github.com/Aquitano/aqt-rig/internal/sync"
)

// typeScript turns the world's repo into one written in TypeScript, with two modules in two
// files and a lock file built from them, and brings every machine up to it.
func typeScript(t *testing.T) *world {
	t.Helper()
	w := setup(t)
	pc := w.pc
	system, _ := config.CurrentOS()
	pc.write("rig.yaml", "config: ts\nsync:\n  branch: main\n  quiet: 10m\n")
	if err := os.Remove(filepath.Join(pc.repo, "common", "config.yaml")); err != nil {
		t.Fatal(err)
	}
	pc.write("rig.ts", "// profiles\n")
	pc.write("mods/a.ts", "export const a = 1;\n")
	pc.write("mods/b.ts", "export const b = 1;\n")
	pc.write(".gitattributes", "rig.lock.yaml merge=aqt-rig-lock\n")
	pc.build(system)
	pc.commitAll("feat: config in TypeScript")
	pc.git("push", "-q", "origin", "main")
	for _, m := range []*machine{w.mac, w.devbox} {
		m.git("pull", "-q", "--ff-only")
	}
	return w
}

// build writes rig.lock.yaml for the machine's sources, as aqt-rig build would.
func (m *machine) build(system config.OS) {
	m.w.t.Helper()
	m.buildAt(system, config.LockFile)
}

// localTypeScript is typeScript with lock: local: nothing but the TypeScript is committed, and
// each machine's sync builds its own lock file.
func localTypeScript(t *testing.T) *world {
	t.Helper()
	w := setup(t)
	pc := w.pc
	pc.write("rig.yaml", "config: ts\nlock: local\nsync:\n  branch: main\n  quiet: 10m\n")
	if err := os.Remove(filepath.Join(pc.repo, "common", "config.yaml")); err != nil {
		t.Fatal(err)
	}
	pc.write(".gitignore", "out/\n.rig/\n")
	pc.write("rig.ts", "// profiles\n\n\n\n// the end\n")
	pc.write("mods/a.ts", "export const a = 1;\n")
	pc.write("mods/b.ts", "export const b = 1;\n")
	pc.commitAll("feat: config in TypeScript, built on each machine")
	pc.git("push", "-q", "origin", "main")
	return w
}

// buildAt writes the lock file for the machine's sources at path, as aqt-rig build would.
func (m *machine) buildAt(system config.OS, path string) {
	m.w.t.Helper()
	files := map[string][]byte{}
	for _, file := range []string{"rig.ts", "mods/a.ts", "mods/b.ts", "mods/c.ts"} {
		data, err := os.ReadFile(filepath.Join(m.repo, filepath.FromSlash(file)))
		if file == "mods/c.ts" && errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			m.w.t.Fatal(err)
		}
		files[file] = data
	}
	evaluated := fmt.Sprintf(`{"profiles": {"main": {"os": %q, "include": ["mods/a.ts#a", "mods/b.ts#b"]}},
		"modules": {"mods/a.ts#a": {"dir": "mods", "link": {"~/a.conf": "a.ts"}}, "mods/b.ts#b": {"dir": "mods", "link": {"~/b.conf": "b.ts"}}}}`, system)
	lock, err := config.RenderLock(config.DefaultRuntime, files, []byte(evaluated))
	if err != nil {
		m.w.t.Fatal(err)
	}
	m.write(path, string(lock))
}

func TestTwoMachinesThatChangeDifferentModulesMergeWithoutAConflict(t *testing.T) {
	w := typeScript(t)
	system, _ := config.CurrentOS()
	w.pc.write("mods/a.ts", "export const a = 2;\n")
	w.pc.build(system)
	w.pc.commitAll("feat: a on pc")
	w.pc.git("push", "-q", "origin", "main")
	w.mac.write("mods/b.ts", "export const b = 2;\n")
	w.mac.build(system)
	w.mac.commitAll("feat: b on mac")

	if predicted := w.mac.syncWith(sync.Options{DryRun: true}); predicted.State == state.SyncConflict {
		t.Errorf("the dry run predicts a conflict the real sync avoids: %s", reason(predicted))
	}
	result := w.mac.sync()
	if result.State != state.SyncOK && result.State != state.SyncPushFailed {
		t.Fatalf("sync: %s", reason(result))
	}
	if _, err := tryGitIn(w.mac.repo, "config", "--local", "--get", "merge.aqt-rig-lock.driver"); err == nil {
		t.Error("sync wrote the driver into the clone's config")
	}
	if !strings.Contains(w.mac.read("mods/a.ts"), "a = 2") || !strings.Contains(w.mac.read("mods/b.ts"), "b = 2") {
		t.Error("the merge did not take in both sources")
	}
	status, err := config.CheckLock(w.mac.repo)
	if err != nil || status.State != config.LockStale || status.Why != "mods/a.ts changed since it was generated" {
		t.Errorf("the kept lock file: %+v %v", status, err)
	}
	st := w.mac.state()
	want := "rig.lock.yaml is stale after a merge (mods/a.ts changed since it was generated); run aqt-rig apply at a terminal, then commit it"
	if st.Apply == nil || st.Apply.Stale != want || !slices.Equal(st.Apply.HeldBack, []string{config.LockFile}) {
		t.Errorf("the unattended apply after the merge: %+v", st.Apply)
	}
	if _, err := os.Lstat(filepath.Join(w.mac.home, "a.conf")); err == nil {
		t.Error("a held back apply linked from a stale lock file")
	}
}

func TestTwoMachinesThatChangeTheSameModuleConflictOnlyInItsSource(t *testing.T) {
	w := typeScript(t)
	system, _ := config.CurrentOS()
	w.pc.write("mods/a.ts", "export const a = 2;\n")
	w.pc.build(system)
	w.pc.commitAll("feat: a on pc")
	w.pc.git("push", "-q", "origin", "main")
	w.mac.write("mods/a.ts", "export const a = 3;\n")
	w.mac.build(system)
	w.mac.commitAll("feat: a on mac")

	result := w.mac.sync()
	if result.State != state.SyncConflict || result.Reason == nil || !slices.Equal(result.Reason.Files, []string{"mods/a.ts"}) {
		t.Errorf("sync: %s", reason(result))
	}
}

func TestARebaseOrARevertLeavesTheLockFileStaleNeverWrong(t *testing.T) {
	w := typeScript(t)
	system, _ := config.CurrentOS()
	w.pc.write("mods/a.ts", "export const a = 2;\n")
	w.pc.build(system)
	w.pc.commitAll("feat: a on pc")
	w.pc.git("push", "-q", "origin", "main")
	w.mac.write("mods/b.ts", "export const b = 2;\n")
	w.mac.build(system)
	w.mac.commitAll("feat: b on mac")
	w.mac.git("fetch", "-q")
	w.mac.ensureDriver()
	w.mac.git("rebase", "-q", "origin/main")
	if status, _ := config.CheckLock(w.mac.repo); status.State != config.LockStale {
		t.Errorf("after a rebase the lock file is %s (%s)", status.State, status.Why)
	}

	w.pc.git("revert", "--no-edit", "HEAD")
	if status, _ := config.CheckLock(w.pc.repo); status.State != config.LockFresh {
		t.Errorf("a revert of a commit with both: %s (%s)", status.State, status.Why)
	}
	w.pc.write("mods/a.ts", "export const a = 4;\n")
	w.pc.commitAll("feat: a without a build")
	w.pc.build(system)
	w.pc.commitAll("chore: build")
	w.pc.git("revert", "--no-edit", "HEAD~1")
	if status, _ := config.CheckLock(w.pc.repo); status.State != config.LockStale {
		t.Errorf("a revert of the source alone: %s (%s)", status.State, status.Why)
	}
}

func (m *machine) ensureDriver() {
	m.w.t.Helper()
	m.git("config", "merge.aqt-rig-lock.driver", `echo "aqt-rig: kept this side of %P; run aqt-rig build, then commit it" >&2`)
}

func TestStatusNamesTheSourcesHEADsLockFileWasBuiltFrom(t *testing.T) {
	w := typeScript(t)
	system, _ := config.CurrentOS()
	w.pc.write("mods/a.ts", "export const a = 5;\n")
	w.pc.build(system)
	w.pc.git("add", config.LockFile)
	w.pc.git("commit", "-q", "-m", "chore: the lock file alone")
	want := "HEAD's rig.lock.yaml was built from uncommitted changes to mods/a.ts; commit mods/a.ts"
	if got := status.HeadLock(context.Background(), w.pc.repo); got != want {
		t.Errorf("HeadLock = %q, want %q", got, want)
	}
	w.pc.commitAll("feat: a")
	if got := status.HeadLock(context.Background(), w.pc.repo); got != "" {
		t.Errorf("after the commit: %q", got)
	}
}

func TestTheDriverSetupKeepsADriverTheOwnerDefined(t *testing.T) {
	w := setup(t)
	w.pc.git("config", "--local", "merge.aqt-rig-lock.driver", "my own")
	if _, err := git.EnsureLockDriver(context.Background(), w.pc.repo); err == nil || !strings.Contains(err.Error(), "set to something else") {
		t.Errorf("EnsureLockDriver = %v", err)
	}
	if got := strings.TrimSpace(w.pc.git("config", "--local", "--get", "merge.aqt-rig-lock.driver")); got != "my own" {
		t.Errorf("driver = %q", got)
	}
}

// A lock file HEAD built with HEAD's files is no "built from uncommitted files", whatever the
// working tree holds.
func TestStatusSaysNothingAboutHEADsLockFileWhenItMatchesHEAD(t *testing.T) {
	w := typeScript(t)
	system, _ := config.CurrentOS()
	w.pc.write("mods/a.ts", "export const a = 6;\n")
	w.pc.build(system)
	w.pc.write("rig.yaml", "config: ts\nruntime: {use: node@99.0.0}\nsync:\n  branch: main\n  quiet: 10m\n")
	if got := status.HeadLock(context.Background(), w.pc.repo); got != "" {
		t.Errorf("HeadLock = %q", got)
	}
}

// A lock file that is a link is never put back, even when what it points to is fresh.
func TestSyncNeverPutsBackALockFileThatIsALink(t *testing.T) {
	w := typeScript(t)
	system, _ := config.CurrentOS()
	w.mac.write("rig.ts", w.mac.read("rig.ts")+"// edited\n")
	w.mac.commitAll("feat: rig.ts without a build")
	w.mac.git("push", "-q", "origin", "main")
	w.mac.build(system)
	elsewhere := filepath.Join(w.base, "fresh.lock.yaml")
	if err := os.Rename(filepath.Join(w.mac.repo, config.LockFile), elsewhere); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(elsewhere, filepath.Join(w.mac.repo, config.LockFile)); err != nil {
		t.Skipf("this machine cannot make links: %v", err)
	}
	w.pc.git("pull", "-q", "--ff-only")
	w.pc.write("rig.ts", w.pc.read("rig.ts")+"// from pc\n")
	w.pc.build(system)
	w.pc.commitAll("feat: rig.ts and its lock file from pc")
	w.pc.git("push", "-q", "origin", "main")
	if result := w.mac.sync(); result.State != state.SyncBlocked {
		t.Errorf("sync: %s", reason(result))
	}
	if _, isLink := links.Target(filepath.Join(w.mac.repo, config.LockFile)); !isLink {
		t.Error("the linked lock file was replaced")
	}
}

// An input that became a link is one the build refuses, so the rebuilt lock file cannot be built
// again and is not put back, even when the link holds the same bytes.
func TestSyncKeepsARebuiltLockFileWhenAnInputBecameALink(t *testing.T) {
	w := typeScript(t)
	system, _ := config.CurrentOS()
	w.mac.write("rig.ts", w.mac.read("rig.ts")+"// edited\n")
	w.mac.commitAll("feat: rig.ts without a build")
	w.mac.git("push", "-q", "origin", "main")
	w.mac.build(system)
	rebuilt := w.mac.read(config.LockFile)
	input := filepath.Join(w.mac.repo, "mods", "a.ts")
	elsewhere := filepath.Join(w.base, "a.ts")
	if err := os.Rename(input, elsewhere); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(elsewhere, input); err != nil {
		t.Skipf("this machine cannot make links: %v", err)
	}
	w.pc.git("pull", "-q", "--ff-only")
	w.pc.write("rig.ts", w.pc.read("rig.ts")+"// from pc\n")
	w.pc.build(system)
	w.pc.commitAll("feat: rig.ts and its lock file from pc")
	w.pc.git("push", "-q", "origin", "main")
	if result := w.mac.sync(); result.State != state.SyncBlocked {
		t.Errorf("sync: %s", reason(result))
	}
	if w.mac.read(config.LockFile) != rebuilt {
		t.Error("the rebuilt lock file was put back although it cannot be built again")
	}
}

// A runtime changed in rig.yaml and not committed is one of the files HEAD's lock file was built
// from.
func TestStatusNamesRigYAMLWhenOnlyItsRuntimeIsUncommitted(t *testing.T) {
	w := typeScript(t)
	system, _ := config.CurrentOS()
	w.pc.write("rig.yaml", "config: ts\nruntime: {use: node@99.0.0}\nsync:\n  branch: main\n  quiet: 10m\n")
	w.pc.build(system)
	lock := w.pc.read(config.LockFile)
	w.pc.write(config.LockFile, strings.Replace(lock, "runtime: "+config.DefaultRuntime, "runtime: node@99.0.0", 1))
	w.pc.git("add", config.LockFile)
	w.pc.git("commit", "-q", "-m", "chore: the lock file alone")
	want := "HEAD's rig.lock.yaml was built from uncommitted changes to rig.yaml; commit rig.yaml"
	if got := status.HeadLock(context.Background(), w.pc.repo); got != want {
		t.Errorf("HeadLock = %q, want %q", got, want)
	}
}

// An edit git's status does not show, of a file marked assume-unchanged, still holds a local
// build back: what decides is whether the bytes it was built from are HEAD's.
func TestAnEditMarkedAssumeUnchangedHoldsALocalBuildBack(t *testing.T) {
	w := localTypeScript(t)
	for _, test := range []struct {
		m          *machine
		file, text string
	}{
		{w.mac, "rig.ts", "// profiles edited, not committed\n\n\n\n// the end\n"},
		{w.devbox, "rig.yaml", "config: ts\nlock: local\nsync:\n  branch: main\n  quiet: 11m\n"},
	} {
		m := test.m
		m.sync()
		m.write(test.file, test.text)
		m.git("update-index", "--assume-unchanged", test.file)
		m.remove(config.LocalLockFile)
		if err := os.Remove(m.homeFile("a.conf")); err != nil {
			t.Fatal(err)
		}
		result := m.sync()
		if result.Apply == nil || !slices.Contains(result.Apply.HeldBack, test.file) {
			t.Errorf("a sync after an edit of %s marked assume-unchanged: %+v\n%s", test.file, result.Apply, strings.Join(m.lines, "\n"))
		}
		if _, err := os.Lstat(m.homeFile("a.conf")); err == nil {
			t.Errorf("the run applied a lock file built from an uncommitted %s", test.file)
		}
	}
}

// An unattended build in local mode takes only committed inputs: a module that exists only as an
// ignored local file holds the run back once the lock file lists it, and nothing applies.
func TestAnIgnoredLocalInputHoldsALocalBuildBack(t *testing.T) {
	w := localTypeScript(t)
	w.mac.sync()
	w.mac.write("mods/c.ts", "export const c = 1;\n")
	w.mac.write(".git/info/exclude", "mods/c.ts\n")
	w.pc.write("rig.ts", "// profiles from pc\n\n\n\n// the end\n")
	w.pc.commitAll("feat: rig.ts on pc")
	w.pc.git("push", "-q", "origin", "main")
	if err := os.Remove(w.mac.homeFile("a.conf")); err != nil {
		t.Fatal(err)
	}
	result := w.mac.sync()
	if result.Apply == nil || !slices.Equal(result.Apply.HeldBack, []string{"mods/c.ts"}) {
		t.Errorf("the run that built from an ignored module: %+v\n%s", result.Apply, strings.Join(w.mac.lines, "\n"))
	}
	if _, err := os.Lstat(w.mac.homeFile("a.conf")); err == nil {
		t.Error("the held back run applied the lock file it built from an ignored module")
	}
}

// A commit made while the lock file builds is not the commit the run started on and records, so
// the run holds back and the next one applies it.
func TestACommitDuringALocalBuildHoldsTheRunBack(t *testing.T) {
	w := localTypeScript(t)
	m := w.mac
	m.sync()
	m.remove(config.LocalLockFile)
	if err := os.Remove(m.homeFile("a.conf")); err != nil {
		t.Fatal(err)
	}
	m.duringBuild = func() {
		m.write("rig.ts", "// profiles committed during the build\n\n\n\n// the end\n")
		m.commitAll("feat: rig.ts while the lock file builds")
	}
	result := m.sync()
	if result.Apply == nil || !slices.Equal(result.Apply.HeldBack, []string{"rig.ts"}) {
		t.Errorf("the run whose checkout moved during the build: %+v\n%s", result.Apply, strings.Join(m.lines, "\n"))
	}
	if _, err := os.Lstat(m.homeFile("a.conf")); err == nil {
		t.Error("the run applied a lock file built from another commit than the one it records")
	}
	m.duringBuild = nil
	if result = m.sync(); result.Apply == nil || len(result.Apply.HeldBack) > 0 {
		t.Errorf("the next run: %+v\n%s", result.Apply, strings.Join(m.lines, "\n"))
	}
	if _, err := os.Lstat(m.homeFile("a.conf")); err != nil {
		t.Error("the next run did not apply the commit made during the build")
	}
}

// An uncommitted flip of hooks.pre-push does not change the hook on sync, in either direction:
// sync follows the committed rig.yaml.
func TestSyncIgnoresAnUncommittedHookSetting(t *testing.T) {
	w := typeScript(t)
	hookFile := filepath.Join(w.mac.repo, ".git", "hooks", "pre-push")
	w.mac.write("rig.yaml", "config: ts\nhooks: {pre-push: true}\nsync:\n  branch: main\n  quiet: 10m\n")
	w.mac.sync()
	if _, err := os.Stat(hookFile); err == nil {
		t.Error("sync installed the hook from an edit of rig.yaml nobody committed")
	}
	w.mac.git("checkout", "-q", "--", "rig.yaml")
	w.pc.write("rig.yaml", "config: ts\nhooks: {pre-push: true}\nsync:\n  branch: main\n  quiet: 10m\n")
	w.pc.commitAll("chore: the hook on")
	w.pc.git("push", "-q", "origin", "main")
	w.mac.sync()
	w.mac.write("rig.yaml", "config: ts\nsync:\n  branch: main\n  quiet: 10m\n")
	w.mac.sync()
	if _, err := os.Stat(hookFile); err != nil {
		t.Error("sync removed the hook for an edit of rig.yaml nobody committed")
	}
}

// Sync makes the hook match the rig.yaml its update brought, before it pushes: a commit that turns
// the hook on installs it, and one that switches to lock: local removes it.
func TestSyncMakesTheHookMatchTheRigYAMLItTookIn(t *testing.T) {
	w := typeScript(t)
	hookFile := filepath.Join(w.mac.repo, ".git", "hooks", "pre-push")
	for _, test := range []struct {
		rig  string
		want bool
	}{
		{"config: ts\nhooks: {pre-push: true}\nsync:\n  branch: main\n  quiet: 10m\n", true},
		{"config: ts\nlock: local\nhooks: {pre-push: false}\nsync:\n  branch: main\n  quiet: 10m\n", false},
	} {
		w.pc.write("rig.yaml", test.rig)
		w.pc.commitAll("chore: rig.yaml")
		w.pc.git("push", "-q", "origin", "main")
		w.mac.sync()
		if _, err := os.Stat(hookFile); (err == nil) != test.want {
			t.Errorf("after a sync that took in\n%s\nthe hook is there: %v, want %v\n%s", test.rig, err == nil, test.want, strings.Join(w.mac.lines, "\n"))
		}
	}
}
