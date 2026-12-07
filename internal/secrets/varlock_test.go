package secrets_test

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/Aquitano/aqt-rig/internal/secrets"
)

// A 1Password service-account token is in Varlock's output when the schema declares it without
// @internal, under either name it goes by. It reaches neither rig.ts nor a --version probe.
func TestTheOnePasswordTokenReachesNeitherTheValuesNorAVersionProbe(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the fake varlock is a shell script")
	}
	const token = "ops_sentinel_token"
	repo, bin := t.TempDir(), t.TempDir()
	if err := os.WriteFile(filepath.Join(repo, secrets.Schema), []byte("OP_SERVICE_ACCOUNT_TOKEN=\nEDITOR=vi\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	probe := filepath.Join(bin, "probe")
	script := "#!/bin/sh\n" +
		"if [ \"$1\" = --version ]; then printf '%s%s' \"$OP_SERVICE_ACCOUNT_TOKEN\" \"$OP_TOKEN\" >> '" + probe + "'; echo 1.25.0; exit 0; fi\n" +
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
}
