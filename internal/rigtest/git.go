package rigtest

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

const gitconfig = "[user]\n\tname = test\n\temail = test@example.test\n[init]\n\tdefaultBranch = main\n" +
	"[core]\n\tautocrlf = false\n\tfsmonitor = false\n\tfscache = true\n\tpreloadIndex = true\n" +
	"[gc]\n\tauto = 0\n[maintenance]\n\tauto = false\n[commit]\n\tgpgsign = false\n[credential]\n\thelper =\n"

// Run runs the tests of a package with one git config of their own, which more can extend or
// override, without any GIT_ variable from the environment, such as the GIT_DIR a git hook sets
// or a developer's GIT_TEMPLATE_DIR, and with an aqt-rig first on PATH that does nothing, so the
// pre-push hook a test's sync or apply installs never runs the developer's aqt-rig on the test's
// pushes.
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
	bin, err := passingAqtRig(dir)
	if err != nil {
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
	for name, value := range map[string]string{"GIT_CONFIG_GLOBAL": file, "GIT_CONFIG_NOSYSTEM": "1", "PATH": bin + string(os.PathListSeparator) + os.Getenv("PATH")} {
		if err := os.Setenv(name, value); err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
	}
	if runtime.GOOS == "windows" {
		// To save or reuse a passing result, go test resolves every path the tests touched, which on
		// Windows takes longer than running them. Without this log it does neither.
		flag.Parse()
		if err := flag.Set("test.testlogfile", ""); err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
	}
	return m.Run()
}

// passingAqtRig writes an aqt-rig that exits 0 into a bin folder in dir and returns the folder: a
// script for the sh that runs git's hooks, and on Windows a .cmd for a lookup that needs an
// extension.
func passingAqtRig(dir string) (string, error) {
	bin := filepath.Join(dir, "bin")
	if err := os.Mkdir(bin, 0o750); err != nil {
		return "", err
	}
	//nolint:gosec // sh runs it only when it is executable.
	if err := os.WriteFile(filepath.Join(bin, "aqt-rig"), []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		return "", err
	}
	if runtime.GOOS == "windows" {
		return bin, os.WriteFile(filepath.Join(bin, "aqt-rig.cmd"), []byte("@exit /b 0\r\n"), 0o600)
	}
	return bin, nil
}
