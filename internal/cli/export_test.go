package cli

import (
	"context"
	"slices"
	"strings"

	"github.com/spf13/cobra"
)

// ScaffoldSkills is the folder new installs the agent skill into.
const ScaffoldSkills = scaffoldSkills

// Pick is what a menu offered and the answer a test gave.
type Pick struct {
	Offered []string
	Answer  string
}

// Picked are the picks since someone last cleared it. Only a test that replaces a menu adds to it,
// and such a test runs alone.
var Picked []Pick

// AnswerProfileWith makes init's profile list answer with name, and records the names it
// offered, until restore is called.
func AnswerProfileWith(name string, offered *[]string) (restore func()) {
	old := askProfile
	askProfile = func(_ context.Context, _ *System, names []string) (string, error) {
		*offered = names
		Picked = append(Picked, Pick{names, name})
		return name, nil
	}
	return func() { askProfile = old }
}

// AnswerSkillScopeWith makes `skill install` at a terminal choose scope ("global" or "local")
// until restore is called.
func AnswerSkillScopeWith(scope string) (restore func()) {
	old := askSkillScope
	askSkillScope = func(context.Context, *System) (skillScope, error) {
		labels := map[string]string{"local": "Local (config repository's shared skills folder)", "global": "Global (~/.claude/skills and ~/.agents/skills)"}
		Picked = append(Picked, Pick{[]string{labels["local"], labels["global"]}, labels[scope]})
		return skillScope(scope), nil
	}
	return func() { askSkillScope = old }
}

// AnswerNewSkillWith makes `new` at a terminal set its skill option to choice ("local", "global",
// or "none") and sets asked when the form runs, until restore is called.
func AnswerNewSkillWith(choice string, asked *bool) (restore func()) {
	old := askForm
	askForm = func(_ context.Context, _ *System, o *newOptions, _ func(string) bool) error {
		*asked = true
		o.skill = skillInstall(choice)
		pickNew(*o)
		return nil
	}
	return func() { askForm = old }
}

// pickNew adds the answers that give o to Picked, one for each question of the form. Several answers
// to one question have a line each, and a question for yes or no offers only itself.
func pickNew(o newOptions) {
	agents := []string{"claude (~/.claude/skills, default)", "codex (~/.agents/skills, default)", "opencode (~/.agents/skills)"}
	var chosen []string
	for i, name := range agentChoices {
		if slices.Contains(o.agents, name) {
			chosen = append(chosen, agents[i])
		}
	}
	yes := func(question string, answer bool) Pick {
		return Pick{[]string{question + " [y/N] "}, pick(answer, "y", "n")}
	}
	places := []string{"Local (in this repo's shared skills, default)", "Global (~/.claude/skills and ~/.agents/skills)", "None (install later with aqt-rig skill install)"}
	upgrades := []string{"None (default)", "mise", "Homebrew formulae", "Both"}
	Picked = append(Picked,
		Pick{agents, strings.Join(chosen, "\n")},
		yes("Will this repo hold values or secrets, such as your git email or a token? aqt-rig reads them with Varlock.", o.values),
		yes("Add GitHub Actions workflow? Validates the config in CI with aqt-rig "+o.release+".", o.workflow),
		Pick{places, places[slices.Index([]skillInstall{skillLocal, skillGlobal, skillNone}, o.skill)]},
		Pick{upgrades, upgrades[slices.Index([]upgradeChoice{upgradeNone, upgradeMise, upgradeBrew, upgradeAll}, o.upgrade)]},
	)
}

// AnswerNewUpgradeWith makes `new` at a terminal set its upgrade option to choice ("none",
// "mise", "brew-formulae" or "all") until restore is called.
func AnswerNewUpgradeWith(choice string) (restore func()) {
	old := askForm
	askForm = func(_ context.Context, _ *System, o *newOptions, _ func(string) bool) error {
		o.upgrade = upgradeChoice(choice)
		pickNew(*o)
		return nil
	}
	return func() { askForm = old }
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
