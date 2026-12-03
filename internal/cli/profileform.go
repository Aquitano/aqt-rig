package cli

import (
	"context"
	"errors"

	"charm.land/huh/v2"

	"github.com/Aquitano/aqt-rig/internal/config"
)

// askProfile is askProfileForm; tests replace it, since they never drive the form.
var askProfile = askProfileForm

var errProfileCancelled = errors.New("cancelled before a profile was saved, so nothing was applied")

// pickProfile lets init's user pick one of the profiles for this OS when the repo has no default
// for it. With none for this OS it picks nothing, and config.Load says why.
func pickProfile(ctx context.Context, sys *System, m machine) (string, error) {
	profiles, err := config.LoadProfiles(m.repo)
	if err != nil {
		return "", err
	}
	names := profiles.For(m.os)
	if len(names) == 0 {
		return "", nil
	}
	return askProfile(ctx, sys, names)
}

func askProfileForm(ctx context.Context, sys *System, names []string) (string, error) {
	chosen := names[0]
	err := huh.NewForm(huh.NewGroup(huh.NewSelect[string]().Title("Profile").
		Description("The repo names no default profile for this OS.").
		Options(huh.NewOptions(names...)...).Value(&chosen))).
		WithInput(sys.Stdin).WithOutput(sys.Stdout).RunWithContext(ctx)
	if errors.Is(err, huh.ErrUserAborted) {
		return "", errProfileCancelled
	}
	return chosen, err
}
