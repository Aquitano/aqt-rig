package generated

import (
	"errors"
	"testing"

	"github.com/Aquitano/aqt-rig/internal/engine"
	"github.com/Aquitano/aqt-rig/internal/state"
)

// FailWrites makes every write of a generated file fail with err until the test ends.
func FailWrites(t *testing.T, err error) {
	t.Helper()
	t.Cleanup(func() { writeFile = state.ReplaceFile })
	writeFile = func(string, []byte) error { return err }
}

// BeforeWrite runs change right before each write compares the file again, until the test ends.
func BeforeWrite(t *testing.T, change func()) {
	t.Helper()
	t.Cleanup(func() { beforeWrite = func() {} })
	beforeWrite = change
}

// BeforeMove runs change between the look at where a folder in the way goes and its move, until
// the test ends.
func BeforeMove(t *testing.T, change func()) {
	t.Helper()
	t.Cleanup(func() { beforeMove = func() {} })
	beforeMove = change
}

// ErrCut is what the next store run panics with at the point CutAt names.
var ErrCut = errors.New("cut off")

// CutAt ends the next store run that reaches point, as if the process ended there, by panicking
// with ErrCut.
func CutAt(t *testing.T, point engine.Point) {
	t.Helper()
	t.Cleanup(func() { reached = func(engine.Point) {} })
	reached = func(p engine.Point) {
		if p == point {
			reached = func(engine.Point) {}
			panic(ErrCut)
		}
	}
}
