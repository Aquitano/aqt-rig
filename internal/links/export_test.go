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
