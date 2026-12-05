package links

import (
	"os"
	"testing"
)

// RefuseFileLinks makes every file link fail as Windows refuses one to an account without the
// privilege, for the rest of the test.
func RefuseFileLinks(t *testing.T) {
	t.Helper()
	symlink = func(string, string) error { return errNoFileLinks }
	t.Cleanup(func() { symlink = os.Symlink })
}
