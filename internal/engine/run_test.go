package engine

import (
	"errors"
	"strings"
	"testing"
)

// racing is a store of one address whose write always finds it changed.
type racing struct{ live string }

func (racing) Equal(a, b string) bool       { return a == b }
func (racing) Nothing() string              { return "" }
func (racing) Orphan(string) bool           { return false }
func (s racing) Look(string) (string, bool) { return s.live, false }
func (racing) Stage(string, string)         {}
func (racing) Write() error                 { return ErrChanged }

func TestARacedWriteWhoseRecordsCannotBePutBackFails(t *testing.T) {
	saves := 0
	save := func(Records[string]) error {
		saves++
		if saves > 1 {
			return errors.New("disk full")
		}
		return nil
	}
	record := &Record[string]{Before: "old", Base: "old"}
	result := Run[string](racing{live: "old"}, []Address[string]{{Key: "k", Want: Declare("new"), Record: record}}, Options{}, save)
	if result.Err == nil || errors.Is(result.Err, ErrChanged) || !strings.Contains(result.Err.Error(), "disk full") {
		t.Fatalf("err = %v, want the failed save and not a race", result.Err)
	}
	if got := result.Decided[0].Outcome; got != Failed {
		t.Errorf("outcome = %v, want %v", got, Failed)
	}
}
