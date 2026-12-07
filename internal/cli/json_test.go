package cli_test

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/Aquitano/aqt-rig/internal/cli"
)

// Every command prints one JSON document with --json, and only status, validate and why print
// one that is not the envelope.
func TestEveryCommandPrintsOneDocumentWithJSON(t *testing.T) {
	f := setup(t)
	f.machine = newFakeMachine()
	for _, path := range cli.CommandPaths() {
		name := strings.Join(path, " ")
		code := f.run(append(path, "--repo", f.repo, "--json")...)
		var document any
		if err := json.Unmarshal(f.out.Bytes(), &document); err != nil || !strings.HasSuffix(f.out.String(), "}\n") && !strings.HasSuffix(f.out.String(), "]\n") {
			t.Errorf("aqt-rig %s --json printed no one document: %v\n%s", name, err, f.out.String())
			continue
		}
		if slices.Contains([]string{"status", "validate", "why"}, name) && code != 2 {
			continue
		}
		envelope, _ := document.(map[string]any)
		if envelope["schema_version"] != 1.0 || envelope["command"] != name || envelope["exit_code"] != float64(code) {
			t.Errorf("aqt-rig %s --json exited %d and printed:\n%s", name, code, f.out.String())
		}
	}
}
