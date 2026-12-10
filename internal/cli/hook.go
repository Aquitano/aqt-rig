package cli

import (
	"context"
	"fmt"
	"os"

	"github.com/spf13/cobra"

	"github.com/Aquitano/aqt-rig/internal/config"
	"github.com/Aquitano/aqt-rig/internal/hook"
	"github.com/Aquitano/aqt-rig/internal/rigts"
	"github.com/Aquitano/aqt-rig/internal/validate"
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

// checkedBuild runs rig.ts in memory, checks what it built as build does, and checks the types.
// It runs no Varlock, which only some machines have, so the values are typed as public text; CI
// validates.
func checkedBuild(sys *System) hook.Build {
	return func(ctx context.Context, dir string, files []config.CommitFile) ([]string, error) {
		built, err := runtimeFor(sys).Evaluate(ctx, dir)
		if err != nil {
			return nil, err
		}
		defer config.UsePlan(dir, built)()
		report := validate.CheckCommit(dir, files)
		paths := make([]string, len(files))
		for i, file := range files {
			paths[i] = file.Path
		}
		if err := rigts.WriteCommitHelper(dir, paths); err != nil {
			return nil, err
		}
		tools := secretTools(sys, dir)
		report.CheckTypes(ctx, tools)
		// A repo without tsconfig.json has no type check, and its pushes need no word about it.
		if report.TypesUnchecked != "" && tools.HasTSConfig() {
			fmt.Fprintln(sys.Stderr, "aqt-rig: "+report.TypesUnchecked)
		}
		var problems []string
		for _, problem := range report.Problems {
			problems = append(problems, problem.String())
		}
		return problems, nil
	}
}
