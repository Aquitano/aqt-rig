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
	"github.com/Aquitano/aqt-rig/internal/values"
)

const (
	File   = "secrets.sops.json"
	Schema = ".env.schema"
	Rules  = ".sops.yaml"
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
	hide []string
	add  map[string]string
}

// run returns what the program wrote. Callers decide whether its stderr may be shown.
// The tools come from PATH first, so the versions a terminal runs win over mise's shims, which
// fail in a folder that pins no version; the timer's short PATH still finds the shims.
func (t Tools) run(ctx context.Context, stdin io.Reader, name string, args ...string) (stdout []byte, stderr string, err error) {
	path := strings.Join(append([]string{t.Getenv("PATH")}, command.ToolDirs(t.Home, t.Getenv)...), string(os.PathListSeparator))
	program, ok := command.Find(name, path, t.Getenv)
	if !ok {
		return nil, "", fmt.Errorf("%s is not on the tool path: %w", name, command.ErrNotFound)
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	// SOPS_* settings from the shell, such as SOPS_AGE_RECIPIENTS, would win over .sops.yaml.
	environ := slices.DeleteFunc(slices.Clone(t.Environ), func(entry string) bool {
		key, _, _ := strings.Cut(entry, "=")
		return strings.HasPrefix(strings.ToUpper(key), "SOPS_") ||
			slices.ContainsFunc(t.hide, func(hidden string) bool { return strings.EqualFold(key, hidden) })
	})
	cmd := exec.CommandContext(ctx, program, args...)
	cmd.Dir = t.Repo
	set := map[string]string{
		"PATH":                       path,
		"SOPS_AGE_KEY_FILE":          KeyFile(t.Home),
		"VARLOCK_TELEMETRY_DISABLED": "true",
		"DO_NOT_TRACK":               "1",
	}
	for name, value := range t.add {
		if !reserved(name) {
			set[name] = value
		}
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
		return nil, fmt.Errorf("%w: %w", ErrCannotDecrypt, err)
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

var declaration = regexp.MustCompile(`^(?:export\s+)?([A-Za-z_][A-Za-z0-9_]*)\s*=`)

// Declared lists the names .env.schema declares, read without Varlock, so apply needs neither
// Varlock nor a shell. Lines inside a quoted value that spans lines declare nothing.
func Declared(repo string) ([]string, error) {
	data, err := os.ReadFile(filepath.Join(repo, Schema))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var names []string
	var open string
	for line := range strings.Lines(string(data)) {
		line = strings.TrimSpace(line)
		if open != "" {
			if strings.Contains(line, open) {
				open = ""
			}
			continue
		}
		m := declaration.FindStringSubmatch(line)
		if m == nil {
			continue
		}
		if !slices.Contains(names, m[1]) {
			names = append(names, m[1])
		}
		open = unclosedQuote(strings.TrimSpace(line[len(m[0]):]))
	}
	return names, nil
}

// unclosedQuote is the quote a value opens and does not close on its line, such as `"` or `"""`.
func unclosedQuote(value string) string {
	for _, quote := range []string{`"""`, `'''`, "```", `"`, `'`, "`"} {
		if strings.HasPrefix(value, quote) {
			if strings.Contains(value[len(quote):], quote) {
				return ""
			}
			return quote
		}
	}
	return ""
}

// Shared is what the repo holds for every machine.
type Shared struct {
	// Names are the names .env.schema declares or secrets.sops.json holds. Each is secret, and
	// none is asked for at a terminal.
	Names []string
	// Values are nil when the file could not be decrypted, and Unread says why.
	Values map[string]string
	Unread error
	stored []string
}

// Read returns the shared names and, when this machine can decrypt the file, its values. Its
// error is a file that cannot be read at all.
func (t Tools) Read(ctx context.Context) (Shared, error) {
	declared, err := Declared(t.Repo)
	if err != nil {
		return Shared{}, err
	}
	stored, err := Names(t.Repo)
	if err != nil {
		return Shared{}, err
	}
	names := slices.Concat(declared, stored)
	slices.Sort(names)
	shared := Shared{Names: slices.Compact(names), stored: stored}
	if len(stored) > 0 {
		shared.Values, shared.Unread = t.Decrypt(ctx)
	}
	return shared, nil
}

// Unavailable are the shared names without a value here: declared but never set, or stored
// where this machine cannot decrypt them, and set by nothing else. A template waits for them
// rather than fall back to its default.
func (s Shared) Unavailable(variables map[string]string) []string {
	var names []string
	for _, name := range s.Names {
		if _, set := variables[name]; !set {
			names = append(names, name)
		}
	}
	return names
}

// Hidden are the values output must never show: the machine's secret values and every shared
// value, whatever its name.
func (s Shared) Hidden(machine map[string]string) []string {
	hidden := values.Hidden(machine)
	for _, value := range s.Values {
		if value != "" {
			hidden = append(hidden, value)
		}
	}
	return hidden
}

// Hint says how to get the shared values among missing, or nothing when none is shared.
func (s Shared) Hint(missing []string) string {
	in := func(names []string) bool {
		return slices.ContainsFunc(missing, func(name string) bool { return slices.Contains(names, name) })
	}
	switch {
	case errors.Is(s.Unread, ErrCannotDecrypt) && in(s.stored):
		return "this machine cannot decrypt " + File + "; on a machine that can, run aqt-rig secret allow with the key aqt-rig secret key prints here"
	case s.Unread != nil && in(s.stored):
		return "aqt-rig cannot read " + File + "; see the secrets warning"
	case in(s.Names):
		return "store the value with aqt-rig secret set"
	}
	return ""
}
