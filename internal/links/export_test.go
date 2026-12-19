package links

import (
	"os"
	"testing"
)

// FailLinks makes every new link fail with err until the test ends.
func FailLinks(t *testing.T, err error) {
	t.Helper()
	t.Cleanup(func() { symlink = os.Symlink })
	symlink = func(string, string) error { return err }
}

// FailCleanup makes removing the old link a relink moved aside fail with err until the test ends.
func FailCleanup(t *testing.T, err error) {
	t.Helper()
	t.Cleanup(func() { removeAside = os.Remove })
	removeAside = func(string) error { return err }
}
