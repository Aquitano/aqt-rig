package rigts

import (
	"context"
	"encoding/base64"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A save while rig.ts runs must not give the old result the new file's hash.
func TestAFileSavedWhileRigTSRanFailsTheBuild(t *testing.T) {
	repo := t.TempDir()
	if err := os.WriteFile(filepath.Join(repo, "rig.ts"), []byte("saved after the run\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	ran := base64.StdEncoding.EncodeToString([]byte("what ran\n"))
	if _, err := evaluatedFiles(repo, map[string]*string{"rig.ts": &ran}); err == nil || !strings.Contains(err.Error(), "rig.ts changed while rig.ts ran") {
		t.Errorf("evaluatedFiles = %v", err)
	}
	same := base64.StdEncoding.EncodeToString([]byte("saved after the run\r\n"))
	contents, err := evaluatedFiles(repo, map[string]*string{"rig.ts": &same})
	if err != nil || string(contents["rig.ts"]) != "saved after the run\r\n" {
		t.Errorf("the bytes that ran: %q %v", contents["rig.ts"], err)
	}
}

func TestBuildNeverOverwritesALockFileOfANewerFormat(t *testing.T) {
	repo := t.TempDir()
	for name, text := range map[string]string{
		"rig.yaml":      "config: ts\n",
		"rig.lock.yaml": "generated:\n  format: 99\n  output: 0000000000000000\nprofiles: {}\n",
	} {
		if err := os.WriteFile(filepath.Join(repo, name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	_, err := Runtime{}.Build(context.Background(), repo)
	if err == nil || !strings.Contains(err.Error(), "written by a newer aqt-rig") {
		t.Errorf("Build = %v", err)
	}
	if data, _ := os.ReadFile(filepath.Join(repo, "rig.lock.yaml")); !strings.Contains(string(data), "format: 99") {
		t.Error("the newer lock file was replaced")
	}
}
