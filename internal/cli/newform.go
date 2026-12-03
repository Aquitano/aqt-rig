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
		agentOptions[i] = huh.NewOption(a.name+"  "+folder, a.name).Selected(slices.Contains(o.agents, a.name))
	}
	form := huh.NewForm(
		huh.NewGroup(huh.NewSelect[config.Format]().Title("Config format").Options(
			huh.NewOption("TypeScript: rig.ts with types, built into a lock file", config.TypeScript),
			huh.NewOption("YAML: rig.yaml and folder config.yaml files, no runtime", config.YAML),
		).Value(&o.format)).WithHideFunc(skip("config", always)),
		huh.NewGroup(huh.NewSelect[config.LockMode]().Title("Where the built config lives").Options(
			huh.NewOption("Committed: rig.lock.yaml in git, so a new machine applies without Node", config.LockCommitted),
			huh.NewOption("Local: each machine builds .rig/rig.lock.yaml and needs Node", config.LockLocal),
		).Value(&o.lock)).WithHideFunc(skip("lock", ts)),
		huh.NewGroup(huh.NewSelect[config.InstallPolicy]().Title("May mise install Node when aqt-rig needs it").Options(
			huh.NewOption("auto: yes", config.InstallAuto),
			huh.NewOption("ask: ask at a terminal, never without one", config.InstallAsk),
			huh.NewOption("never: only use a Node that is installed", config.InstallNever),
		).Value(&o.install)).WithHideFunc(skip("runtime-install", ts)),
		huh.NewGroup(huh.NewSelect[secretsSource]().Title("Values every machine shares").Options(
			huh.NewOption("SOPS: encrypted in secrets.sops.json", secretsSOPS),
			huh.NewOption("none: each machine's own .env.local only", secretsNone),
		).Value(&o.secrets)).WithHideFunc(skip("secrets", always)),
		huh.NewGroup(huh.NewMultiSelect[string]().Title("Agents that get the shared skills").Options(agentOptions...).
			Value(&o.agents)).WithHideFunc(skip("agents", always)),
		huh.NewGroup(huh.NewConfirm().Title("Refuse a push whose rig.lock.yaml is stale for its rig.ts?").
			Value(&o.prePush)).WithHideFunc(skip("pre-push", func() bool { return ts() && o.lock == config.LockCommitted })),
		huh.NewGroup(huh.NewConfirm().Title("Add a GitHub Actions workflow that checks the config with aqt-rig "+o.release+"?").
			Value(&o.workflow)).WithHideFunc(skip("workflow", func() bool { return o.release != "" })),
	).WithInput(sys.Stdin).WithOutput(sys.Stdout)
	err := form.RunWithContext(ctx)
	if errors.Is(err, huh.ErrUserAborted) {
		return errNewCancelled
	}
	return err
}
