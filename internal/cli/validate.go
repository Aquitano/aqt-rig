package cli

import (
	"encoding/json"
	"errors"
	"fmt"

	"github.com/spf13/cobra"

	"github.com/Aquitano/aqt-rig/internal/apply"
	"github.com/Aquitano/aqt-rig/internal/config"
	"github.com/Aquitano/aqt-rig/internal/secrets"
	"github.com/Aquitano/aqt-rig/internal/validate"
)

func validateCommand(sys *System, g *globals) *cobra.Command {
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "validate",
		Short: "Report every problem in the config, and run nothing",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			repo, _, err := g.repoPath(sys)
			if err != nil {
				return fail(ExitFailed, err)
			}
			stop, err := rebuild(cmd.Context(), sys, newPrinter(sys.Stderr, false), repo, false)
			defer stop()
			var report validate.Report
			var unbuilt unbuiltError
			switch {
			case errors.As(err, &unbuilt):
				report.Problems = []validate.Problem{{File: config.EntryFile, Message: "does not build: " + unbuilt.err.Error()}}
			default:
				// A lock file that cannot be read is a problem Run reports on it.
				report, err = validate.Run(cmd.Context(), secrets.Tools{Home: sys.Home, Repo: repo, Getenv: sys.Getenv, Environ: sys.Environ})
				if err != nil {
					return fail(ExitFailed, err)
				}
			}
			if report.Unchecked != "" {
				newPrinter(sys.Stderr, false).line(apply.Warn, "values", report.Unchecked)
			}
			newPrinter(sys.Stderr, false).line(apply.Info, "types", "aqt-rig checks what rig.ts builds, not its types; run tsc --noEmit in the repo, in an editor or CI, for those")
			if err := printProblems(sys, g, report.Problems, asJSON); err != nil {
				return fail(ExitFailed, err)
			}
			if len(report.Problems) > 0 {
				return fail(ExitFailed, errQuiet)
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "print the problems as a JSON list")
	return cmd
}

func printProblems(sys *System, g *globals, problems []validate.Problem, asJSON bool) error {
	switch {
	case asJSON:
		data, err := json.MarshalIndent(append([]validate.Problem{}, problems...), "", "  ")
		if err != nil {
			return err
		}
		fmt.Fprintln(sys.Stdout, string(data))
	case len(problems) == 0:
		g.printer(sys).line(apply.OK, "valid", "no problems found")
	default:
		for _, problem := range problems {
			fmt.Fprintln(sys.Stdout, problem)
		}
	}
	return nil
}
