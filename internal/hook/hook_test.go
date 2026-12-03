package hook_test

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/Aquitano/aqt-rig/internal/hook"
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
