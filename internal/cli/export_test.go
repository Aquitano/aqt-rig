package cli

import (
	"context"

	"github.com/Aquitano/aqt-rig/internal/config"
)

// AnswerNewWith makes new's form answer with this format and lock mode until restore is called.
func AnswerNewWith(format config.Format, lock config.LockMode) (restore func()) {
	old := askForm
	askForm = func(_ context.Context, _ *System, o *newOptions, _ func(string) bool) error {
		o.format, o.lock = format, lock
		return nil
	}
	return func() { askForm = old }
}
