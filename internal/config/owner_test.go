package config

import (
	"os"
	"runtime"
	"testing"
)

// The walk up from the current folder skips a folder the user does not own, as git does.
func TestOwnedByUserIsFalseForAFolderOfAnotherUser(t *testing.T) {
	if !ownedByUser(t.TempDir()) {
		t.Error("a folder the test made is not its own")
	}
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("no folder of another user to read here")
	}
	if ownedByUser("/") {
		t.Error("/ counts as the user's own")
	}
}
