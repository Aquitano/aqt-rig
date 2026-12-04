package generated

import (
	"testing"

	"github.com/Aquitano/aqt-rig/internal/state"
)

// FailWrites makes every write of a generated file fail with err until the test ends.
func FailWrites(t *testing.T, err error) {
	t.Helper()
	t.Cleanup(func() { writeFile = state.ReplaceFile })
	writeFile = func(string, []byte) error { return err }
}
