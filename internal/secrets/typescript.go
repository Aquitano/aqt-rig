package secrets

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/Aquitano/aqt-rig/internal/command"
	"github.com/Aquitano/aqt-rig/internal/rigdata"
)

// TSConfig is the file that tells tsc what to check. A repo without one has no type check.
const TSConfig = "tsconfig.json"

func (t Tools) HasTSConfig() bool {
	info, err := os.Stat(filepath.Join(t.Repo, TSConfig))
	return err == nil && info.Mode().IsRegular()
}

// HasTypeScript says the pinned tsc can run here.
func (t Tools) HasTypeScript(ctx context.Context) bool {
	_, err := t.typeScript(ctx)
	return err == nil
}

// typeScript is the tsc to run: the first on the tool path that is the pinned version, else
// aqt-rig's own copy. Another version is passed over, so every machine and the pre-push hook
// give one verdict on the same commit.
func (t Tools) typeScript(ctx context.Context) (string, error) {
	want := "Version " + TypeScript.Version()
	for _, dir := range filepath.SplitList(t.typeScriptPath()) {
		if tool, ok := command.Find("tsc", dir, t.Getenv); ok && t.version(ctx, tool) == want {
			return tool, nil
		}
	}
	if t.HasOwn(ctx, TypeScript) {
		return t.Own(TypeScript), nil
	}
	return "", fmt.Errorf("no tsc %s is on the tool path or in aqt-rig's state folder: %w", TypeScript.Version(), command.ErrNotFound)
}

// typeScriptPath is PATH, then the folders installers add, as for Varlock.
func (t Tools) typeScriptPath() string {
	return strings.Join(append([]string{t.Getenv("PATH")}, command.ToolDirs(t.Home, t.Getenv)...), string(os.PathListSeparator))
}

// TypeCheckTimeout bounds one run of tsc.
const TypeCheckTimeout = 2 * time.Minute

// TypeCheck returns tsc's diagnostics and the files it checked, without colour.
// It writes nothing into the repo, whatever the tsconfig.json says about output. Its error is
// why tsc did not run, or how it exited.
func (t Tools) TypeCheck(ctx context.Context) ([]byte, error) {
	program, err := t.typeScript(ctx)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, TypeCheckTimeout)
	defer cancel()
	args := []string{
		"--project", TSConfig, "--noEmit", "--incremental", "false",
		"--composite", "false", "--pretty", "false", "--noCheck", "false", "--listFilesOnly", "false",
		"--explainFiles", "false", "--listFiles",
	}
	if rigdata.MapperReady(t.Repo) {
		args = append(args, "--runExternalCode")
	}
	cmd := exec.CommandContext(ctx, program, args...)
	cmd.Dir = t.Repo
	// The PATH it was found on, since an npm tsc starts node from there.
	cmd.Env = command.WithEnv(t.Environ, map[string]string{
		"PATH": t.typeScriptPath(), "AQT_RIG_HOME": t.Home, rigdata.Once: "1",
	})
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	err = command.Exec(ctx, cmd)
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return nil, fmt.Errorf("tsc did not finish within %s", TypeCheckTimeout)
	}
	return out.Bytes(), err
}
