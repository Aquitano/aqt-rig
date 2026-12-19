package sync_test

import (
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"

	"github.com/Aquitano/aqt-rig/internal/config"
	"github.com/Aquitano/aqt-rig/internal/rigtest"
	"github.com/Aquitano/aqt-rig/internal/state"
	"github.com/Aquitano/aqt-rig/internal/sync"
)

// shareTheme declares ~/tool.json with an enforced model and a theme that sync() shares, and
// brings it to every machine. Each checkout turns commit.gpgSign off, which the package's git
// config turns on with a signing program that always fails.
func shareTheme(w *world) {
	w.t.Helper()
	for _, m := range w.all() {
		m.git("config", "commit.gpgSign", "false")
	}
	w.pc.declareTool(map[string]any{"model": "opus", "theme": rigtest.Sync("dark", "dark", "light", "dim")})
	for _, m := range w.all() {
		m.sync()
	}
}

func Test_s76_shared_setting_reaches_every_machine(t *testing.T) {
	w := setup(t)
	pc, mac := w.pc, w.mac
	shareTheme(w)
	pc.writeHome("tool.json", `{"model": "opus", "theme": "light"}`)
	result := pc.sync()
	want := []state.SharedSetting{{File: "~/tool.json", Key: "theme", State: state.Shared}}
	if !reflect.DeepEqual(result.Shared, want) || result.State != state.SyncOK {
		t.Fatalf("the app's change is shared: %+v %s\n%s", result.Shared, reason(result), strings.Join(pc.lines, "\n"))
	}
	if got := pc.git("log", "-1", "--format=%s", "origin/main"); got != "chore(settings): sync theme in ~/tool.json from pc" || pc.head() != pc.git("rev-parse", "origin/main") {
		t.Errorf("one commit goes out and the checkout moves to it: %s", got)
	}
	mac.sync()
	if mac.homeJSON("tool.json")["theme"] != "light" {
		t.Errorf("the next sync of another machine takes the shared value: %s", mac.readHome("tool.json"))
	}
	pc.writeHome("tool.json", `{"model": "opus", "theme": "dim"}`)
	if again := pc.sync(); len(again.Shared) != 1 || again.Shared[0].State != state.Shared {
		t.Errorf("the app's next change is shared too: %+v\n%s", again.Shared, strings.Join(pc.lines, "\n"))
	}
	head := pc.head()
	if again := pc.sync(); len(again.Shared) != 0 || pc.head() != head {
		t.Errorf("a value already shared is not shared again: %+v", again.Shared)
	}
}

func Test_s77_shared_setting_conflict_keeps_both_apps(t *testing.T) {
	w := setup(t)
	pc, mac := w.pc, w.mac
	shareTheme(w)
	pc.writeHome("tool.json", `{"model": "opus", "theme": "light"}`)
	mac.writeHome("tool.json", `{"model": "opus", "theme": "dim"}`)
	pc.sync()
	result := mac.sync()
	want := []state.SharedSetting{{File: "~/tool.json", Key: "theme", State: state.SharedConflict}}
	if !reflect.DeepEqual(result.Shared, want) || result.State != state.SyncOK || mac.homeJSON("tool.json")["theme"] != "dim" {
		t.Fatalf("the mac keeps its app's value and says so: %+v %s, %s", result.Shared, reason(result), mac.readHome("tool.json"))
	}
	if !mac.printed("theme in ~/tool.json: kept here, the repo's value changed too") || mac.printed(`"dim"`) {
		t.Errorf("the conflict names the key and never the value:\n%s", strings.Join(mac.lines, "\n"))
	}
	pc.sync()
	if pc.homeJSON("tool.json")["theme"] != "light" {
		t.Errorf("the pc's value stays too: %s", pc.readHome("tool.json"))
	}
}

func Test_s78_only_shared_keys_are_committed(t *testing.T) {
	w := setup(t)
	pc := w.pc
	shareTheme(w)
	pc.writeHome("tool.json", `{"model": "sonnet", "theme": "light", "app": "mine"}`)
	pc.sync()
	changed := strings.Fields(pc.git("show", "--format=", "--name-only", "origin/main"))
	if want := []string{config.PreferenceFile("~/tool.json", []string{"theme"})}; !reflect.DeepEqual(changed, want) {
		t.Errorf("the commit holds the shared key alone: %v", changed)
	}
	for _, m := range []*machine{w.mac, w.devbox} {
		m.sync()
		want := map[string]any{"model": "opus", "theme": "light"}
		if got := m.homeJSON("tool.json"); !reflect.DeepEqual(got, want) {
			t.Errorf("%s takes the theme and none of the pc's other keys: %v", m.name, got)
		}
	}
	file := config.PreferenceFile("~/tool.json", []string{"theme"})
	w.mac.remove(file)
	w.mac.sync()
	if w.mac.homeJSON("tool.json")["theme"] != "light" || !w.mac.printed(file+" differs from HEAD") {
		t.Errorf("a shared value's file deleted and not committed holds the timer back:\n%s", strings.Join(w.mac.lines, "\n"))
	}
}

func Test_s79_unpushed_config_holds_shared_settings(t *testing.T) {
	w := setup(t)
	pc := w.pc
	shareTheme(w)
	pc.write("zshrc", "alias v2\n")
	pc.commitAll("feat: zshrc v2")
	pc.writeHome("tool.json", `{"model": "opus", "theme": "light"}`)
	remote := pc.git("rev-parse", "origin/main")
	result := pc.sync()
	want := []state.SharedSetting{{File: "~/tool.json", Key: "theme", State: state.SharedHeld, Reason: state.HeldByUnpushed}}
	if !reflect.DeepEqual(result.Shared, want) || pc.git("rev-parse", "origin/main") != remote || !reflect.DeepEqual(pc.state().Sync.Last.Shared, want) {
		t.Fatalf("an unpushed config commit holds the shared value, and the state says why: %+v\n%s", result.Shared, strings.Join(pc.lines, "\n"))
	}
	if preview := pc.syncWith(sync.Options{DryRun: true}); !reflect.DeepEqual(preview.Shared, want) {
		t.Errorf("a dry run says the same: %+v", preview.Shared)
	}
	pc.git("push", "-q", "origin", "main")
	pc.git("config", "user.name", "")
	if failed := pc.sync(); failed.State != state.SyncError || len(failed.Shared) != 0 || len(pc.state().Sync.Last.Shared) != 0 {
		t.Errorf("a share commit git cannot make records nothing as shared: %s %+v", failed.State, failed.Shared)
	}
	pc.git("config", "--unset", "user.name")
	if again := pc.sync(); len(again.Shared) != 1 || again.Shared[0].State != state.Shared {
		t.Errorf("once the owner pushed, the next sync shares it: %+v\n%s", again.Shared, strings.Join(pc.lines, "\n"))
	}
}

// A share commit is signed as commit.gpgSign says, or not made. A machine with signers takes it
// only with an SSH signature of a key its file names, and blocks on any other until a trusted
// signed commit holds the value.
func Test_s80_signers_take_a_shared_setting_only_with_a_trusted_signature(t *testing.T) {
	w := setup(t)
	pc, mac := w.pc, w.mac
	k := newKeys(t)
	mac.signers = k.signers
	pc.declare(settings, gitconfig, rigtest.File{Target: "~/tool.json", JSON: map[string]any{"theme": rigtest.Sync("dark", "dark", "light", "dim")}})
	pc.commitSigned(k.trusted, "feat: share the theme")
	pc.git("push", "-q", "origin", "main")
	pc.sync()
	mac.sync()
	file := config.PreferenceFile("~/tool.json", []string{"theme"})

	pc.writeHome("tool.json", `{"theme": "light"}`)
	remote := pc.git("rev-parse", "origin/main")
	held := []state.SharedSetting{{File: "~/tool.json", Key: "theme", State: state.SharedHeld, Reason: state.HeldBySigning}}
	if result := pc.sync(); !reflect.DeepEqual(result.Shared, held) || pc.git("rev-parse", "origin/main") != remote || pc.head() != remote {
		t.Fatalf("a signature that fails holds the value and commits nothing unsigned: %+v %s", result.Shared, reason(result))
	}
	if result := mac.sync(); result.State != state.SyncOK || mac.homeJSON("tool.json")["theme"] != "dark" {
		t.Errorf("the mac is not blocked by a held value: %s %s", result.State, reason(result))
	}

	pc.git("config", "gpg.format", "ssh")
	pc.git("config", "user.signingKey", k.trusted)
	if result := pc.sync(); len(result.Shared) != 1 || result.Shared[0].State != state.Shared {
		t.Fatalf("a trusted key signs the share commit: %+v\n%s", result.Shared, strings.Join(pc.lines, "\n"))
	}
	if result := mac.sync(); result.State != state.SyncOK || mac.homeJSON("tool.json")["theme"] != "light" {
		t.Errorf("the mac takes a value a trusted key signed: %s %s", result.State, reason(result))
	}

	for _, c := range []struct {
		name  string
		git   []string
		theme string
	}{
		{"another SSH key", []string{"config", "user.signingKey", k.other}, "dim"},
		{"no signature", []string{"config", "commit.gpgSign", "false"}, "dark"},
	} {
		pc.git(c.git...)
		pc.writeHome("tool.json", `{"theme": "`+c.theme+`"}`)
		pc.sync()
		result := mac.sync()
		if result.State != state.SyncBlocked || result.Reason.Code != state.ReasonRefused || !strings.Contains(result.Reason.Message, file) || mac.homeJSON("tool.json")["theme"] == c.theme {
			t.Fatalf("%s: a machine with signers refuses the shared value: %s %s", c.name, result.State, reason(result))
		}
		pc.commitSigned(k.trusted, "chore: sign off the theme")
		pc.git("push", "-q", "origin", "main")
		if result := mac.sync(); result.State != state.SyncOK || mac.homeJSON("tool.json")["theme"] != c.theme {
			t.Errorf("%s: a trusted signed commit on top brings it in: %s %s", c.name, result.State, reason(result))
		}
	}
}

// The timer signs a share commit only where no program can ask for a passphrase: SSH through
// ssh-keygen with a key file and no agent, outside Windows. Otherwise it holds the value for a
// sync someone starts, which signs as git config says.
func Test_s81_scheduled_sync_signs_only_without_a_prompt(t *testing.T) {
	w := setup(t)
	pc, mac := w.pc, w.mac
	shareTheme(w)
	pc.git("config", "commit.gpgSign", "true")
	pc.writeHome("tool.json", `{"model": "opus", "theme": "light"}`)
	remote := pc.git("rev-parse", "origin/main")
	held := func(reason state.HeldReason) []state.SharedSetting {
		return []state.SharedSetting{{File: "~/tool.json", Key: "theme", State: state.SharedHeld, Reason: reason}}
	}
	if result := pc.syncWith(sync.Options{Scheduled: true}); !reflect.DeepEqual(result.Shared, held(state.HeldForSigningByHand)) || pc.git("rev-parse", "origin/main") != remote {
		t.Fatalf("the timer leaves an OpenPGP signature to a sync someone starts: %+v\n%s", result.Shared, strings.Join(pc.lines, "\n"))
	}
	if result := pc.sync(); !reflect.DeepEqual(result.Shared, held(state.HeldBySigning)) || pc.git("rev-parse", "origin/main") != remote {
		t.Fatalf("a sync someone starts signs as git config says, and a signature that fails holds the value: %+v", result.Shared)
	}
	k := newKeys(t)
	mac.signers = k.signers
	pc.git("config", "gpg.format", "ssh")
	agentOnly := filepath.Join(t.TempDir(), "agent.pub")
	pc.git("config", "user.signingKey", agentOnly)
	public, err := os.ReadFile(k.trusted + ".pub")
	if err != nil || os.WriteFile(agentOnly, public, 0o600) != nil {
		t.Fatal(err)
	}
	if result := pc.syncWith(sync.Options{Scheduled: true}); !reflect.DeepEqual(result.Shared, held(state.HeldForSigningByHand)) {
		t.Fatalf("the timer leaves a key only an agent holds to a sync someone starts: %+v", result.Shared)
	}
	pc.git("config", "user.signingKey", k.trusted)
	result := pc.syncWith(sync.Options{Scheduled: true})
	if runtime.GOOS == "windows" {
		if !reflect.DeepEqual(result.Shared, held(state.HeldForSigningByHand)) {
			t.Errorf("on Windows the timer leaves an SSH signature to a sync someone starts too: %+v", result.Shared)
		}
		return
	}
	if len(result.Shared) != 1 || result.Shared[0].State != state.Shared || !strings.Contains(pc.git("cat-file", "commit", "origin/main"), "BEGIN SSH SIGNATURE") {
		t.Fatalf("the timer signs with SSH: %+v\n%s", result.Shared, strings.Join(pc.lines, "\n"))
	}
	if result := mac.sync(); result.State != state.SyncOK || mac.homeJSON("tool.json")["theme"] != "light" {
		t.Errorf("a machine with signers takes the value the timer signed: %s %s", result.State, reason(result))
	}
}
