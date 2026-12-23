package cli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/spf13/cobra"

	"github.com/Aquitano/aqt-rig/internal/apply"
	"github.com/Aquitano/aqt-rig/internal/config"
	"github.com/Aquitano/aqt-rig/internal/secrets"
	"github.com/Aquitano/aqt-rig/internal/state"
)

// pinResult is the release pin wrote into rig.yaml, or would write in a dry run, and whether that
// changed the file.
type pinResult struct {
	Pin     config.Pin `json:"pin"`
	Changed bool       `json:"changed"`
}

// pinNamed is the pin the arguments name, or this release, as a minimum with --min. It refuses a
// minimum below the first release that reads one.
func pinNamed(sys *System, args []string, minimum bool) (config.Pin, error) {
	pin := config.Pin(config.ReleaseVersion(sys.Version))
	switch {
	case len(args) == 1:
		named, err := config.ParsePin(args[0])
		if err != nil {
			return "", err
		}
		pin = named
	case pin == "":
		return "", errors.New("this aqt-rig is a dev build, which no release has; name the release to pin")
	}
	if minimum {
		pin = config.MinimumPin(config.Pin(pin.Release()))
	}
	if release, ok := pin.Minimum(); ok && !config.MinimumPin(config.FirstMinimumRelease).Allows(release) {
		return "", fmt.Errorf("releases before %s cannot read a minimum pin and would hold back on >=%s; pin --min %s or later, or pin %s for exactly that release", config.FirstMinimumRelease, release, config.FirstMinimumRelease, release)
	}
	return pin, nil
}

// released fails unless GitHub has the release, and says whether it lacks it or could not be asked.
func released(ctx context.Context, sys *System, release string) error {
	err := secrets.Found(ctx, sys.HTTP, config.Releases+"/download/v"+release+"/checksums.txt")
	switch {
	case errors.Is(err, secrets.ErrNoSuchFile):
		return fmt.Errorf("aqt-rig %s has no release: %w", release, err)
	case err != nil:
		return fmt.Errorf("cannot tell whether aqt-rig %s is released: %w", release, err)
	}
	return nil
}

// holds fails when the file no longer holds data, which an edit of it was made from.
func holds(path string, data []byte) error {
	now, err := os.ReadFile(path)
	if err == nil && !bytes.Equal(now, data) {
		err = fmt.Errorf("%s changed meanwhile, so aqt-rig did not write it; run this again", filepath.Base(path))
	}
	return err
}

func pinCommand(sys *System, g *globals) *cobra.Command {
	var dryRun, minimum bool
	cmd := &cobra.Command{
		Use:     "pin [<version>]",
		Short:   "Pin the aqt-rig release every machine applies the repo with, or the lowest one, in rig.yaml",
		Example: "aqt-rig pin 0.6.1\naqt-rig pin --min 0.6.1",
		Args:    cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			pin, err := pinNamed(sys, args, minimum)
			if err != nil {
				return fail(ExitUsage, err)
			}
			repo, err := g.repoPath(sys)
			if err != nil {
				return fail(ExitFailed, err)
			}
			path := filepath.Join(repo, "rig.yaml")
			data, err := os.ReadFile(path)
			if err != nil {
				return fail(ExitFailed, err)
			}
			old, _ := config.ParseRig(data)
			p := g.printer(sys)
			if old.Pin == pin {
				g.result = pinResult{Pin: pin}
				p.line(apply.OK, "pin", "rig.yaml already pins "+string(pin))
				return nil
			}
			pinned, err := config.WithPin(data, pin)
			if err != nil {
				return fail(ExitFailed, err)
			}
			if err := released(cmd.Context(), sys, pin.Release()); err != nil {
				return fail(ExitFailed, fmt.Errorf("nothing is pinned: %w", err))
			}
			g.result = pinResult{Pin: pin, Changed: true}
			if dryRun {
				change := `add rig: "` + string(pin) + `" to rig.yaml`
				if old.Pin != "" {
					change = "change rig: in rig.yaml from " + string(old.Pin) + " to " + string(pin)
				}
				p.line(apply.Info, "pin", "would "+change+"; dry run, nothing changed")
				return nil
			}
			if err := state.EditFile(path, pinned, func() error { return holds(path, data) }); err != nil {
				return fail(ExitFailed, err)
			}
			if _, isMinimum := pin.Minimum(); isMinimum {
				p.line(apply.OK, "pin", "rig.yaml pins "+string(pin)+"; once you commit and push it, a machine with an older release holds sync and apply until it installs "+pin.Release()+" or a later one")
				return nil
			}
			p.line(apply.OK, "pin", "rig.yaml pins "+string(pin)+"; once you commit and push it, a machine with another release holds sync and apply until it installs "+string(pin))
			return nil
		},
	}
	cmd.Flags().BoolVar(&dryRun, "dry-run", false, "print the change to rig.yaml and write nothing")
	cmd.Flags().BoolVar(&minimum, "min", false, "pin the lowest release instead, as >=<version>, so every release at or above it applies the repo")
	return cmd
}
