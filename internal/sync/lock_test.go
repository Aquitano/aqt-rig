package sync_test

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Aquitano/aqt-rig/internal/config"
)

// typeScript turns the world's repo into one written in TypeScript, with two modules in two
// files. Nothing but the TypeScript is committed, and each machine's sync builds its own lock
// file.
func typeScript(t *testing.T) *world {
	t.Helper()
	w := setup(t)
	pc := w.pc
	pc.write("rig.yaml", "config: ts\nsync:\n  branch: main\n  quiet: 10m\n")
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

// build writes the lock file for the machine's sources, as aqt-rig build would.
func (m *machine) build(system config.OS) {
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
	lock, err := config.RenderLock(files, []byte(evaluated))
	if err != nil {
		m.w.t.Fatal(err)
	}
	m.write(config.LockFile, string(lock))
}

// An edit git's status does not show, of a file marked assume-unchanged, still holds a local
// build back: what decides is whether the bytes it was built from are HEAD's.
func TestAnEditMarkedAssumeUnchangedHoldsALocalBuildBack(t *testing.T) {
	w := typeScript(t)
	for _, test := range []struct {
		m          *machine
		file, text string
	}{
		{w.mac, "rig.ts", "// profiles edited, not committed\n\n\n\n// the end\n"},
		{w.devbox, "rig.yaml", "config: ts\nsync:\n  branch: main\n  quiet: 11m\n"},
	} {
		m := test.m
		m.sync()
		m.write(test.file, test.text)
		m.git("update-index", "--assume-unchanged", test.file)
		m.remove(config.LockFile)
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

// An unattended build takes only committed inputs: a module that exists only as an
// ignored local file holds the run back once the lock file lists it, and nothing applies.
func TestAnIgnoredLocalInputHoldsALocalBuildBack(t *testing.T) {
	w := typeScript(t)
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
	w := typeScript(t)
	m := w.mac
	m.sync()
	m.remove(config.LockFile)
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
// the hook on installs it, and one that turns it off removes it.
func TestSyncMakesTheHookMatchTheRigYAMLItTookIn(t *testing.T) {
	w := typeScript(t)
	hookFile := filepath.Join(w.mac.repo, ".git", "hooks", "pre-push")
	for _, test := range []struct {
		rig  string
		want bool
	}{
		{"config: ts\nhooks: {pre-push: true}\nsync:\n  branch: main\n  quiet: 10m\n", true},
		{"config: ts\nhooks: {pre-push: false}\nsync:\n  branch: main\n  quiet: 10m\n", false},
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
