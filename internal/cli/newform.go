package cli

import (
	"context"
	"errors"
	"slices"

	"charm.land/huh/v2"

	"github.com/Aquitano/aqt-rig/internal/config"
)

// askForm is askNew; tests replace it, since they never drive the form.
var askForm = askNew

// errNewCancelled is a form someone left; new writes nothing then.
var errNewCancelled = errors.New("cancelled, so nothing was written")

// askNew asks, in one form, every question whose flag was not given and that the answers before
// it make matter. Only a terminal gets here: huh draws its menu even without one.
func askNew(ctx context.Context, sys *System, o *newOptions, given func(flag string) bool) error {
	skip := func(flag string, applies func() bool) func() bool {
		return func() bool { return given(flag) || !applies() }
	}
	always := func() bool { return true }
	agentOptions := make([]huh.Option[string], len(agentChoices))
	for i, name := range agentChoices {
		folder := config.SkillFolder(name)
		chosen := slices.Contains(o.agents, name)
		if chosen {
			folder += ", default"
		}
		agentOptions[i] = huh.NewOption(name+" ("+folder+")", name).Selected(chosen)
	}
	skillOptions := []huh.Option[skillInstall]{
		huh.NewOption("Local (in this repo's shared skills, default)", skillLocal),
		huh.NewOption("Global ("+config.SkillFolder("claude")+" and "+config.SkillFolder("codex")+")", skillGlobal),
		huh.NewOption("None (install later with aqt-rig skill install)", skillNone),
	}
	form := huh.NewForm(
		huh.NewGroup(huh.NewMultiSelect[string]().Title("Coding agents").
			Description("Agents that get your instructions and shared skills, linked into their skill folders.").Options(agentOptions...).
			Value(&o.agents)).WithHideFunc(skip("agents", always)),
		huh.NewGroup(huh.NewConfirm().Title("Install pre-push hook?").
			Description("Blocks git push if the pushed rig.ts does not build.").
			Affirmative("Yes (recommended)").Negative("No").
			Value(&o.prePush)).WithHideFunc(skip("pre-push", always)),
		huh.NewGroup(huh.NewConfirm().Title("Will this repo hold values or secrets, such as your git email or a token?").
			Description("aqt-rig reads them with Varlock.").
			Affirmative("Yes").Negative("No (default)").
			Value(&o.values)).WithHideFunc(skip("values", always)),
		huh.NewGroup(huh.NewConfirm().Title("Add GitHub Actions workflow?").
			Description("Validates the config in CI with aqt-rig "+o.release+".").
			Affirmative("Yes").Negative("No (default)").
			Value(&o.workflow)).WithHideFunc(skip("workflow", func() bool { return o.release != "" })),
		huh.NewGroup(huh.NewSelect[skillInstall]().Title("Install the aqt-rig agent skill?").
			Description("Lets coding agents operate aqt-rig and resolve sync issues.").
			Options(skillOptions...).
			Value(&o.skill)).WithHideFunc(skip("skill", always)),
	).WithInput(sys.Stdin).WithOutput(sys.Stdout)
	err := form.RunWithContext(ctx)
	if errors.Is(err, huh.ErrUserAborted) {
		return errNewCancelled
	}
	return err
}
