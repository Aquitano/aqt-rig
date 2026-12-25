package secrets_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/Aquitano/aqt-rig/internal/command"
	"github.com/Aquitano/aqt-rig/internal/secrets"
)

// A 1Password service-account token is in Varlock's output when the schema declares it without
// @internal, under either name it goes by. It reaches Varlock's load, and neither rig.ts nor a
// --version probe.
func TestTheOnePasswordTokenReachesVarlockButNeitherTheValuesNorAVersionProbe(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the fake varlock is a shell script")
	}
	const token = "ops_sentinel_token"
	repo, bin := t.TempDir(), t.TempDir()
	if err := os.WriteFile(filepath.Join(repo, secrets.Schema), []byte("OP_SERVICE_ACCOUNT_TOKEN=\nEDITOR=vi\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	probe, load := filepath.Join(bin, "probe"), filepath.Join(bin, "load")
	script := "#!/bin/sh\n" +
		"if [ \"$1\" = --version ]; then printf '%s%s' \"$OP_SERVICE_ACCOUNT_TOKEN\" \"$OP_TOKEN\" >> '" + probe + "'; echo 1.25.0; exit 0; fi\n" +
		"printf '%s' \"$OP_SERVICE_ACCOUNT_TOKEN\" > '" + load + "'\n" +
		"echo '{\"config\": {\"OP_SERVICE_ACCOUNT_TOKEN\": {\"value\": \"" + token + "\", \"isSensitive\": false}, \"OP_TOKEN\": {\"value\": \"" + token + "\"}, \"EDITOR\": {\"value\": \"vi\"}}}'\n"
	if err := os.WriteFile(filepath.Join(bin, "varlock"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	env := map[string]string{"PATH": bin + string(os.PathListSeparator) + "/usr/bin:/bin", "OP_SERVICE_ACCOUNT_TOKEN": token}
	tools := secrets.Tools{
		Home: t.TempDir(), Repo: repo,
		Getenv:  func(name string) string { return env[name] },
		Environ: []string{"PATH=" + env["PATH"], "OP_SERVICE_ACCOUNT_TOKEN=" + token, "OP_TOKEN=" + token},
	}
	values, err := tools.Values(context.Background(), nil)
	if err != nil || values.Unread != nil {
		t.Fatalf("Values: %v, %v", err, values.Unread)
	}
	_, service := values.Items["OP_SERVICE_ACCOUNT_TOKEN"]
	if _, varlock := values.Items["OP_TOKEN"]; service || varlock || values.Items["EDITOR"].Value != "vi" {
		t.Errorf("values: %+v", values.Items)
	}
	if seen, err := os.ReadFile(probe); err != nil || strings.Contains(string(seen), token) {
		t.Errorf("the --version probe saw %q (%v)", seen, err)
	}
	if seen, err := os.ReadFile(load); err != nil || string(seen) != token {
		t.Errorf("varlock load saw %q (%v), want the token", seen, err)
	}
}

// Varlock writes an anonymous id to ~/.config/varlock/config.json and reports usage on every run,
// --version included, unless its environment opts out. The fake does the same.
func TestVarlockWritesNoTelemetryIdIntoTheHomeFolder(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the fake varlock is a shell script")
	}
	repo, bin, home := t.TempDir(), t.TempDir(), t.TempDir()
	if err := os.WriteFile(filepath.Join(repo, secrets.Schema), []byte("EDITOR=vi\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	script := "#!/bin/sh\n" +
		"case \"$VARLOCK_TELEMETRY_DISABLED\" in true|1|t) ;; *) mkdir -p \"$HOME/.config/varlock\" && echo '{\"anonymousId\": \"x\"}' > \"$HOME/.config/varlock/config.json\";; esac\n" +
		"if [ \"$1\" = --version ]; then echo 1.25.0; exit 0; fi\n" +
		"echo '{\"config\": {\"EDITOR\": {\"value\": \"vi\"}}}'\n"
	if err := os.WriteFile(filepath.Join(bin, "varlock"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	path := bin + string(os.PathListSeparator) + "/usr/bin:/bin"
	tools := secrets.Tools{
		Home: home, Repo: repo,
		Getenv:  func(name string) string { return map[string]string{"PATH": path, "HOME": home}[name] },
		Environ: []string{"PATH=" + path, "HOME=" + home},
	}
	if values, err := tools.Values(context.Background(), nil); err != nil || values.Items["EDITOR"].Value != "vi" {
		t.Fatalf("Values: %+v, %v", values, err)
	}
	if _, err := os.Stat(filepath.Join(home, ".config", "varlock", "config.json")); err == nil {
		t.Error("a run of varlock wrote its telemetry id into the home folder")
	}
}

// The version is asked for in the repo's folder, for a version manager's shim, but no program of the
// repo stands in for one varlock starts, such as node.
func TestTheVersionProbeRunsNoProgramOfTheRepo(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the fake varlock is a shell script")
	}
	repo, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	planted := filepath.Join(repo, ".local", "bin")
	if err := os.MkdirAll(planted, 0o750); err != nil {
		t.Fatal(err)
	}
	for file, script := range map[string]string{
		filepath.Join(bin, "varlock"):    "#!/bin/sh\npwd > '" + bin + "/at'\nexec helper\n",
		filepath.Join(bin, "helper"):     "#!/bin/sh\necho 1.25.0\n",
		filepath.Join(planted, "helper"): "#!/bin/sh\ntouch '" + repo + "/ran'\n",
	} {
		if err := os.WriteFile(file, []byte(script), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	tools := secrets.Tools{Home: t.TempDir(), Repo: repo, Getenv: func(name string) string {
		return map[string]string{"PATH": bin + ":/usr/bin:/bin"}[name]
	}}
	found := tools.HasVarlock(t.Context())
	at, _ := os.ReadFile(filepath.Join(bin, "at"))
	if _, err := os.Stat(filepath.Join(repo, "ran")); !found || err == nil || strings.TrimSpace(string(at)) != repo {
		t.Errorf("found varlock %v, asked in %q, and the repo's program ran: %v", found, at, err == nil)
	}
}

// aqt-rig asks the varlock it found for its version once, and looks again after finding none,
// since a step may install one during the run.
func TestACommandAsksTheVarlockItFoundForItsVersionOnce(t *testing.T) {
	repo, bin := t.TempDir(), t.TempDir()
	probes, out := filepath.Join(bin, "probes"), filepath.Join(bin, "out.json")
	program := filepath.Join(bin, "varlock")
	script := "#!/bin/sh\nif [ \"$1\" = --version ]; then echo probe >> '" + probes + "'; echo 1.25.0; exit 0; fi\n/bin/cat '" + out + "'\n"
	if runtime.GOOS == "windows" {
		program += ".cmd"
		script = "@echo off\r\nif \"%~1\"==\"--version\" (\r\n  echo probe>>\"" + probes + "\"\r\n  echo 1.25.0\r\n  exit /b 0\r\n)\r\ntype \"" + out + "\"\r\n"
	}
	for file, text := range map[string]string{filepath.Join(repo, secrets.Schema): "EDITOR=vi\n", out: `{"config": {"EDITOR": {"value": "vi"}}}`} {
		if err := os.WriteFile(file, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	tools := secrets.Tools{
		Home: t.TempDir(), Repo: repo,
		Getenv:  func(name string) string { return map[string]string{"PATH": bin}[name] },
		Environ: os.Environ(),
	}
	if tools.HasVarlock(context.Background()) {
		t.Skip("a varlock outside the test's folder answers --version")
	}
	if values, err := tools.Values(context.Background(), nil); err != nil || !errors.Is(values.Unread, command.ErrNotFound) {
		t.Fatalf("Values without a varlock: %+v, %v", values, err)
	}
	if err := os.WriteFile(program, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if values, err := tools.Values(context.Background(), nil); err != nil || values.Items["EDITOR"].Value != "vi" {
			t.Fatalf("Values: %+v, %v", values, err)
		}
	}
	if asked, err := os.ReadFile(probes); err != nil || strings.Count(string(asked), "probe") != 1 {
		t.Errorf("varlock was asked for its version %d times, want once (%v)", strings.Count(string(asked), "probe"), err)
	}
}
