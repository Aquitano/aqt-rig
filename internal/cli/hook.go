package cli

import (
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
		Short: "Refuse a push that changes the TypeScript and carries a stale rig.lock.yaml",
		Args:  cobra.RangeArgs(1, 2),
		RunE: func(cmd *cobra.Command, args []string) error {
			repo, err := os.Getwd()
			if err != nil {
				return fail(ExitFailed, err)
			}
			if err := hook.PrePush(cmd.Context(), repo, args[0], sys.Stdin, sys.Stderr); err != nil {
				fmt.Fprintln(sys.Stderr, "aqt-rig: "+err.Error())
				return fail(ExitFailed, errQuiet)
			}
			return nil
		},
	})
	return cmd
}
