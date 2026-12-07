package apply

import (
	"errors"
	"testing"

	"github.com/Aquitano/aqt-rig/internal/engine"
)

// ErrCut is what the next run panics with at the point CutAt names.
var ErrCut = errors.New("cut off")

// CutAt ends the next run that reaches point with a link, as if the process ended there, by
// panicking with ErrCut.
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
