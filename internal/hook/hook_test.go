package hook_test

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/Aquitano/aqt-rig/internal/hook"
	"github.com/Aquitano/aqt-rig/internal/links"
)

// A pre-push that is a link, even one that leads nowhere, is not aqt-rig's: it stays, and no
// hook is written through it.
func TestAPrePushThatIsALinkStaysAndIsNeverWrittenThrough(t *testing.T) {
	base := t.TempDir()
	gitconfig := filepath.Join(base, "gitconfig")
	if err := os.WriteFile(gitconfig, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GIT_CONFIG_GLOBAL", gitconfig)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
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
	result, err := hook.Ensure(context.Background(), repo, true)
	if err != nil || result.Outcome != hook.Foreign {
		t.Errorf("Ensure = %+v, %v", result, err)
	}
	if err := os.MkdirAll(filepath.Dir(outside), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := hook.Ensure(context.Background(), repo, true); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(outside); err == nil {
		t.Error("Ensure wrote the hook through the link, outside the hooks folder")
	}
}

func TestAHooksPathThatLinksOutOfTheGitFolderGetsNoHook(t *testing.T) {
	base := t.TempDir()
	t.Setenv("GIT_CONFIG_GLOBAL", filepath.Join(base, "gitconfig"))
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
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
	result, err := hook.Ensure(context.Background(), repo, true)
	if err != nil || result.Outcome != hook.Outside {
		t.Errorf("Ensure = %+v, %v", result, err)
	}
	if _, err := os.Stat(filepath.Join(outside, "new")); err == nil {
		t.Error("Ensure wrote through core.hooksPath's link, outside the git folder")
	}
}

func TestAHookOffNeverRemovesAqtRigsHookOutsideTheGitFolder(t *testing.T) {
	base := t.TempDir()
	t.Setenv("GIT_CONFIG_GLOBAL", filepath.Join(base, "gitconfig"))
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	repo := filepath.Join(base, "repo")
	if out, err := exec.Command("git", "init", "-q", repo).CombinedOutput(); err != nil {
		t.Fatalf("git init: %v %s", err, out)
	}
	outside := filepath.Join(base, "shared-hooks")
	if err := os.Mkdir(outside, 0o755); err != nil {
		t.Fatal(err)
	}
	hooks := filepath.Join(repo, ".git", "shared-hooks")
	if err := links.Make(hooks, outside); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(outside, "pre-push"), []byte(hook.Script), 0o755); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("git", "-C", repo, "config", "core.hooksPath", hooks).CombinedOutput(); err != nil {
		t.Fatalf("git config: %v %s", err, out)
	}
	if result, err := hook.Ensure(context.Background(), repo, false); err != nil || result.Outcome == hook.Removed {
		t.Errorf("Ensure = %+v, %v", result, err)
	}
	if _, err := os.Stat(filepath.Join(outside, "pre-push")); err != nil {
		t.Errorf("the hook outside the git folder is gone: %v", err)
	}
}
