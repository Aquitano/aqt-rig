package status_test

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"github.com/Aquitano/aqt-rig/internal/status"
)

// A run holds back until its inputs match HEAD, which an ignored file never does by itself, so
// the line names the condition and promises no catch-up.
func TestAHeldBackApplySaysWhatLetsSyncApplyAgain(t *testing.T) {
	var out bytes.Buffer
	s := status.Status{
		Repo:  status.Repo{Path: "/home/me/.dotfiles"},
		Apply: status.Apply{State: status.ApplyHeldBack, At: ago(time.Minute), HeldBack: []string{"/home/me/.dotfiles/common/imgup/imgup"}},
	}
	status.Text(&out, s, "/home/me", "me", "aqt-rig timer on", now)
	if want := "held back, 1 minute ago: common/imgup/imgup not as HEAD holds; sync applies again once each matches HEAD"; !strings.Contains(out.String(), want) {
		t.Errorf("want %q in:\n%s", want, out.String())
	}
}
