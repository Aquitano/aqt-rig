package cli

import (
	"context"
	"slices"

	"github.com/spf13/cobra"
)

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

// AnswerSkillScopeWith makes `skill install` at a terminal choose scope ("global" or "local")
// until restore is called.
func AnswerSkillScopeWith(scope string) (restore func()) {
	old := askSkillScope
	askSkillScope = func(context.Context, *System) (skillScope, error) {
		return skillScope(scope), nil
	}
	return func() { askSkillScope = old }
}

// Rename is how new moves what it built into place.
var Rename = rename

// CommandPaths are the names of every command aqt-rig runs, as its first arguments.
func CommandPaths() [][]string {
	var paths [][]string
	var walk func(*cobra.Command, []string)
	walk = func(cmd *cobra.Command, path []string) {
		if cmd.Runnable() {
			paths = append(paths, path)
		}
		for _, sub := range cmd.Commands() {
			walk(sub, append(slices.Clone(path), sub.Name()))
		}
	}
	walk(newRoot(&System{}, &globals{}), nil)
	return paths
}
