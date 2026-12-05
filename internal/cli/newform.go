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
	ts := func() bool { return o.format == config.TypeScript }
	skip := func(flag string, applies func() bool) func() bool {
		return func() bool { return given(flag) || !applies() }
	}
	always := func() bool { return true }
	agentOptions := make([]huh.Option[string], len(agentChoices))
	for i, a := range agentChoices {
		folder := a.dir
		if folder == "" {
			folder = "~/." + a.name + "/skills"
		}
		chosen := slices.Contains(o.agents, a.name)
		if chosen {
			folder += ", default"
		}
		agentOptions[i] = huh.NewOption(a.name+" ("+folder+")", a.name).Selected(chosen)
	}
	form := huh.NewForm(
		huh.NewGroup(huh.NewSelect[config.Format]().Title("Config format").
			Description("How you write profiles, links, and install steps.").Options(
			huh.NewOption("TypeScript (recommended, type-checked)", config.TypeScript),
			huh.NewOption("YAML (no build step)", config.YAML),
		).Value(&o.format)).WithHideFunc(skip("config", always)),
		huh.NewGroup(huh.NewSelect[config.LockMode]().Title("Lock file").
			Description("aqt-rig builds rig.ts into a lock file before applying.").Options(
			huh.NewOption("Committed (recommended, reviewed in git)", config.LockCommitted),
			huh.NewOption("Local (each machine builds its own)", config.LockLocal),
		).Value(&o.lock)).WithHideFunc(skip("lock", ts)),
		huh.NewGroup(huh.NewSelect[config.InstallPolicy]().Title("Install Node for extensions with mise").
			Description("What to do when the Node version extensions run with is not installed.").Options(
			huh.NewOption("Auto (default, install without asking)", config.InstallAuto),
			huh.NewOption("Ask (prompt at a terminal only)", config.InstallAsk),
			huh.NewOption("Never (use installed Node only)", config.InstallNever),
		).Value(&o.install)).WithHideFunc(skip("runtime-install", ts)),
		huh.NewGroup(huh.NewSelect[secretsSource]().Title("Shared secrets").
			Description("How to handle secrets needed by more than one machine.").Options(
			huh.NewOption("SOPS (default, encrypted in git)", secretsSOPS),
			huh.NewOption("None (local .env.local per machine)", secretsNone),
		).Value(&o.secrets)).WithHideFunc(skip("secrets", always)),
		huh.NewGroup(huh.NewMultiSelect[string]().Title("Agent skill folders").
			Description("Folders where aqt-rig links your shared skills.").Options(agentOptions...).
			Value(&o.agents)).WithHideFunc(skip("agents", always)),
		huh.NewGroup(huh.NewConfirm().Title("Install pre-push hook?").
			Description("Blocks git push if rig.ts changed without rebuilding rig.lock.yaml.").
			Affirmative("Yes (recommended)").Negative("No").
			Value(&o.prePush)).WithHideFunc(skip("pre-push", func() bool { return ts() && o.lock == config.LockCommitted })),
		huh.NewGroup(huh.NewConfirm().Title("Add GitHub Actions workflow?").
			Description("Validates the config in CI with aqt-rig "+o.release+".").
			Affirmative("Yes").Negative("No (default)").
			Value(&o.workflow)).WithHideFunc(skip("workflow", func() bool { return o.release != "" })),
	).WithInput(sys.Stdin).WithOutput(sys.Stdout)
	err := form.RunWithContext(ctx)
	if errors.Is(err, huh.ErrUserAborted) {
		return errNewCancelled
	}
	return err
}
