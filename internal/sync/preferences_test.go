package sync_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Aquitano/aqt-rig/internal/state"
	"github.com/Aquitano/aqt-rig/internal/sync"
)

func preferenceWorld(t *testing.T) *world {
	t.Helper()
	w := setup(t)
	pc := w.pc
	source := strings.Replace(pc.read(module), "m.json(", `m.json("~/prefs.json", { effortLevel: sync("high"), flag: sync(true) });
  m.json(`, 1)
	pc.write(module, `import { sync } from "aqt-rig";`+"\n"+source)
	pc.commitAll("feat: sync preferences")
	pc.git("push", "-q", "origin", "main")
	for _, m := range w.all() {
		if result := m.sync(); result.State != state.SyncOK || m.homeJSON("prefs.json")["effortLevel"] != "high" {
			t.Fatalf("first sync: %+v, %v", result, m.lines)
		}
	}
	return w
}

func TestPreferencesTravelAndDivergentEditsStayLocal(t *testing.T) {
	w := preferenceWorld(t)
	pc, mac := w.pc, w.mac
	pc.writeHome("prefs.json", `{"effortLevel":"xhigh","flag":false,"token":"private"}`)
	pc.writeHome("FAIL_STEP", "")
	result := pc.sync()
	if result.Pushed != 1 || len(result.Preferences) != 2 || pc.printed("flaky") || pc.printed("private") {
		t.Fatalf("capture: %+v %v", result, pc.lines)
	}
	if data := pc.git("show", "HEAD", "--", "preferences"); strings.Contains(data, "private") || !strings.Contains(data, "xhigh") {
		t.Fatal("commit should include only validated preferences")
	}
	mac.writeHome("prefs.json", `{"effortLevel":"medium","flag":true}`)
	result = mac.sync()
	if result.Pushed != 0 || len(result.Preferences) != 1 || result.Preferences[0].Reason != "conflict" || mac.homeJSON("prefs.json")["effortLevel"] != "medium" || mac.homeJSON("prefs.json")["flag"] != false {
		t.Fatalf("divergent edits: %+v, %v", result, mac.lines)
	}
	w.devbox.sync()
	if w.devbox.homeJSON("prefs.json")["effortLevel"] != "xhigh" {
		t.Fatal("incoming preference did not reach untouched machine")
	}
	if again := pc.sync(); again.Pushed != 0 || len(again.Preferences) > 0 || pc.printed("flaky") {
		t.Fatalf("repeat: %+v, %v", again, pc.lines)
	}
}

func TestPreferenceGuards(t *testing.T) {
	pc := preferenceWorld(t).pc
	head := pc.head()
	pc.writeHome("prefs.json", `{"effortLevel":"private","flag":true}`)
	if got := pc.sync(); len(got.Preferences) != 1 || got.Preferences[0].Reason != "invalid-value" || pc.printed("private") {
		t.Fatalf("invalid edit: %+v, %v", got, pc.lines)
	}
	pc.writeHome("prefs.json", `{"effortLevel":"low","flag":true}`)
	for _, opts := range []sync.Options{{DryRun: true}, {NoPush: true}} {
		if got := pc.syncWith(opts); len(got.Preferences) != 1 || got.Pushed != 0 || pc.head() != head || pc.git("status", "--porcelain") != "" {
			t.Fatalf("guard: %+v, %v", got, pc.lines)
		}
	}
	pc.write("zshrc", "draft")
	pc.commitAll("edit shell")
	if got := pc.sync(); got.Held == 0 || len(got.Preferences) != 1 || got.Preferences[0].Reason != "outgoing-config" {
		t.Fatalf("config hold: %+v", got)
	}
}

func TestUnchangedAndOfflineSettingsSkipSteps(t *testing.T) {
	w := setup(t)
	pc := w.pc
	pc.writeHome("FAIL_STEP", "")
	for _, offline := range []bool{false, true} {
		if offline {
			pc.git("remote", "set-url", "origin", filepath.Join(w.base, "nowhere.git"))
		}
		pc.writeHome("settings.json", `{"model":"other","app":true}`)
		result := pc.sync()
		if (result.State == state.SyncOffline) != offline || pc.printed("flaky") || pc.setting("model") != "opus" || pc.setting("app") != true {
			t.Fatalf("settings: %+v, %v", result, pc.lines)
		}
	}
	pc.write(module, pc.read(module)+"\n")
	pc.writeHome("settings.json", `{"model":"other"}`)
	pc.sync()
	if pc.setting("model") != "other" {
		t.Fatal("offline sync used a dirty config")
	}
}

func TestPreferencePushFailureDoesNotAdvanceTheBase(t *testing.T) {
	w := preferenceWorld(t)
	pc := w.pc
	head := pc.head()
	original := pc.git("remote", "get-url", "origin")
	pc.git("remote", "set-url", "--push", "origin", filepath.Join(w.base, "missing.git"))
	pc.writeHome("prefs.json", `{"effortLevel":"low","flag":true}`)
	if got := pc.sync(); got.State != state.SyncPushFailed || pc.head() != head || pc.git("status", "--porcelain") != "" {
		t.Fatalf("failed push: %+v", got)
	}
	pc.git("remote", "set-url", "--push", "origin", original)
	if retry := pc.sync(); retry.Pushed != 1 || len(retry.Preferences) != 1 || retry.Preferences[0].Action != state.PreferenceCaptured {
		t.Fatalf("retry: %+v", retry)
	}
	pc.git("remote", "set-url", "origin", filepath.Join(w.base, "missing.git"))
	pc.writeHome("settings.json", `{"model":"other"}`)
	pc.writeHome("prefs.json", `{"effortLevel":"high","flag":true}`)
	if got := pc.sync(); got.State != state.SyncOffline || pc.setting("model") != "opus" || len(got.Preferences) != 1 || got.Preferences[0].Reason != state.PreferenceOffline {
		t.Fatalf("offline after capture: %+v", got)
	}
}

func TestEditDuringPreferencePushBecomesTheNextEdit(t *testing.T) {
	w := preferenceWorld(t)
	pc := w.pc
	pc.writeHome("prefs.json", `{"effortLevel":"high","flag":false}`)
	hook := filepath.Join(w.remote, "hooks", "pre-receive")
	if err := os.MkdirAll(filepath.Dir(hook), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(hook, []byte(`#!/bin/sh
echo '{"effortLevel":"high","flag":true}' > ../pc/home/prefs.json
`), 0o755); err != nil {
		t.Fatal(err)
	}
	if got := pc.sync(); got.Pushed != 1 || pc.homeJSON("prefs.json")["flag"] != true {
		t.Fatalf("the app's edit during push must survive: %+v", got)
	}
	if got := pc.sync(); got.Pushed != 1 || len(got.Preferences) != 1 || got.Preferences[0].Action != state.PreferenceCaptured {
		t.Fatalf("the next run must capture the edit: %+v", got)
	}
}

func TestIncomingPreferenceLeavesDeletedFileAlone(t *testing.T) {
	w := preferenceWorld(t)
	w.pc.writeHome("prefs.json", `{"effortLevel":"medium","flag":true}`)
	w.pc.sync()
	path := w.mac.homeFile("prefs.json")
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	got := w.mac.sync()
	if _, err := os.Stat(path); !os.IsNotExist(err) || len(got.Preferences) != 2 || got.Pushed != 0 {
		t.Fatalf("unexpected reconciliation of deleted settings: %+v", got)
	}
}

func TestOfflineSettingsUseLocalPinAndKeepRemoteHold(t *testing.T) {
	w := setup(t)
	w.pin(`"0.7.0"`)
	m := w.mac
	m.version = "0.6.0 (commit abc)"
	if result := m.sync(); result.WantedRelease != "0.7.0" {
		t.Fatal(result)
	}
	m.version = "0.7.0 (commit def)"
	m.git("remote", "set-url", "origin", filepath.Join(w.base, "nowhere.git"))
	m.writeHome("settings.json", `{"model":"other"}`)
	if got := m.sync(); got.WantedRelease != "0.7.0" || got.State != state.SyncOffline || m.setting("model") != "opus" {
		t.Fatalf("offline after upgrade: %+v", got)
	}
}

func TestPreferenceCaptureWaitsForRequiredValues(t *testing.T) {
	pc := preferenceWorld(t).pc
	pc.write(".env.schema", "# ---\n\n# @sensitive=false @required\nREQUIRED=\n")
	pc.write(module, `import { env as vars } from "aqt-rig";`+"\n"+strings.Replace(pc.read(module), "m.json(", `m.json("~/other.json", { required: vars.REQUIRED }); m.json(`, 1))
	pc.commitAll("require another value")
	pc.git("push", "-q", "origin", "main")
	pc.writeHome("prefs.json", `{"effortLevel":"medium","flag":true}`)
	if got := pc.sync(); got.Pushed != 0 || len(got.Preferences) != 1 || got.Preferences[0].Reason != state.PreferenceIncomplete {
		t.Fatalf("capture while waiting: %+v %v", got, pc.lines)
	}
}

func TestInterruptedPreferenceAcceptanceSurvivesRetry(t *testing.T) {
	pc := preferenceWorld(t).pc
	head := pc.head()
	pc.writeHome("prefs.json", `{"effortLevel":"high","flag":false}`)
	records := filepath.Join(state.Open(pc.home).Dir(), "records")
	rel, err := filepath.Rel(pc.repo, records)
	if err != nil {
		t.Fatal(err)
	}
	hook := filepath.Join(pc.repo, ".git", "hooks", "post-merge")
	script := `#!/bin/sh
echo '{"effortLevel":"high","flag":true}' > ../home/prefs.json
records='` + filepath.ToSlash(rel) + `'
mv "$records" "$records.saved" && echo blocked > "$records"
`
	if err := os.WriteFile(hook, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	if got := pc.sync(); got.State != state.SyncError || pc.head() == head || pc.homeJSON("prefs.json")["flag"] != true {
		t.Fatalf("expected a failed base save after advancing Git: %+v", got)
	}
	for _, path := range []string{hook, records} {
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Rename(records+".saved", records); err != nil {
		t.Fatal(err)
	}
	pc.git("remote", "set-url", "origin", filepath.Join(pc.w.base, "nowhere.git"))
	pc.writeHome("settings.json", `{"model":"other"}`)
	got := pc.sync()
	saved := pc.state()
	if got.State != state.SyncOffline || saved.PendingPreferences != nil || saved.Apply.SettingsHead != pc.head() || pc.setting("model") != "opus" || pc.homeJSON("prefs.json")["flag"] != true {
		t.Fatalf("offline retry did not recover the edit: %+v", got)
	}
	pc.git("remote", "set-url", "origin", pc.w.remote)
	if got := pc.sync(); got.State != state.SyncOK || pc.homeJSON("prefs.json")["flag"] != true || len(got.Preferences) != 1 || got.Preferences[0].Action != state.PreferenceCaptured {
		t.Fatalf("retry lost the edit: %+v", got)
	}
}
