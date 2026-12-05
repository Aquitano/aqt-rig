package cli

import (
	"context"
	"fmt"
	"os"

	"github.com/spf13/cobra"

	"github.com/Aquitano/aqt-rig/internal/hook"
)

// hookCommand is what the git hooks aqt-rig writes run. It works on the repo git runs it in and
// takes no lock, since sync's own push runs it while sync holds the run lock.
func hookCommand(sys *System) *cobra.Command {
	cmd := &cobra.Command{
		Use:    "hook",
		Short:  "Run a git hook aqt-rig installed",
		Hidden: true,
		Args:   cobra.NoArgs,
	}
	cmd.AddCommand(&cobra.Command{
		Use:   "pre-push <remote> [<url>]",
		Short: "Refuse a push that changes the TypeScript when the pushed rig.ts does not build",
		Args:  cobra.RangeArgs(1, 2),
		RunE: func(cmd *cobra.Command, args []string) error {
			repo, err := os.Getwd()
			if err != nil {
				return fail(ExitFailed, err)
			}
			if err := hook.PrePush(cmd.Context(), repo, args[0], sys.Stdin, buildOnly(sys)); err != nil {
				fmt.Fprintln(sys.Stderr, "aqt-rig: "+err.Error())
				return fail(ExitFailed, errQuiet)
			}
			return nil
		},
	})
	return cmd
}

// buildOnly runs rig.ts in memory. It runs no validate, which may need tools and values only some
// machines have; CI validates.
func buildOnly(sys *System) hook.Build {
	return func(ctx context.Context, dir string) error {
		_, err := runtimeFor(ctx, sys).Evaluate(ctx, dir)
		return err
	}
}
