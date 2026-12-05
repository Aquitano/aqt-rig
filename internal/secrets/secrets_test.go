package secrets_test

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/Aquitano/aqt-rig/internal/command"
	"github.com/Aquitano/aqt-rig/internal/config"
	"github.com/Aquitano/aqt-rig/internal/rigtest"
	"github.com/Aquitano/aqt-rig/internal/secrets"
)

const schema = `# @setValuesBulk(exec("sops -d --output-type json secrets.sops.json || echo {}"), format=json)
# ---
# @sensitive @required @type=string(startsWith=npm_)
NPM_AUTH_TOKEN=
# @sensitive @internal @type=string(minLength=24)
DB_PASSWORD=
# @sensitive @optional
NOTE_unencrypted=
`

// needTools skips a test without a sops and a varlock that run outside this repo, whose mise.toml
// pins them, except in CI, where they must be there. It runs them with the settings aqt-rig gives
// them.
func needTools(t *testing.T) {
	t.Helper()
	for _, tool := range []string{"sops", "varlock"} {
		cmd := exec.CommandContext(t.Context(), tool, "--version")
		cmd.Dir = t.TempDir()
		cmd.Env = command.WithEnv(os.Environ(), map[string]string{
			"VARLOCK_TELEMETRY_DISABLED": "true", "DO_NOT_TRACK": "1", "MISE_AUTO_INSTALL": "false", "MISE_NOT_FOUND_AUTO_INSTALL": "false", "SOPS_DISABLE_VERSION_CHECK": "1",
		})
		if out, err := cmd.CombinedOutput(); err != nil {
			if os.Getenv("CI") != "" {
				t.Fatalf("%s does not run: %v\n%s", tool, err, out)
			}
			t.Skipf("%s does not run outside this repo: %v", tool, err)
		}
	}
}

func newTools(t *testing.T) secrets.Tools {
	t.Helper()
	tools := secrets.Tools{Home: t.TempDir(), Repo: t.TempDir(), Getenv: os.Getenv, Environ: os.Environ()}
	write(t, filepath.Join(tools.Repo, secrets.Schema), schema)
	return tools
}

func write(t *testing.T, path, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

func read(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestTheKeyIsMadeOncePrivately(t *testing.T) {
	home := t.TempDir()
	first, created, err := secrets.Key(home)
	if err != nil || !created || !strings.HasPrefix(first, "age1pq1") {
		t.Fatalf("key %.20s created %v: %v", first, created, err)
	}
	again, created, err := secrets.Key(home)
	if err != nil || created || again != first {
		t.Errorf("second call made a new key: %v %v", created, err)
	}
	info, err := os.Stat(secrets.KeyFile(home))
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		t.Errorf("mode %v", info.Mode().Perm())
	}
}

func TestASetValueIsEncryptedAndReadBack(t *testing.T) {
	needTools(t)
	ctx := context.Background()
	tools := newTools(t)
	if _, err := tools.Allow(ctx, mustKey(t, tools.Home)); err != nil {
		t.Fatal(err)
	}
	if err := tools.Set(ctx, "NPM_AUTH_TOKEN", "npm_fake"); err != nil {
		t.Fatal(err)
	}
	if err := tools.Set(ctx, "DB_PASSWORD", `fake "quoted" password, long`); err != nil {
		t.Fatal(err)
	}
	stored := read(t, filepath.Join(tools.Repo, secrets.File))
	if strings.Contains(stored, "npm_fake") || strings.Contains(stored, "quoted") {
		t.Fatalf("a value is stored in plain text:\n%s", stored)
	}
	names, err := secrets.Names(tools.Repo)
	if err != nil || !reflect.DeepEqual(names, []string{"DB_PASSWORD", "NPM_AUTH_TOKEN"}) {
		t.Errorf("names %v: %v", names, err)
	}
	loaded, err := tools.Values(ctx, nil, nil)
	if err != nil || loaded.Unread != nil {
		t.Fatalf("values: %v %v", loaded.Unread, err)
	}
	if got := loaded.Items["NPM_AUTH_TOKEN"]; got.Value != "npm_fake" || !got.Set || !got.Sensitive || got.Problem != "" {
		t.Errorf("NPM_AUTH_TOKEN: %+v", got)
	}
	if _, present := loaded.Items["DB_PASSWORD"]; present {
		t.Error("an internal value reached the template values")
	}
	if decrypted, err := tools.Decrypt(ctx); err != nil || decrypted["DB_PASSWORD"] != `fake "quoted" password, long` {
		t.Fatalf("the internal value was not stored: %v", err)
	}
}

func TestSetRefusesAValueThatBreaksItsTypeAndKeepsTheFile(t *testing.T) {
	needTools(t)
	ctx := context.Background()
	tools := newTools(t)
	if _, err := tools.Allow(ctx, mustKey(t, tools.Home)); err != nil {
		t.Fatal(err)
	}
	if err := tools.Set(ctx, "NPM_AUTH_TOKEN", "npm_fake"); err != nil {
		t.Fatal(err)
	}
	before := read(t, filepath.Join(tools.Repo, secrets.File))
	err := tools.Set(ctx, "NPM_AUTH_TOKEN", "ghp_wrong_kind")
	if err == nil || strings.Contains(err.Error(), "ghp_") || !strings.Contains(err.Error(), "NPM_AUTH_TOKEN") {
		t.Errorf("error %v", err)
	}
	if read(t, filepath.Join(tools.Repo, secrets.File)) != before {
		t.Error("the file was not put back")
	}
	if err := tools.Set(ctx, "GITHUB_TOKEN", "x"); err == nil || !strings.Contains(err.Error(), "not declared") {
		t.Errorf("an undeclared name: %v", err)
	}
	if err := tools.Set(ctx, "NOTE_unencrypted", "fake note"); err == nil || !strings.Contains(err.Error(), "unencrypted") {
		t.Errorf("a name SOPS leaves in plain text: %v", err)
	}
	overridden := tools
	overridden.Environ = append(slices.Clone(tools.Environ), "NPM_AUTH_TOKEN=npm_from_the_environment")
	if err := overridden.Set(ctx, "NPM_AUTH_TOKEN", "ghp_wrong_kind"); err == nil {
		t.Error("a valid value in the environment let a broken one through")
	}
	if read(t, filepath.Join(tools.Repo, secrets.File)) != before {
		t.Error("a refused value changed the file")
	}
	if entries, _ := os.ReadDir(tools.Repo); len(entries) != 3 {
		t.Errorf("the repo holds %d entries, a staging folder was left behind", len(entries))
	}
	_, withoutLoader, _ := strings.Cut(schema, "# ---\n")
	write(t, filepath.Join(tools.Repo, secrets.Schema), withoutLoader)
	if err := tools.Set(ctx, "NPM_AUTH_TOKEN", "ghp_wrong_kind"); err == nil {
		t.Error("a schema that loads no values let a broken one through")
	}
}

func TestTheFirstSetNeedsTheReposOwnRules(t *testing.T) {
	needTools(t)
	tools := newTools(t)
	mustKey(t, tools.Home)
	err := tools.Set(context.Background(), "NPM_AUTH_TOKEN", "npm_fake")
	if err == nil || !strings.Contains(err.Error(), "secret allow") {
		t.Errorf("error %v", err)
	}
	if _, err := os.Stat(filepath.Join(tools.Repo, secrets.File)); !os.IsNotExist(err) {
		t.Error("a file was stored")
	}
}

func TestAMachineWithoutAccessReadsNamesButNoValues(t *testing.T) {
	needTools(t)
	ctx := context.Background()
	tools := newTools(t)
	if _, err := tools.Allow(ctx, mustKey(t, tools.Home)); err != nil {
		t.Fatal(err)
	}
	if err := tools.Set(ctx, "NPM_AUTH_TOKEN", "npm_fake"); err != nil {
		t.Fatal(err)
	}
	other := tools
	other.Home = t.TempDir()
	mustKey(t, other.Home)
	loaded, err := other.Values(ctx, nil, nil)
	if err != nil || loaded.Unread != nil || loaded.Items["NPM_AUTH_TOKEN"].Set || !slices.Contains(loaded.Stored, "NPM_AUTH_TOKEN") {
		t.Errorf("values %+v: %v", loaded, err)
	}
	if _, err := tools.Allow(ctx, mustKey(t, other.Home)); err != nil {
		t.Fatal(err)
	}
	if loaded, err := other.Values(ctx, nil, nil); err != nil || loaded.Items["NPM_AUTH_TOKEN"].Value != "npm_fake" {
		t.Errorf("after allow: %v %v", loaded.Unread, err)
	}
}

func TestCheckFindsUndeclaredUndefinedAndBrokenValues(t *testing.T) {
	needTools(t)
	ctx := context.Background()
	tools := newTools(t)
	if _, err := tools.Allow(ctx, mustKey(t, tools.Home)); err != nil {
		t.Fatal(err)
	}
	if err := tools.Set(ctx, "DB_PASSWORD", "long enough to pass the type check"); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(tools.Repo, "rig.yaml"), "")
	rigtest.Write(t, tools.Repo, rigtest.Config{
		Profiles: map[string]rigtest.Profile{"lin": {OS: config.Linux, Use: []string{"base"}, Vars: map[string]any{"editor": "vim"}}},
		Modules:  []rigtest.Module{{Dir: "base", Generate: rigtest.Paths{{"~/.npmrc", "npmrc.template"}}}},
	})
	write(t, filepath.Join(tools.Repo, "base", "npmrc.template"), "{{ NPM_AUTH_TOKEN }} {{ editor }} {{ typo }} {{ user }}\n")
	write(t, filepath.Join(tools.Repo, secrets.Schema), strings.Replace(schema, "minLength=24", "minLength=99", 1))
	report, err := tools.Check(ctx)
	if err != nil {
		t.Fatal(err)
	}
	// NPM_AUTH_TOKEN is required and unset, which is no failure: it may be a machine's own value.
	want := secrets.Report{
		Undefined: []secrets.Undefined{{Profile: "lin", Names: []string{"typo"}}},
		Broken:    map[string]string{"DB_PASSWORD": report.Broken["DB_PASSWORD"]},
	}
	if !reflect.DeepEqual(report, want) || report.Broken["DB_PASSWORD"] == "" {
		t.Errorf("report %+v", report)
	}

	write(t, filepath.Join(tools.Repo, secrets.Schema), strings.Replace(schema, "json secrets.sops.json || echo {}", "json missing.json", 1))
	if report, err := tools.Check(ctx); err != nil || len(report.Problems) == 0 || !report.Failed() {
		t.Errorf("a schema that cannot read the values: %+v %v", report, err)
	}

	write(t, filepath.Join(tools.Repo, secrets.Schema), schema)
	stored, err := os.ReadFile(filepath.Join(tools.Repo, secrets.File))
	if err != nil {
		t.Fatal(err)
	}
	const mac = `"mac": "ENC[AES256_GCM,data:`
	tampered := strings.Replace(string(stored), mac, mac+"AAAA", 1)
	if tampered == string(stored) {
		t.Fatalf("no MAC in %s", stored)
	}
	write(t, filepath.Join(tools.Repo, secrets.File), tampered)
	if report, err := tools.Check(ctx); err != nil || len(report.Problems) == 0 || report.Unchecked != "" {
		t.Errorf("a file that fails its integrity check: %+v %v", report, err)
	}
	write(t, filepath.Join(tools.Repo, secrets.File), string(stored))

	write(t, filepath.Join(tools.Repo, secrets.Schema), strings.Replace(schema, "DB_PASSWORD=", "DATABASE_PASSWORD=", 1))
	keyless := tools
	keyless.Home = t.TempDir()
	report, err = keyless.Check(ctx)
	if err != nil || !slices.Equal(report.Undeclared, []string{"DB_PASSWORD"}) || report.Broken != nil || report.Unchecked == "" {
		t.Errorf("without a key: %+v %v", report, err)
	}
}

func mustKey(t *testing.T, home string) string {
	t.Helper()
	public, _, err := secrets.Key(home)
	if err != nil {
		t.Fatal(err)
	}
	return public
}

func TestAllowNeverDropsAKeyTheFileHas(t *testing.T) {
	needTools(t)
	ctx := context.Background()
	tools := newTools(t)
	if _, err := tools.Allow(ctx, mustKey(t, tools.Home)); err != nil {
		t.Fatal(err)
	}
	if err := tools.Set(ctx, "NPM_AUTH_TOKEN", "npm_fake"); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(tools.Repo, secrets.Rules)); err != nil {
		t.Fatal(err)
	}
	before := read(t, filepath.Join(tools.Repo, secrets.File))
	_, err := tools.Allow(ctx, mustKey(t, t.TempDir()))
	if err == nil || !strings.Contains(err.Error(), "leaves out") {
		t.Errorf("error %v", err)
	}
	if read(t, filepath.Join(tools.Repo, secrets.File)) != before {
		t.Error("the file changed")
	}
}

func TestSOPSSettingsFromTheShellDoNotChooseTheKeys(t *testing.T) {
	needTools(t)
	ctx := context.Background()
	tools := newTools(t)
	tools.Environ = append(slices.Clone(tools.Environ), "SOPS_AGE_RECIPIENTS="+mustKey(t, t.TempDir()))
	own := mustKey(t, tools.Home)
	if _, err := tools.Allow(ctx, own); err != nil {
		t.Fatal(err)
	}
	if err := tools.Set(ctx, "NPM_AUTH_TOKEN", "npm_fake"); err != nil {
		t.Fatal(err)
	}
	var doc struct {
		SOPS struct {
			Age []struct {
				Recipient string `json:"recipient"`
			} `json:"age"`
		} `json:"sops"`
	}
	if err := json.Unmarshal([]byte(read(t, filepath.Join(tools.Repo, secrets.File))), &doc); err != nil {
		t.Fatal(err)
	}
	if len(doc.SOPS.Age) != 1 || doc.SOPS.Age[0].Recipient != own {
		t.Errorf("encrypted for %d keys", len(doc.SOPS.Age))
	}
}

var oneEmptyModule = rigtest.Config{
	Profiles: map[string]rigtest.Profile{"lin": {OS: config.Linux, Use: []string{"base"}}},
	Modules:  []rigtest.Module{{Dir: "base"}},
}

func TestCheckFailsOnARuleVarlockCannotApply(t *testing.T) {
	needTools(t)
	tools := newTools(t)
	write(t, filepath.Join(tools.Repo, "rig.yaml"), "")
	rigtest.Write(t, tools.Repo, oneEmptyModule)
	write(t, filepath.Join(tools.Repo, secrets.Schema), schema+"# @type=numbr\nTIMEOUT_MS=\n")
	report, err := tools.Check(context.Background())
	if err != nil || !report.Failed() || report.Rules["TIMEOUT_MS"] != secrets.SensitiveProblem || len(report.Rules) != 1 {
		t.Errorf("report %+v, %v", report, err)
	}
}

func TestCheckFailsOnASchemaThatDoesNotParse(t *testing.T) {
	needTools(t)
	const secret = "npm_sentinel_value"
	tools := newTools(t)
	write(t, filepath.Join(tools.Repo, "rig.yaml"), "")
	rigtest.Write(t, tools.Repo, oneEmptyModule)
	write(t, filepath.Join(tools.Repo, secrets.Schema), `NPM_AUTH_TOKEN=""`+secret+`""`+"\n")
	report, err := tools.Check(context.Background())
	if err != nil || !report.Failed() || len(report.Problems) != 1 || strings.Contains(fmt.Sprint(report), secret) {
		t.Errorf("report %+v, %v", report, err)
	}
}

func TestCheckWithoutAKeyFailsOnARuleForAStoredName(t *testing.T) {
	needTools(t)
	ctx := context.Background()
	tools := newTools(t)
	if _, err := tools.Allow(ctx, mustKey(t, tools.Home)); err != nil {
		t.Fatal(err)
	}
	if err := tools.Set(ctx, "DB_PASSWORD", "long enough to pass the type check"); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(tools.Repo, "rig.yaml"), "")
	rigtest.Write(t, tools.Repo, oneEmptyModule)
	write(t, filepath.Join(tools.Repo, secrets.Schema), strings.Replace(schema, "@type=string(minLength=24)", "@type=numbr", 1))
	keyless := tools
	keyless.Home = t.TempDir()
	report, err := keyless.Check(ctx)
	if err != nil || !report.Failed() || report.Rules["DB_PASSWORD"] == "" || report.Unchecked == "" {
		t.Errorf("report %+v, %v", report, err)
	}
}

// A repo with the 1Password preset runs only the pinned Varlock, so a mise shim, which may stall
// on --version, never runs.
func TestAOnePasswordRepoNeverRunsAVarlockShim(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the fake shim is a shell script")
	}
	shims := filepath.Join(t.TempDir(), "shims")
	ran := filepath.Join(t.TempDir(), "ran")
	write(t, filepath.Join(shims, "varlock"), "#!/bin/sh\n: > '"+ran+"'\necho 1.25.0\n")
	if err := os.Chmod(filepath.Join(shims, "varlock"), 0o755); err != nil {
		t.Fatal(err)
	}
	provider, err := secrets.OnePasswordReference("op://Rig/Test/token")
	if err != nil {
		t.Fatal(err)
	}
	getenv := func(name string) string {
		if name == "PATH" {
			return shims
		}
		return os.Getenv(name)
	}
	tools := secrets.Tools{Home: t.TempDir(), Repo: t.TempDir(), Getenv: getenv, Environ: os.Environ()}
	write(t, filepath.Join(tools.Repo, secrets.Schema), provider.Header())
	if _, err := tools.Values(t.Context(), nil, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(ran); err == nil {
		t.Error("the Varlock shim ran")
	}
}

func TestAMiseShimForSopsWithoutAVersionSaysHowToGetOne(t *testing.T) {
	tools := newTools(t)
	write(t, filepath.Join(tools.Repo, secrets.File), "{}\n")
	bin := t.TempDir()
	stderr := filepath.Join(bin, "sops.err")
	write(t, stderr, "mise ERROR No version is set for shim: sops\nmise ERROR Version: 2026.9.18\n")
	// It answers --version, so a working sops elsewhere on the tool path is never picked over it.
	path, text := filepath.Join(bin, "sops"), "#!/bin/sh\nif [ \"$1\" = --version ]; then echo 'sops 3.13.3'; exit 0; fi\n/bin/cat '"+stderr+"' >&2\nexit 1\n"
	if runtime.GOOS == "windows" {
		path, text = path+".cmd", "@echo off\r\nif \"%~1\"==\"--version\" (echo sops 3.13.3& exit /b 0)\r\ntype \""+stderr+"\" 1>&2\r\nexit /b 1\r\n"
	}
	if err := os.WriteFile(path, []byte(text), 0o755); err != nil {
		t.Fatal(err)
	}
	tools.Getenv = func(name string) string {
		if name == "PATH" {
			return bin
		}
		return os.Getenv(name)
	}
	_, err := tools.Decrypt(t.Context())
	_, downloadable := secrets.Downloads(secrets.HostOS(), runtime.GOARCH)[secrets.Sops]
	if err == nil || strings.Contains(err.Error(), "aqt-rig init downloads one when it sets up this checkout, or ") != downloadable {
		t.Errorf("Decrypt with a sops download for this machine %t: %v", downloadable, err)
	}
	if err == nil || !strings.Contains(err.Error(), "mise has no version of sops for this folder; ") ||
		!strings.HasSuffix(err.Error(), "pin a version in a mise file the profile links") || strings.Contains(err.Error(), "Version: 2026") {
		t.Errorf("Decrypt: %v", err)
	}
}
