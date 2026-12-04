package secrets

import (
	"os"
	"path/filepath"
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
	for _, rules := range []string{
		"x-base: &base {age: OLD}\ncreation_rules:\n  - <<: *base\n    path_regex: json$\n",
		"x-rule: &rule {age: OLD}\ncreation_rules:\n  - *rule\n",
		"creation_rules:\n-\n",
	} {
		if out, added, err := addRecipient([]byte(rules), "NEW"); err == nil || added || !strings.Contains(err.Error(), "does not edit") {
			t.Errorf("%q: added %v, %v, %s; a rule whose keys come from elsewhere is refused, not rewritten", rules, added, err, out)
		}
	}
	if got, _, err := addRecipient([]byte("creation_rules:\n  - age:\n"), "NEW"); err != nil || string(got) != "creation_rules:\n  - age:\n      - NEW\n" {
		t.Errorf("an empty age takes the key as a list: %q, %v", got, err)
	}
	if got, _, err := addRecipient([]byte("creation_rules:\n  - age: &keys\n  - path_regex: x\n    age: *keys\n"), "NEW"); err != nil || !strings.Contains(string(got), "age: &keys\n      - NEW\n") {
		t.Errorf("an empty age with an anchor keeps it for the alias: %q, %v", got, err)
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
