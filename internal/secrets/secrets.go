// Package secrets reads the values rig.ts uses through Varlock, which takes them from .env.schema,
// .env.local and wherever the schema says, and downloads the pinned tools aqt-rig runs.
package secrets

import (
	"bytes"
	"context"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/Aquitano/aqt-rig/internal/command"
)

// serviceTokens are the names a 1Password service-account token goes by: 1Password's own and the
// one Varlock's docs use. Such a token never reaches rig.ts or a --version probe, even when the
// schema does not mark it @internal.
var serviceTokens = []string{"OP_SERVICE_ACCOUNT_TOKEN", "OP_TOKEN"}

func isServiceToken(name string) bool {
	return slices.ContainsFunc(serviceTokens, func(token string) bool { return strings.EqualFold(name, token) })
}

const (
	Schema = ".env.schema"
	// Local is the gitignored file with this machine's own values, which Varlock reads by itself.
	Local = ".env.local"
	// ProfileVariable names the profile of every Varlock run, so a schema that starts with
	// @currentEnv=$RIG_PROFILE layers the files of that profile.
	ProfileVariable = "RIG_PROFILE"
)

// ProfileFiles are the files Varlock layers over .env.local for profile once the schema sets
// @currentEnv=$RIG_PROFILE: the committed one, then this machine's own.
func ProfileFiles(profile string) (committed, local string) {
	return ".env." + profile, ".env." + profile + ".local"
}

// CommittedValues is the committed values file of profile, an input of its plan, and false for
// no profile, or for the profile named local, whose file would be this machine's own .env.local.
func CommittedValues(profile string) (string, bool) {
	committed, _ := ProfileFiles(profile)
	return committed, profile != "" && !strings.EqualFold(committed, Local)
}

const timeout = 2 * time.Minute

// quiet is the environment every run of a tool gets, the --version probe included: Varlock sends
// no telemetry and writes no id into the home folder, and mise installs nothing.
var quiet = map[string]string{
	"VARLOCK_TELEMETRY_DISABLED":  "true",
	"DO_NOT_TRACK":                "1",
	"MISE_AUTO_INSTALL":           "false",
	"MISE_NOT_FOUND_AUTO_INSTALL": "false",
}

// Tools runs varlock in the repo with Varlock's telemetry off.
type Tools struct {
	Home    string
	Repo    string
	Getenv  func(string) string
	Environ []string
	// Profile is the profile whose values Varlock loads, given to it as RIG_PROFILE.
	Profile string
	// hide are variables left out of Varlock's environment.
	hide []string
	// resolved caches the Varlock lookup across calls on copies returned by Resolve.
	resolved bool
	found    bool
	program  string
	path     string
}

// toolPath ends with aqt-rig's own copy of Varlock.
func (t Tools) toolPath() string {
	dirs := append([]string{t.Getenv("PATH")}, command.ToolDirs(t.Home, t.Getenv)...)
	dirs = append(dirs, filepath.Dir(t.Own(Varlock)))
	return strings.Join(dirs, string(os.PathListSeparator))
}

// findIn is name in one folder of the tool path, made absolute, since the tools run in the repo
// and a relative folder names one relative to where aqt-rig started.
func (t Tools) findIn(dir, name string) (string, bool) {
	tool, ok := command.Find(name, dir, t.Getenv)
	if !ok {
		return "", false
	}
	abs, err := filepath.Abs(tool)
	return abs, err == nil
}

// find is the program to start for name, and whether it can run: the first on the tool path
// that answers --version in the repo's folder, which a mise shim with no version there does not,
// else aqt-rig's own copy. With neither, the first that failed is still returned, since what it
// prints says why.
func (t Tools) find(ctx context.Context, name, path string) (string, bool) {
	seen := map[string]bool{}
	keyOf := func(p string) string {
		p = filepath.Clean(p)
		if runtime.GOOS == "windows" {
			return strings.ToLower(p)
		}
		return p
	}
	var failed string
	for _, dir := range filepath.SplitList(path) {
		tool, ok := t.findIn(dir, name)
		if !ok {
			continue
		}
		key := keyOf(tool)
		if seen[key] {
			continue
		}
		seen[key] = true
		if t.version(ctx, tool) != "" {
			return tool, true
		}
		if failed == "" {
			failed = tool
		}
	}
	own := t.Own(Tool(name))
	if !seen[keyOf(own)] && t.HasOwn(ctx, Tool(name)) {
		return own, true
	}
	return failed, false
}

// Resolve looks up Varlock once and returns a copy of t that reuses the result across calls,
// together with whether a working Varlock was found.
func (t Tools) Resolve(ctx context.Context) (Tools, bool) {
	if t.resolved {
		return t, t.found
	}
	t.path = t.toolPath()
	t.program, t.found = t.find(ctx, string(Varlock), t.path)
	t.resolved = true
	return t, t.found
}

// varlock returns what Varlock wrote. Callers decide whether its stderr may be shown.
// It comes from PATH first, so the version a terminal runs wins over mise's shims, which fail in
// a folder that pins no version; the timer's short PATH still finds the shims.
func (t Tools) varlock(ctx context.Context, args ...string) (stdout []byte, stderr string, err error) {
	path, program := t.path, t.program
	if !t.resolved {
		path = t.toolPath()
		program, _ = t.find(ctx, string(Varlock), path)
	}
	if program == "" {
		err := fmt.Errorf("varlock is not on the tool path: %w", command.ErrNotFound)
		if hint := t.MissingHint(Varlock); hint != "" {
			err = fmt.Errorf("%w; %s", err, hint)
		}
		return nil, "", err
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	// The _VARLOCK_* and __VARLOCK_* state of an aqt-rig started under varlock run would make
	// Varlock reuse that run's values instead of loading this schema.
	environ := slices.DeleteFunc(slices.Clone(t.Environ), func(entry string) bool {
		key, _, _ := strings.Cut(entry, "=")
		upper := strings.ToUpper(key)
		return strings.HasPrefix(upper, "_VARLOCK_") || strings.HasPrefix(upper, "__VARLOCK_") ||
			slices.ContainsFunc(t.hide, func(hidden string) bool { return strings.EqualFold(key, hidden) })
	})
	cmd := exec.CommandContext(ctx, program, args...)
	cmd.Dir = t.Repo
	settings := map[string]string{
		"PATH": path,
		// Varlock colours its text when it sees CI, which breaks reading lines such as Description:.
		"NO_COLOR":    "1",
		"FORCE_COLOR": "0",
	}
	if t.Profile != "" {
		settings[ProfileVariable] = t.Profile
	}
	maps.Copy(settings, quiet)
	cmd.Env = command.WithEnv(environ, settings)
	var out, errOut bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errOut
	err = command.Exec(ctx, cmd)
	return out.Bytes(), errOut.String(), err
}

func (t Tools) HasSchema() bool {
	_, err := os.Stat(filepath.Join(t.Repo, Schema))
	return err == nil
}

// HasVarlock says Varlock can run here.
func (t Tools) HasVarlock(ctx context.Context) bool {
	if t.resolved {
		return t.found
	}
	_, ok := t.find(ctx, string(Varlock), t.toolPath())
	return ok
}

func (t Tools) version(ctx context.Context, tool string) string {
	version, _ := t.answerVersion(ctx, tool)
	return version
}

// answerVersion runs tool --version in the repo's folder, with quiet set.
func (t Tools) answerVersion(ctx context.Context, tool string) (string, error) {
	probe, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	withoutToken := slices.DeleteFunc(slices.Clone(t.Environ), func(entry string) bool {
		key, _, _ := strings.Cut(entry, "=")
		return isServiceToken(key)
	})
	env := command.WithEnv(withoutToken, quiet)
	out, err := command.Real(t.Repo, t.Getenv, env)(probe, tool, "--version")
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(out)), nil
}
