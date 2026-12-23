package sync_test

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Aquitano/aqt-rig/internal/state"
	"github.com/Aquitano/aqt-rig/internal/sync"
)

// keys are SSH signing keys made for one test: trusted, which the allowed signers file names,
// and other, which it does not.
type keys struct {
	trusted string
	other   string
	signers string
}

func newKeys(t *testing.T) keys {
	t.Helper()
	keygen, err := exec.LookPath("ssh-keygen")
	if err != nil {
		t.Skip("ssh-keygen is not on PATH, and the signed sync scenarios sign commits with it")
	}
	dir := t.TempDir()
	k := keys{trusted: filepath.Join(dir, "trusted"), other: filepath.Join(dir, "other"), signers: filepath.Join(dir, "allowed_signers")}
	for _, key := range []string{k.trusted, k.other} {
		if out, err := exec.Command(keygen, "-q", "-t", "ed25519", "-N", "", "-C", filepath.Base(key), "-f", key).CombinedOutput(); err != nil {
			t.Fatalf("ssh-keygen: %v: %s", err, out)
		}
	}
	public, err := os.ReadFile(k.trusted + ".pub")
	if err != nil {
		t.Fatal(err)
	}
	fields := strings.Fields(string(public))
	if err := os.WriteFile(k.signers, []byte("owner@example.invalid "+fields[0]+" "+fields[1]+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return k
}

// commitSigned commits every change, an empty commit when there is none, signed with key.
func (m *machine) commitSigned(key, message string) {
	m.w.t.Helper()
	m.git("add", "-A")
	m.git("-c", "gpg.format=ssh", "-c", "user.signingkey="+key, "-c", "gpg.ssh.program=ssh-keygen", "commit", "-q", "--allow-empty", "-S", "-m", message)
}

const fable = `{"model": "fable", "env": {"TIMEOUT": "120000"}, "theme": "dark"}`

func Test_s65_unsigned_config_held(t *testing.T) {
	w := setup(t)
	k := newKeys(t)
	w.mac.signers = k.signers
	w.pc.declare(fable, gitconfig)
	w.pc.commitSigned(k.other, "feat: switch the model")
	w.pc.git("push", "-q", "origin", "main")
	untrusted := w.pc.head()
	before := w.mac.head()
	result := w.mac.sync()
	if result.State != state.SyncBlocked || result.Reason.Code != state.ReasonRefused || !strings.Contains(result.Reason.Message, untrusted[:12]) ||
		!strings.Contains(result.Reason.Message, module) {
		t.Errorf("a config change signed by a key the signers file does not name: %s %s", result.State, reason(result))
	}
	if w.mac.head() != before || w.mac.setting("model") != "opus" {
		t.Error("mac moved its checkout or applied the unsigned config")
	}
	w.pc.commitSigned(k.trusted, "chore: sign off the model switch")
	w.pc.git("push", "-q", "origin", "main")
	if result := w.mac.sync(); result.State != state.SyncOK || w.mac.setting("model") != "fable" {
		t.Errorf("after a trusted signed commit on top: %s %s", result.State, reason(result))
	}
}

func Test_s66_skills_travel_unsigned(t *testing.T) {
	w := setup(t)
	k := newKeys(t)
	w.mac.signers = k.signers
	w.pc.declare(fable, gitconfig)
	w.pc.commitSigned(k.trusted, "feat: switch the model")
	w.pc.git("push", "-q", "origin", "main")
	w.devbox.write(ownB, "own-b devbox\n")
	if result := w.devbox.sync(); result.State != state.SyncOK || result.Pushed == 0 {
		t.Fatalf("devbox: %s %s", result.State, reason(result))
	}
	w.mac.write(ownA, "own-a mac\n")
	result := w.mac.sync()
	if result.State != state.SyncOK || result.Update != state.MergeCommit || w.mac.setting("model") != "fable" || w.mac.read(ownB) != "own-b devbox\n" {
		t.Errorf("unsigned skill commits and merges on top of signed config: %s %s %s", result.State, result.Update, reason(result))
	}
}

func Test_s67_older_signed_config_held(t *testing.T) {
	w := setup(t)
	k := newKeys(t)
	w.mac.signers = k.signers
	w.pc.declare(fable, gitconfig)
	w.pc.commitSigned(k.trusted, "feat: switch the model")
	w.pc.declare(settings, gitconfig+"  email = me@example.invalid\n")
	w.pc.commitSigned(k.trusted, "feat: back to opus, with an email")
	w.pc.declare(fable, gitconfig)
	w.pc.commitAll("chore: tidy")
	w.pc.git("push", "-q", "origin", "main")
	rollback := w.pc.head()
	result := w.mac.sync()
	if result.State != state.SyncBlocked || result.Reason.Code != state.ReasonRefused || !strings.Contains(result.Reason.Message, rollback[:12]) {
		t.Errorf("an unsigned commit that brings back the config of an older signed one: %s %s", result.State, reason(result))
	}
	if w.mac.setting("model") != "opus" {
		t.Error("mac applied the config the unsigned commit brought back")
	}
}

func Test_s68_signers_unreadable(t *testing.T) {
	w := setup(t)
	k := newKeys(t)
	w.mac.signers = filepath.Join(filepath.Dir(k.signers), "missing")
	w.pc.declare(fable, gitconfig)
	w.pc.commitSigned(k.trusted, "feat: switch the model")
	w.pc.git("push", "-q", "origin", "main")
	before := w.mac.head()
	result := w.mac.sync()
	if result.State != state.SyncBlocked || result.Reason.Code != state.ReasonRefused || !strings.Contains(result.Reason.Message, w.mac.signers) {
		t.Errorf("a signers file that cannot be read: %s %s", result.State, reason(result))
	}
	if w.mac.head() != before || w.mac.setting("model") != "opus" {
		t.Error("mac moved its checkout or applied without checking signatures")
	}
}

func Test_s69_merged_config_held(t *testing.T) {
	w := setup(t)
	k := newKeys(t)
	w.mac.signers = k.signers
	lines := "alias a\nalias b\nalias c\nalias d\nalias e\nalias f\nalias g\n"
	w.pc.write("zshrc", lines)
	w.pc.commitSigned(k.trusted, "feat: more aliases")
	w.pc.git("push", "-q", "origin", "main")
	if result := w.mac.sync(); result.State != state.SyncOK {
		t.Fatalf("mac: %s %s", result.State, reason(result))
	}
	local := strings.Replace(lines, "alias a", "alias mac", 1)
	w.mac.write("zshrc", local)
	w.mac.commitAll("feat: an alias of mac's own")
	w.pc.declare(fable, gitconfig)
	w.pc.commitSigned(k.trusted, "feat: switch the model")
	w.pc.git("push", "-q", "origin", "main")
	result := w.mac.sync()
	if result.State != state.SyncOK || result.Update != state.MergeCommit || w.mac.setting("model") != "fable" || w.mac.read("zshrc") != local {
		t.Fatalf("a signed change merged beside a local one in another file: %s %s %s", result.State, result.Update, reason(result))
	}
	w.pc.write("zshrc", strings.Replace(lines, "alias g", "alias pc", 1))
	w.pc.commitSigned(k.trusted, "feat: an alias of pc's own")
	w.pc.git("push", "-q", "origin", "main")
	before := w.mac.head()
	result = w.mac.sync()
	if result.State != state.SyncBlocked || result.Reason.Code != state.ReasonRefused || !slices.Contains(result.Reason.Files, "zshrc") {
		t.Errorf("a clean merge that gives zshrc lines no signed commit holds together: %s %s", result.State, reason(result))
	}
	if w.mac.head() != before || w.mac.read("zshrc") != local {
		t.Error("mac took in the merge")
	}
}

func Test_s70_marker_makes_no_skill(t *testing.T) {
	w := setup(t)
	k := newKeys(t)
	w.mac.signers = k.signers
	tool := skills + "/tools/run.sh"
	w.pc.write(tool, "echo signed\n")
	w.pc.commitSigned(k.trusted, "feat: a tool beside the skills")
	w.pc.git("push", "-q", "origin", "main")
	if result := w.mac.sync(); result.State != state.SyncOK || w.mac.read(tool) != "echo signed\n" {
		t.Fatalf("mac: %s %s", result.State, reason(result))
	}
	fresh := skills + "/fresh/SKILL.md"
	w.pc.write(fresh, "a new skill\n")
	w.pc.commitAll("feat: a new skill")
	w.pc.git("push", "-q", "origin", "main")
	if result := w.mac.sync(); result.State != state.SyncOK || w.mac.read(fresh) != "a new skill\n" {
		t.Fatalf("an unsigned new skill: %s %s", result.State, reason(result))
	}
	marker := skills + "/tools/SKILL.md"
	w.pc.write(marker, "now a skill\n")
	w.pc.commitAll("feat: make tools a skill")
	w.pc.git("push", "-q", "origin", "main")
	before := w.mac.head()
	result := w.mac.sync()
	if result.State != state.SyncBlocked || result.Reason.Code != state.ReasonRefused || !slices.Contains(result.Reason.Files, marker) {
		t.Errorf("an unsigned SKILL.md in a folder that holds config: %s %s", result.State, reason(result))
	}
	if w.mac.head() != before || w.mac.exists(marker) {
		t.Error("mac took in the marker")
	}
}

func Test_s71_skill_renamed_in_case(t *testing.T) {
	w := setup(t)
	k := newKeys(t)
	w.mac.signers = k.signers
	renamed := skills + "/Own-A/SKILL.md"
	w.pc.git("mv", skills+"/own-a", skills+"/own-a-case")
	w.pc.git("mv", skills+"/own-a-case", skills+"/Own-A")
	w.pc.commitAll("refactor: rename own-a in case")
	w.pc.git("push", "-q", "origin", "main")
	if result := w.mac.sync(); result.State != state.SyncOK || !strings.Contains(w.mac.git("ls-files"), renamed) {
		t.Errorf("an unsigned rename of a skill that changes only case: %s %s", result.State, reason(result))
	}
}

// The mac takes in the signed tool and the unsigned marker in one sync, so only the signed commit
// shows that the folder held config.
func Test_s74_marker_in_group_makes_no_skill(t *testing.T) {
	w := setup(t)
	k := newKeys(t)
	w.mac.signers = k.signers
	tool := skills + "/tstack/tools/run.sh"
	w.pc.write(tool, "echo signed\n")
	w.pc.commitSigned(k.trusted, "feat: a tool in a group")
	marker := skills + "/tstack/tools/SKILL.md"
	w.pc.write(marker, "now a skill\n")
	w.pc.write(tool, "echo unsigned\n")
	w.pc.commitAll("feat: make tools a skill")
	w.pc.git("push", "-q", "origin", "main")
	before := w.mac.head()
	result := w.mac.sync()
	if result.State != state.SyncBlocked || result.Reason.Code != state.ReasonRefused || !slices.Contains(result.Reason.Files, tool) {
		t.Errorf("an unsigned SKILL.md in a folder of a group that holds config: %s %s", result.State, reason(result))
	}
	if w.mac.head() != before || w.mac.exists(tool) {
		t.Error("mac took in the unsigned change")
	}
}

// The release a pin asks for is one the timer's sync may install, so only a commit that passed the
// check, or the one the checkout is on, gives it.
func Test_s82_unsigned_pin_asks_for_no_release(t *testing.T) {
	w := setup(t)
	k := newKeys(t)
	w.mac.signers, w.mac.version = k.signers, "0.6.0"
	newer := func() string {
		t.Helper()
		result, err := sync.Run(context.Background(), sync.Env{Apply: w.mac.applyEnv(), Machine: "mac", Version: w.mac.version}, sync.Options{Scheduled: true})
		if err != nil {
			t.Fatal(err)
		}
		return result.NewerRelease
	}
	w.pin(`"0.7.0"`)
	if release := newer(); release != "" || w.mac.state().Sync.Last.Reason.Code != state.ReasonRefused {
		t.Errorf("an unsigned pin asks for %q: %s", release, reason(w.mac.state().Sync.Last))
	}
	w.pc.commitSigned(k.trusted, "chore: sign off the pin")
	w.pc.git("push", "-q", "origin", "main")
	if release := newer(); release != "0.7.0" {
		t.Errorf("a signed pin asks for %q", release)
	}
	w.mac.signers = filepath.Join(filepath.Dir(k.signers), "missing")
	if release := newer(); release != "" {
		t.Errorf("with a signers file that cannot be read, the pin asks for %q", release)
	}
}
