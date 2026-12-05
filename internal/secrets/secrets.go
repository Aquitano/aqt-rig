// Package secrets keeps the values every machine shares encrypted in the repo: SOPS holds
// them, an age key per machine reads them, and Varlock checks them against .env.schema.
package secrets

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"filippo.io/age"

	"github.com/Aquitano/aqt-rig/internal/command"
)

const (
	File   = "secrets.sops.json"
	Schema = ".env.schema"
	// Local is the gitignored file with this machine's own values, which Varlock reads by itself.
	Local = ".env.local"
	Rules = ".sops.yaml"
)

const timeout = 2 * time.Minute

// KeyFile is this machine's age key.
func KeyFile(home string) string {
	return filepath.Join(home, ".config", "aqt-rig", "age.key")
}

// Names lists the names in the repo's encrypted file, which SOPS leaves readable, so no key is
// needed. A repo without the file has none.
func Names(repo string) ([]string, error) {
	path := filepath.Join(repo, File)
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var doc map[string]json.RawMessage
	if err := json.Unmarshal(data, &doc); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	names := make([]string, 0, len(doc))
	for name := range doc {
		if name != "sops" {
			names = append(names, name)
		}
	}
	slices.Sort(names)
	return names, nil
}

// Key returns this machine's age public key, and makes the key first when there is none.
func Key(home string) (recipient string, created bool, err error) {
	path := KeyFile(home)
	recipient, err = readKey(path)
	if !errors.Is(err, fs.ErrNotExist) {
		return recipient, false, err
	}
	identity, err := age.GenerateHybridIdentity()
	if err != nil {
		return "", false, err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return "", false, err
	}
	recipient = identity.Recipient().String()
	text := fmt.Sprintf("# created by aqt-rig on %s\n# public key: %s\n%s\n", time.Now().UTC().Format(time.RFC3339), recipient, identity)
	if err := createOnce(path, text); errors.Is(err, fs.ErrExist) {
		// Another run made the key first; a link to nothing reads as missing and fails here.
		recipient, err = readKey(path)
		return recipient, false, err
	} else if err != nil {
		return "", false, err
	}
	return recipient, true, nil
}

func readKey(path string) (string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	identities, err := age.ParseIdentities(bytes.NewReader(data))
	if err != nil {
		return "", fmt.Errorf("%s: %w", path, err)
	}
	for _, identity := range identities {
		if hybrid, ok := identity.(*age.HybridIdentity); ok {
			return hybrid.Recipient().String(), nil
		}
	}
	return "", fmt.Errorf("%s holds no post-quantum age key", path)
}

// createOnce writes text to a file beside path, which CreateTemp makes readable by its owner
// only, and links it there, so path appears complete or not at all, and fails with fs.ErrExist
// when path is already taken.
func createOnce(path, text string) (err error) {
	file, err := os.CreateTemp(filepath.Dir(path), ".age.key-*")
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, os.Remove(file.Name())) }()
	if _, err := file.WriteString(text); err != nil {
		return errors.Join(err, file.Close())
	}
	if err := file.Close(); err != nil {
		return err
	}
	return os.Link(file.Name(), path)
}

// Tools runs sops and varlock in the repo with this machine's key and Varlock's telemetry off.
type Tools struct {
	Home    string
	Repo    string
	Getenv  func(string) string
	Environ []string
	// hide are variables left out of the tools' environment, and add are variables set in it.
	hide    []string
	add     map[string]string
	varlock string
	token   string
}

// toolPath ends with aqt-rig's own copies, so the sops a Varlock loader runs is found there too.
func (t Tools) toolPath() string {
	dirs := append([]string{t.Getenv("PATH")}, command.ToolDirs(t.Home, t.Getenv)...)
	dirs = append(dirs, filepath.Dir(t.Own(Varlock)), filepath.Dir(t.Own(Sops)))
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

func isShim(tool string) bool {
	return filepath.Base(filepath.Dir(tool)) == "shims"
}

// find is the program run starts for name, and whether it can run: the first on the tool path
// that answers --version in the repo's folder, which a mise shim with no version there does not,
// else aqt-rig's own copy. With neither, the first that failed is still returned, since what it
// prints says why.
func (t Tools) find(ctx context.Context, name, path string) (string, bool) {
	var failed string
	for _, dir := range filepath.SplitList(path) {
		tool, ok := t.findIn(dir, name)
		if !ok {
			continue
		}
		if t.version(ctx, tool) != "" {
			return tool, true
		}
		if failed == "" {
			failed = tool
		}
	}
	if t.HasOwn(ctx, Tool(name)) {
		return t.Own(Tool(name)), true
	}
	return failed, false
}

// run returns what the program wrote. Callers decide whether its stderr may be shown.
// The tools come from PATH first, so the versions a terminal runs win over mise's shims, which
// fail in a folder that pins no version; the timer's short PATH still finds the shims.
func (t Tools) run(ctx context.Context, stdin io.Reader, name string, args ...string) (stdout []byte, stderr string, err error) {
	path := t.toolPath()
	var program, token string
	if name == "varlock" {
		program, token, err = t.resolveVarlock(ctx, path)
		if err != nil {
			return nil, "", err
		}
		// Varlock's loader runs the first sops on PATH, which may be a failing shim that find
		// passed over.
		if t.UsesSops() {
			if sops, ok := t.find(ctx, string(Sops), path); ok {
				if first, _ := command.Find(string(Sops), path, t.Getenv); first != sops {
					path = filepath.Dir(sops) + string(os.PathListSeparator) + path
				}
			}
		}
	} else {
		program, _ = t.find(ctx, name, path)
	}
	if program == "" {
		err := fmt.Errorf("%s is not on the tool path: %w", name, command.ErrNotFound)
		if hint := t.MissingHint(Tool(name)); hint != "" {
			err = fmt.Errorf("%w; %s", err, hint)
		}
		return nil, "", err
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	// SOPS_* settings from the shell, such as SOPS_AGE_RECIPIENTS, would win over .sops.yaml, and
	// the _VARLOCK_* and __VARLOCK_* state of an aqt-rig started under varlock run would make
	// Varlock reuse that run's values instead of loading this schema.
	environ := slices.DeleteFunc(slices.Clone(t.Environ), func(entry string) bool {
		key, _, _ := strings.Cut(entry, "=")
		upper := strings.ToUpper(key)
		return strings.HasPrefix(upper, "SOPS_") || strings.HasPrefix(upper, "_VARLOCK_") || strings.HasPrefix(upper, "__VARLOCK_") ||
			slices.ContainsFunc(t.hide, func(hidden string) bool { return strings.EqualFold(key, hidden) })
	})
	cmd := exec.CommandContext(ctx, program, args...)
	cmd.Dir = t.Repo
	set := map[string]string{
		"PATH":                        path,
		"SOPS_AGE_KEY_FILE":           KeyFile(t.Home),
		"VARLOCK_TELEMETRY_DISABLED":  "true",
		"DO_NOT_TRACK":                "1",
		"MISE_AUTO_INSTALL":           "false",
		"MISE_NOT_FOUND_AUTO_INSTALL": "false",
		// Varlock colours its text when it sees CI, which breaks reading lines such as Description:.
		"NO_COLOR":    "1",
		"FORCE_COLOR": "0",
	}
	for name, value := range t.add {
		if !reserved(name) {
			set[name] = value
		}
	}
	if token != "" && name == "varlock" {
		set[OnePasswordToken] = token
	}
	cmd.Env = command.WithEnv(environ, set)
	cmd.Stdin = stdin
	var out, errOut bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errOut
	err = command.Exec(ctx, cmd)
	return out.Bytes(), errOut.String(), err
}

func (t Tools) sops(ctx context.Context, stdin io.Reader, args ...string) ([]byte, error) {
	out, stderr, err := t.run(ctx, stdin, "sops", args...)
	if err != nil && !errors.Is(err, command.ErrNotFound) {
		if firstLine(stderr) == miseShim(Sops) {
			return out, fmt.Errorf("mise has no version of sops for this folder; %s", OrPin(t.InstallHint(Sops), "in a mise file the profile links"))
		}
		return out, command.NewError("sops", args, firstLine(stderr), err)
	}
	return out, err
}

// logLine is a line sops logs while it works, which comes before the error: "2026/12/02
// 19:00:22 Syncing keys for file ..." from updatekeys, or "[AGE]\t time=... level=info msg=..."
// with --verbose.
var logLine = regexp.MustCompile(`^(?:\d{4}/\d{2}/\d{2} \d{2}:\d{2}:\d{2} |(?:\[\w+\]\s+)?(?:time=\S+ level=(?:info|debug) |INFO\[))`)

// firstLine is the first line of what sops printed that is not one of its log lines.
func firstLine(text string) string {
	for line := range strings.Lines(text) {
		if line = strings.TrimSpace(line); line != "" && !logLine.MatchString(line) {
			return line
		}
	}
	return strings.TrimSpace(text)
}

// ErrCannotDecrypt is a file SOPS has no key for on this machine.
var ErrCannotDecrypt = errors.New("cannot decrypt " + File)

// noKey is how sops says none of its keys opens the file: its exit code, or its message, since
// the mise shim on Windows exits 1 for every failure.
func noKey(failed *command.Error) bool {
	return failed.Code == 128 || strings.HasPrefix(failed.Stderr, "Failed to get the data key")
}

// Decrypt returns the values in the repo's encrypted file. A file this machine has no key for
// fails with ErrCannotDecrypt; one that fails its integrity check, or that sops cannot run on,
// fails with another error.
func (t Tools) Decrypt(ctx context.Context) (map[string]string, error) {
	out, err := t.sops(ctx, nil, "decrypt", "--output-type", "json", File)
	if failed, ok := errors.AsType[*command.Error](err); ok && noKey(failed) {
		return nil, fmt.Errorf("%w with the key in %s: %w", ErrCannotDecrypt, KeyFile(t.Home), err)
	}
	if err != nil {
		return nil, fmt.Errorf("%s: %w", File, err)
	}
	var raw map[string]*string
	if err := json.Unmarshal(out, &raw); err != nil {
		return nil, fmt.Errorf("%s must be a flat object of strings: %w", File, err)
	}
	values := make(map[string]string, len(raw))
	for name, value := range raw {
		if value == nil {
			return nil, fmt.Errorf("%s must be a flat object of strings: %s is null", File, name)
		}
		values[name] = *value
	}
	return values, nil
}
