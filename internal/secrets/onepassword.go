package secrets

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/Aquitano/aqt-rig/internal/command"
	"github.com/Aquitano/aqt-rig/internal/state"
)

//nolint:gosec // The preset contains a credential variable name and an empty declaration, not a credential.
const (
	OnePasswordToken         = "OP_SERVICE_ACCOUNT_TOKEN"
	MaxOnePasswordTokenBytes = 16 * 1024
	onePasswordMarker        = "# aqt-rig: 1password "
	onePasswordHeader        = "# @plugin(@varlock/1password-plugin@2.0.7)\n# @initOp(token=$OP_SERVICE_ACCOUNT_TOKEN, allowAppAuth=false)\n# ---\n# @type=opServiceAccountToken @sensitive @internal @optional\nOP_SERVICE_ACCOUNT_TOKEN=\n"
	probeName                = "AQT_RIG_ONEPASSWORD_PROBE"
)

type OnePassword struct{ ref string }

func OnePasswordReference(ref string) (OnePassword, error) {
	path, ok := strings.CutPrefix(ref, "op://")
	parts := strings.Split(path, "/")
	if !ok || len(parts) < 3 || strings.ContainsAny(ref, "\x00\r\n?$") {
		return OnePassword{}, errors.New("give an existing 1Password field reference, such as op://vault/item/field")
	}
	for _, part := range parts {
		if strings.TrimSpace(part) == "" {
			return OnePassword{}, errors.New("the 1Password reference has an empty vault, item or field")
		}
	}
	return OnePassword{ref}, nil
}

func (o OnePassword) Header() string {
	return onePasswordMarker + o.ref + "\n" + onePasswordHeader + "\n# Declare a 1Password-backed value as NAME=op(\"op://vault/item/field\").\n\n"
}

func LoadOnePassword(repo string) (OnePassword, bool, error) {
	data, err := os.ReadFile(filepath.Join(repo, Schema))
	if errors.Is(err, fs.ErrNotExist) {
		return OnePassword{}, false, nil
	}
	if err != nil {
		return OnePassword{}, false, fmt.Errorf("read %s: %w", Schema, err)
	}
	first, _, _ := strings.Cut(string(data), "\n")
	ref, ok := strings.CutPrefix(strings.TrimSuffix(first, "\r"), onePasswordMarker)
	if !ok {
		return OnePassword{}, false, nil
	}
	o, err := OnePasswordReference(ref)
	return o, true, err
}

// varlockPath is the pinned Varlock: one on the tool path that reports the pinned version, else
// aqt-rig's own copy. A mise shim is passed over even when it reports the pinned version in the
// checkout, since secret connect runs Varlock in a temporary folder, where the shim has none.
func (t Tools) varlockPath(ctx context.Context, path string) (string, bool) {
	for _, dir := range filepath.SplitList(path) {
		if tool, ok := t.findIn(dir, "varlock"); ok && !isShim(tool) && t.version(ctx, tool) == varlockVersion {
			return tool, true
		}
	}
	if own := t.Own(Varlock); t.version(ctx, own) == varlockVersion {
		return own, true
	}
	return "", false
}

// resolveVarlock is the Varlock run starts and the token it gets. A repo with the 1Password
// preset never calls find, whose --version probe of each candidate can stall on a mise shim.
func (t Tools) resolveVarlock(ctx context.Context, path string) (string, string, error) {
	if t.varlock != "" {
		return t.varlock, t.token, nil
	}
	_, managed, err := LoadOnePassword(t.Repo)
	if err != nil {
		return "", "", err
	}
	if !managed {
		program, _ := t.find(ctx, string(Varlock), path)
		return program, "", nil
	}
	pinned, ok := t.varlockPath(ctx, path)
	if !ok {
		return "", "", nil
	}
	if ambient := t.Getenv(OnePasswordToken); ambient != "" {
		return pinned, ambient, nil
	}
	token, err := t.savedToken()
	return pinned, token, err
}

func (t Tools) HasSchema() bool {
	_, err := os.Stat(filepath.Join(t.Repo, Schema))
	return err == nil
}

// UsesSops says the repo keeps values for SOPS: it has the encrypted file or SOPS's rules, or
// its schema runs sops with exec() or $(), as the one aqt-rig new writes does before the first
// secret.
func (t Tools) UsesSops() bool {
	for _, name := range []string{File, Rules} {
		if _, err := os.Stat(filepath.Join(t.Repo, name)); err == nil {
			return true
		}
	}
	schema, err := os.ReadFile(filepath.Join(t.Repo, Schema))
	return err == nil && runsSops.Match(schema)
}

var runsSops = regexp.MustCompile("(exec\\(\\s*[\"'`]|\\$\\(\\s*)sops\\s")

// HasVarlock says Varlock can run here. pinned asks for the version aqt-rig pins.
func (t Tools) HasVarlock(ctx context.Context, pinned bool) bool {
	path := t.toolPath()
	if pinned {
		_, ok := t.varlockPath(ctx, path)
		return ok
	}
	_, ok := t.find(ctx, string(Varlock), path)
	return ok
}

func (t Tools) HasSops(ctx context.Context) bool {
	_, ok := t.find(ctx, string(Sops), t.toolPath())
	return ok
}

func (t Tools) version(ctx context.Context, tool string) string {
	version, _ := t.answerVersion(ctx, tool)
	return version
}

// answerVersion runs tool --version in the repo's folder, where no mise auto-install starts and
// sops checks for no newer release.
func (t Tools) answerVersion(ctx context.Context, tool string) (string, error) {
	probe, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	withoutToken := slices.DeleteFunc(slices.Clone(t.Environ), func(entry string) bool {
		key, _, _ := strings.Cut(entry, "=")
		return strings.EqualFold(key, OnePasswordToken)
	})
	env := command.WithEnv(withoutToken, map[string]string{"MISE_AUTO_INSTALL": "false", "MISE_NOT_FOUND_AUTO_INSTALL": "false", "SOPS_DISABLE_VERSION_CHECK": "1"})
	out, err := command.Real(t.Repo, t.Getenv, env)(probe, tool, "--version")
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(out)), nil
}

func (t Tools) connectionPath(suffix string) string {
	repo := filepath.Clean(t.Repo)
	if resolved, err := filepath.EvalSymlinks(repo); err == nil {
		repo = resolved
	}
	if runtime.GOOS == "windows" {
		repo = strings.ToLower(repo)
	}
	return filepath.Join(state.Open(t.Home).Dir(), "connections", fmt.Sprintf("%x.%s", sha256.Sum256([]byte(repo)), suffix))
}

func (t Tools) savedToken() (string, error) {
	data, err := os.ReadFile(t.connectionPath("1password"))
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("read the local 1Password credential: %w", err)
	}
	return unprotectToken(data)
}

func (t Tools) ConnectOnePassword(ctx context.Context, o OnePassword, token string) error {
	if len(token) > MaxOnePasswordTokenBytes || strings.TrimSpace(token) == "" || strings.ContainsAny(token, "\x00\r\n") {
		return errors.New("give one 1Password service-account token")
	}
	if err := t.probeOnePassword(ctx, o, token); err != nil {
		return err
	}
	data, err := protectToken(token)
	if err != nil {
		return err
	}
	if err := os.Remove(t.connectionPath("verified")); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("reset scheduled verification: %w", err)
	}
	return state.WriteFile(t.connectionPath("1password"), data)
}

func (t Tools) CheckOnePassword(ctx context.Context, o OnePassword) error {
	token := t.Getenv(OnePasswordToken)
	if token == "" {
		var err error
		token, err = t.savedToken()
		if err != nil {
			return err
		}
	}
	return t.probeOnePassword(ctx, o, token)
}

func (t Tools) probeOnePassword(ctx context.Context, o OnePassword, token string) error {
	if token == "" {
		return errors.New("no 1Password service-account token is available")
	}
	tool, ok := t.varlockPath(ctx, t.toolPath())
	if !ok {
		return fmt.Errorf("install %s first", Varlock)
	}
	dir, err := os.MkdirTemp("", "aqt-rig-1password-*")
	if err != nil {
		return fmt.Errorf("prepare 1Password check: %w", err)
	}
	defer func() { _ = os.RemoveAll(dir) }()
	ref, err := json.Marshal(o.ref)
	if err != nil {
		return fmt.Errorf("encode 1Password reference: %w", err)
	}
	schema := onePasswordHeader + "# @sensitive @required\n" + probeName + "=op(" + string(ref) + ")\n"
	if err := os.WriteFile(filepath.Join(dir, Schema), []byte(schema), 0o600); err != nil {
		return fmt.Errorf("write temporary 1Password check: %w", err)
	}
	t.Repo, t.varlock, t.token = dir, tool, token
	loaded, err := t.Values(ctx, nil, []string{probeName})
	value := loaded.Items[probeName]
	if err != nil || loaded.Unread != nil || !value.Set || value.Problem != "" {
		return errors.New("1Password did not return the configured field; check the token, vault access, reference and network")
	}
	return nil
}

func (t Tools) VerifyScheduledOnePassword(ctx context.Context, o OnePassword) (bool, error) {
	if t.Getenv(OnePasswordToken) != "" {
		err := t.CheckOnePassword(ctx, o)
		return err == nil, err
	}
	marker := t.connectionPath("verified")
	if data, err := os.ReadFile(marker); err == nil && string(data) == o.ref {
		return false, nil
	}
	if err := t.CheckOnePassword(ctx, o); err != nil {
		return false, err
	}
	return true, state.WriteFile(marker, []byte(o.ref))
}
