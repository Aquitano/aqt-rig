package secrets

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestAddRecipientKeepsTheRuleSOPSPicks(t *testing.T) {
	cases := []struct {
		name, before, want string
		added              bool
	}{
		{"no file", "", "creation_rules:\n  - path_regex: ^secrets\\.sops\\.json$\n    age:\n      - NEW\n", true},
		{
			"a comma list",
			"creation_rules:\n  - path_regex: \\.env$\n    age: OTHER\n  - path_regex: secrets\n    age: OLD\n",
			"creation_rules:\n  - path_regex: \\.env$\n    age: OTHER\n  - path_regex: secrets\n    age: OLD,NEW\n",
			true,
		},
		{
			"a rule for every file first",
			"creation_rules:\n  - age: OLD\n  - path_regex: secrets\n    age: OTHER\n",
			"creation_rules:\n  - age: OLD,NEW\n  - path_regex: secrets\n    age: OTHER\n",
			true,
		},
		{"already there", "creation_rules:\n  - path_regex: json$\n    age: [NEW]\n", "creation_rules:\n  - path_regex: json$\n    age: [NEW]\n", false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, added, err := addRecipient([]byte(c.before), "NEW")
			if err != nil || added != c.added || string(got) != c.want {
				t.Errorf("got %v %v:\n%s\nwant\n%s", added, err, got, c.want)
			}
		})
	}
	if _, _, err := addRecipient([]byte("creation_rules:\n  - key_groups: [{age: [OLD]}]\n"), "NEW"); err == nil || !strings.Contains(err.Error(), "key_groups") {
		t.Errorf("a rule with key groups: %v", err)
	}
	if _, _, err := addRecipient([]byte("creation_rules: {}\n"), "NEW"); err == nil || !strings.Contains(err.Error(), "list") {
		t.Errorf("a rules mapping: %v", err)
	}
}

func TestSOPSErrorsSkipItsLogLines(t *testing.T) {
	stderr := "2026/12/02 19:00:22 Syncing keys for file C:\\repo\\secrets.sops.json\n" +
		"[AGE]\t time=\"2026-12-02T21:28:51+01:00\" level=info msg=\"Decryption failed\"\n" +
		"Failed to get the data key required to decrypt the SOPS file.\n\nGroup 0: FAILED\n"
	if got := firstLine(stderr); got != "Failed to get the data key required to decrypt the SOPS file." {
		t.Errorf("line %q", got)
	}
}

func TestAValueStoredAsGivenIsRefused(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, File), []byte(`{"TOKEN": "ENC[looks encrypted]", "sops": {}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := storedEncrypted(dir, "TOKEN", "ENC[looks encrypted]"); err == nil {
		t.Error("a value stored as given passed")
	}
	if err := storedEncrypted(dir, "TOKEN", "the real value"); err != nil {
		t.Errorf("ciphertext was refused: %v", err)
	}
}

func TestOutputHidesEverySharedValue(t *testing.T) {
	shared := Shared{Values: map[string]string{"NPM_AUTH_TOKEN": "npm_abc", "REGION": "eu-1", "EMPTY": ""}}
	hidden := shared.Hidden(map[string]string{"npm_token": "machine-secret", "editor": "vim"})
	slices.Sort(hidden)
	if want := []string{"eu-1", "machine-secret", "npm_abc"}; !slices.Equal(hidden, want) {
		t.Errorf("hidden %v, want %v", hidden, want)
	}
}

func TestAValueOverSeveralLinesDeclaresNothing(t *testing.T) {
	dir := t.TempDir()
	schema := "# @required\nCERT=\"-----BEGIN-----\nNOT_A_NAME=abc\n-----END-----\"\nTOKEN='one line'\nKEY=\"\"\"\nALSO_NOT=1\n\"\"\"\nLAST=\n"
	if err := os.WriteFile(filepath.Join(dir, Schema), []byte(schema), 0o600); err != nil {
		t.Fatal(err)
	}
	names, err := Declared(dir)
	if want := []string{"CERT", "TOKEN", "KEY", "LAST"}; err != nil || !slices.Equal(names, want) {
		t.Errorf("declared %v %v, want %v", names, err, want)
	}
}
