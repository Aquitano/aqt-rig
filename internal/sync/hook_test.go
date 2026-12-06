package sync_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// An uncommitted flip of hooks.pre-push does not change the hook on sync, in either direction:
// sync follows the committed rig.yaml.
func TestSyncIgnoresAnUncommittedHookSetting(t *testing.T) {
	w := setup(t)
	hookFile := filepath.Join(w.mac.repo, ".git", "hooks", "pre-push")
	w.mac.write("rig.yaml", "hooks: {pre-push: true}\nsync:\n  branch: main\n  quiet: 10m\n")
	w.mac.sync()
	if _, err := os.Stat(hookFile); err == nil {
		t.Error("sync installed the hook from an edit of rig.yaml nobody committed")
	}
	w.mac.git("checkout", "-q", "--", "rig.yaml")
	w.pc.write("rig.yaml", "hooks: {pre-push: true}\nsync:\n  branch: main\n  quiet: 10m\n")
	w.pc.commitAll("chore: the hook on")
	w.pc.git("push", "-q", "origin", "main")
	w.mac.sync()
	w.mac.write("rig.yaml", "sync:\n  branch: main\n  quiet: 10m\n")
	w.mac.sync()
	if _, err := os.Stat(hookFile); err != nil {
		t.Error("sync removed the hook for an edit of rig.yaml nobody committed")
	}
}

// Sync makes the hook match the rig.yaml its update brought, before it pushes: a commit that turns
// the hook on installs it, and one that turns it off removes it.
func TestSyncMakesTheHookMatchTheRigYAMLItTookIn(t *testing.T) {
	w := setup(t)
	hookFile := filepath.Join(w.mac.repo, ".git", "hooks", "pre-push")
	for _, test := range []struct {
		rig  string
		want bool
	}{
		{"hooks: {pre-push: true}\nsync:\n  branch: main\n  quiet: 10m\n", true},
		{"hooks: {pre-push: false}\nsync:\n  branch: main\n  quiet: 10m\n", false},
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
