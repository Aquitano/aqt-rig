package rigts

import (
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
