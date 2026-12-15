package sync_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Aquitano/aqt-rig/internal/hook"
	"github.com/Aquitano/aqt-rig/internal/sync"
)

// Sync installs the pre-push hook before it pushes, without a setting, so a push the owner makes
// from a clone only sync set up is checked too. A dry run changes nothing.
func TestSyncInstallsThePrePushHook(t *testing.T) {
	mac := setup(t).mac
	hookFile := filepath.Join(mac.repo, ".git", "hooks", "pre-push")
	mac.syncWith(sync.Options{DryRun: true})
	if _, err := os.Stat(hookFile); err == nil {
		t.Error("a dry run installed the hook")
	}
	mac.sync()
	if data, err := os.ReadFile(hookFile); err != nil || string(data) != hook.Script {
		t.Errorf("sync did not install the hook: %v\n%s", err, strings.Join(mac.lines, "\n"))
	}
}
