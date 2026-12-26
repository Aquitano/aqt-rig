package cli

import (
	"context"
	"fmt"
	"os"
	"slices"

	"github.com/spf13/cobra"

	"github.com/Aquitano/aqt-rig/internal/config"
	"github.com/Aquitano/aqt-rig/internal/hook"
	"github.com/Aquitano/aqt-rig/internal/validate"
)

// hookCommand is what the git hooks aqt-rig writes run. It works on the repo git runs it in and
// takes no lock, since sync's own push runs it while sync holds the run lock.
func hookCommand(sys *System) *cobra.Command {
	cmd := &cobra.Command{
		Use:                        "hook",
		Short:                      "Run a git hook aqt-rig installed",
		Hidden:                     true,
		Args:                       unknownCommand,
		SuggestionsMinimumDistance: 2,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return cmd.Help()
		},
	}
	cmd.AddCommand(&cobra.Command{
		Use:   "pre-push <remote> [<url>]",
		Short: "Refuse a push that changes the TypeScript when the pushed rig.ts does not build or builds a config with problems",
		Args:  cobra.RangeArgs(1, 2),
		RunE: func(cmd *cobra.Command, args []string) error {
			repo, err := os.Getwd()
			if err != nil {
				return fail(ExitFailed, err)
			}
			if err := hook.PrePush(cmd.Context(), repo, args[0], sys.Stdin, checkedBuild(sys)); err != nil {
				fmt.Fprintln(sys.Stderr, "aqt-rig: "+err.Error())
				return fail(ExitFailed, errQuiet)
			}
			return nil
		},
	})
	return cmd
}

// checkedBuild runs rig.ts in memory and checks what it built as build does. It runs no Varlock,
// which only some machines have; CI validates. It checks the skill names of only, exclude and
// requires only when the push changes rig.yaml or a file rig.ts loaded, so sync's push of a skill
// it deleted goes out while a name of that skill stays for validate to report.
func checkedBuild(sys *System) hook.Build {
	return func(ctx context.Context, dir string, files []config.CommitFile, changed []string) ([]string, error) {
		built, err := runtimeFor(sys).Evaluate(ctx, dir)
		if err != nil {
			return nil, err
		}
		defer config.UsePlan(dir, built)()
		skillNames := changed == nil || slices.ContainsFunc(changed, func(file string) bool {
			_, loaded := built.Files[file]
			return loaded || file == "rig.yaml"
		})
		var problems []string
		for _, problem := range validate.CheckCommit(dir, files, skillNames).Problems {
			problems = append(problems, problem.String())
		}
		return problems, nil
	}
}
