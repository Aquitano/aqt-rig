package cli

import "context"

// AnswerProfileWith makes init's profile list answer with name, and records the names it
// offered, until restore is called.
func AnswerProfileWith(name string, offered *[]string) (restore func()) {
	old := askProfile
	askProfile = func(_ context.Context, _ *System, names []string) (string, error) {
		*offered = names
		return name, nil
	}
	return func() { askProfile = old }
}

// Rename is how new moves what it built into place.
var Rename = rename
