package cli_test

import (
	"encoding/json"
	"reflect"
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

// document is the JSON document out, failing the test when it is none.
func document(t *testing.T, out string) map[string]any {
	t.Helper()
	var document map[string]any
	if err := json.Unmarshal([]byte(out), &document); err != nil {
		t.Fatalf("no JSON document: %v\n%s", err, out)
	}
	return document
}

// What sync and apply print as their result is what status --json says of them right after.
func TestSyncAndApplyResultsAreWhatStatusSays(t *testing.T) {
	f := setup(t)
	f.withRemote()
	repo := []string{"--repo", f.repo, "--json"}
	synced, _ := document(t, f.expect(0, append(repo, "sync")...))["result"].(map[string]any)
	status := document(t, f.expect(0, append(repo, "status")...))
	if sync, _ := synced["sync"].(map[string]any); sync["state"] != "ok" || !reflect.DeepEqual(sync, status["sync"]) {
		t.Errorf("sync --json says\n%v\nstatus --json says\n%v", synced["sync"], status["sync"])
	}
	apply, _ := synced["apply"].(map[string]any)
	if changes, _ := apply["changes"].(map[string]any); len(changes) == 0 {
		t.Errorf("sync --json's apply changed nothing: %v", apply)
	}
	delete(apply, "waiting")
	if !reflect.DeepEqual(apply, status["apply"]) {
		t.Errorf("sync --json's apply says\n%v\nstatus --json says\n%v", synced["apply"], status["apply"])
	}
	f.write(f.home, ".npmrc", "changed\n")
	applied, _ := document(t, f.expect(0, append(repo, "apply")...))["result"].(map[string]any)
	delete(applied, "waiting")
	if status := document(t, f.expect(0, append(repo, "status")...)); applied["state"] != "ok" || !reflect.DeepEqual(applied, status["apply"]) {
		t.Errorf("apply --json says\n%v\nstatus --json says\n%v", applied, status["apply"])
	}
}

func TestUpgradeResultIsWhatStatusSays(t *testing.T) {
	f := setup(t)
	f.machine = newFakeMachine()
	tools := func(version string) string {
		return `{"go": [{"version": "` + version + `", "installed": true, "active": true}]}`
	}
	f.machine.tools = []string{tools("1.27.1"), tools("1.27.2")}
	upgraded, _ := document(t, f.expect(0, "--repo", f.repo, "upgrade", "--json"))["result"].(map[string]any)
	status := document(t, f.expect(0, "--repo", f.repo, "status", "--json"))
	if managers, _ := upgraded["managers"].([]any); len(managers) == 0 || !reflect.DeepEqual(upgraded, status["upgrade"]) {
		t.Errorf("upgrade --json says\n%v\nstatus --json says\n%v", upgraded, status["upgrade"])
	}
}
