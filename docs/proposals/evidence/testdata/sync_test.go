package sync_test

import (
	"os"
	"testing"

	"github.com/Aquitano/aqt-rig/internal/state"
)

// A mixed update is held as a unit, then a later signature can unblock it.
// Neither the original author nor the final skill-only tip needs to sign.
func TestRigDesignSignedBoundary(t *testing.T) {
	w := setup(t)
	keys := newKeys(t)
	send, receive := w.pc, w.mac
	receive.signers = keys.signers
	before, initial := receive.head(), receive.read(ownA)
	send.declare(fable, gitconfig)
	send.write(ownA, "updated skill\n")
	send.commitAll("feat: change skill and config")
	send.git("push", "-q", "origin", "main")
	if result := receive.sync(); result.State != state.SyncBlocked || result.Reason.Code != state.ReasonRefused ||
		receive.head() != before || receive.read(ownA) != initial || receive.setting("model") != "opus" {
		t.Fatalf("mixed update was not held: %v", result)
	}
	send.commitSigned(keys.trusted, "chore: approve the resulting configuration")
	send.write(ownB, "a second skill\n")
	send.commitAll("feat: update another skill")
	send.git("push", "-q", "origin", "main")
	if result := receive.sync(); result.State != state.SyncOK || receive.head() != send.head() ||
		receive.read(ownB) != send.read(ownB) || receive.setting("model") != "fable" {
		t.Fatalf("a signed repair with unsigned skills failed: %v", result)
	}
	before = receive.head()
	if err := os.WriteFile(keys.signers, nil, 0600); err != nil {
		t.Fatal(err)
	}
	send.declare(settings, gitconfig)
	send.commitSigned(keys.trusted, "feat: change model after key withdrawal")
	send.git("push", "-q", "origin", "main")
	if result := receive.sync(); result.State != state.SyncBlocked || receive.head() != before || receive.setting("model") != "fable" {
		t.Fatalf("withdrawn configuration key was still trusted: %v", result)
	}
}
