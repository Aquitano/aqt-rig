package rigtest

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

const gitconfig = "[user]\n\tname = test\n\temail = test@example.test\n[init]\n\tdefaultBranch = main\n" +
	"[core]\n\tautocrlf = false\n\tfsmonitor = false\n\tfscache = true\n\tpreloadIndex = true\n" +
	"[gc]\n\tauto = 0\n[maintenance]\n\tauto = false\n[commit]\n\tgpgsign = false\n[credential]\n\thelper =\n"

// Run runs the tests of a package with one git config of their own, which more can extend or
// override, without any GIT_ variable from the environment, such as the GIT_DIR a git hook sets
// or a developer's GIT_TEMPLATE_DIR, and without an aqt-rig on PATH, which the pre-push hook a
// test's sync or apply installs would run on the test's pushes.
// TestMain calls it, as a test that changes the environment cannot run in parallel.
func Run(m *testing.M, more string) int {
	dir, err := os.MkdirTemp("", "aqt-rig-git-")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	defer func() { _ = os.RemoveAll(dir) }()
	file := filepath.Join(dir, "gitconfig")
	if err := os.WriteFile(file, []byte(gitconfig+more), 0o600); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	for _, entry := range os.Environ() {
		name, _, _ := strings.Cut(entry, "=")
		if !strings.HasPrefix(strings.ToUpper(name), "GIT_") {
			continue
		}
		if err := os.Unsetenv(name); err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
	}
	for name, value := range map[string]string{"GIT_CONFIG_GLOBAL": file, "GIT_CONFIG_NOSYSTEM": "1", "PATH": WithoutAqtRig(os.Getenv("PATH"))} {
		if err := os.Setenv(name, value); err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
	}
	return m.Run()
}

// WithoutAqtRig is a PATH without the folders that hold an aqt-rig.
func WithoutAqtRig(path string) string {
	var kept []string
	for _, dir := range filepath.SplitList(path) {
		if _, err := exec.LookPath(filepath.Join(dir, "aqt-rig")); err != nil {
			kept = append(kept, dir)
		}
	}
	return strings.Join(kept, string(os.PathListSeparator))
}
