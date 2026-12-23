package hook_test

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/Aquitano/aqt-rig/internal/hook"
	"github.com/Aquitano/aqt-rig/internal/links"
	"github.com/Aquitano/aqt-rig/internal/rigtest"
)

func TestMain(m *testing.M) {
	os.Exit(rigtest.Run(m, "")) //nolint:forbidigo // A test binary has no main to return the code to.
}

// A pre-push that is a link, even one that leads nowhere, is not aqt-rig's: it stays, and no
// hook is written through it.
func TestAPrePushThatIsALinkStaysAndIsNeverWrittenThrough(t *testing.T) {
	base := t.TempDir()
	repo := filepath.Join(base, "repo")
	if out, err := exec.Command("git", "init", "-q", repo).CombinedOutput(); err != nil {
		t.Fatalf("git init: %v %s", err, out)
	}
	hooks := filepath.Join(repo, ".git", "hooks")
	if err := os.MkdirAll(hooks, 0o755); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(base, "outside", "pre-push")
	if err := os.Symlink(outside, filepath.Join(hooks, "pre-push")); err != nil {
		t.Skipf("this machine cannot make links: %v", err)
	}
	result, err := hook.Ensure(context.Background(), repo)
	if err != nil || result.Outcome != hook.Foreign {
		t.Errorf("Ensure = %+v, %v", result, err)
	}
	if err := os.MkdirAll(filepath.Dir(outside), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := hook.Ensure(context.Background(), repo); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(outside); err == nil {
		t.Error("Ensure wrote the hook through the link, outside the hooks folder")
	}
}

func TestAHooksPathThatLinksOutOfTheGitFolderGetsNoHook(t *testing.T) {
	base := t.TempDir()
	repo := filepath.Join(base, "repo")
	if out, err := exec.Command("git", "init", "-q", repo).CombinedOutput(); err != nil {
		t.Fatalf("git init: %v %s", err, out)
	}
	hooks := filepath.Join(repo, ".git", "shared-hooks")
	outside := filepath.Join(base, "shared-hooks")
	if err := os.Mkdir(outside, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := links.Make(hooks, outside); err != nil {
		t.Fatal(err)
	}
	// Git resolves links only in the part of core.hooksPath that exists.
	if out, err := exec.Command("git", "-C", repo, "config", "core.hooksPath", filepath.Join(hooks, "new", "pre-push.d")).CombinedOutput(); err != nil {
		t.Fatalf("git config: %v %s", err, out)
	}
	result, err := hook.Ensure(context.Background(), repo)
	if err != nil || result.Outcome != hook.Outside {
		t.Errorf("Ensure = %+v, %v", result, err)
	}
	if _, err := os.Stat(filepath.Join(outside, "new")); err == nil {
		t.Error("Ensure wrote through core.hooksPath's link, outside the git folder")
	}
}

// A hook an earlier release wrote, which named hooks.pre-push in rig.yaml, is aqt-rig's, so the new
// one replaces it. So it does with one git would skip, since it is not executable.
func TestAHookOfAnEarlierReleaseIsReplaced(t *testing.T) {
	repo := filepath.Join(t.TempDir(), "repo")
	if out, err := exec.Command("git", "init", "-q", repo).CombinedOutput(); err != nil {
		t.Fatalf("git init: %v %s", err, out)
	}
	path := filepath.Join(repo, ".git", "hooks", "pre-push")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	earlier := "#!/bin/sh\n# Written by aqt-rig for hooks.pre-push in rig.yaml; aqt-rig replaces or removes this file.\naqt-rig hook pre-push \"$@\"\n"
	if err := os.WriteFile(path, []byte(earlier), 0o755); err != nil {
		t.Fatal(err)
	}
	installs := func(when string) {
		t.Helper()
		result, err := hook.Ensure(context.Background(), repo)
		if data, _ := os.ReadFile(path); err != nil || result.Outcome != hook.Installed || string(data) != hook.Script {
			t.Errorf("%s: Ensure = %+v, %v; the hook holds:\n%s", when, result, err, data)
		}
		if info, err := os.Stat(path); err != nil || runtime.GOOS != "windows" && info.Mode().Perm()&0o100 == 0 {
			t.Errorf("%s: git skips the hook, which is not executable (%v)", when, err)
		}
	}
	installs("an earlier hook")
	if runtime.GOOS == "windows" {
		return
	}
	if err := os.Chmod(path, 0o644); err != nil {
		t.Fatal(err)
	}
	installs("a hook that is not executable")
}

// In a partial clone, or one that lost an object, git may have no content for rig.yaml. That is no
// commit without one, so the push does not go ahead unchecked.
func TestAPushWhoseRigYAMLGitCannotReadIsRefused(t *testing.T) {
	repo := t.TempDir()
	git := func(args ...string) string {
		t.Helper()
		out, err := exec.Command("git", append([]string{"-C", repo}, args...)...).CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	git("init", "-q")
	if err := os.WriteFile(filepath.Join(repo, "rig.yaml"), []byte("sync: {branch: main}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	git("add", "-A")
	git("commit", "-q", "--no-gpg-sign", "-m", "a")
	head, blob := git("rev-parse", "HEAD"), git("rev-parse", "HEAD:rig.yaml")
	if err := os.Remove(filepath.Join(repo, ".git", "objects", blob[:2], blob[2:])); err != nil {
		t.Fatal(err)
	}
	refs := "refs/heads/main " + head + " refs/heads/main " + strings.Repeat("0", 40) + "\n"
	if err := hook.PrePush(t.Context(), repo, "origin", strings.NewReader(refs), nil); err == nil || !strings.Contains(err.Error(), "git has no content for rig.yaml") {
		t.Errorf("PrePush = %v", err)
	}
}
