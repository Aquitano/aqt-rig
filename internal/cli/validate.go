package cli

import (
	"fmt"

	"github.com/spf13/cobra"

	"github.com/Aquitano/aqt-rig/internal/apply"
	"github.com/Aquitano/aqt-rig/internal/config"
	"github.com/Aquitano/aqt-rig/internal/rigts"
	"github.com/Aquitano/aqt-rig/internal/validate"
)

func validateCommand(sys *System, g *globals) *cobra.Command {
	cmd := &cobra.Command{
		Use:     "validate",
		Short:   "Report every problem in the config and its types, write .rig/aqt-rig.ts, and run nothing",
		Example: "aqt-rig validate",
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			repo, _, err := g.repoPath(sys)
			if err != nil {
				return fail(ExitFailed, err)
			}
			built, err := runRig(cmd.Context(), sys, repo, true)
			if err != nil {
				return fail(ExitFailed, err)
			}
			// A rig.ts that does not build is a problem Run reports.
			tools := secretTools(sys, repo)
			report, err := validate.Run(cmd.Context(), tools)
			if err != nil {
				return fail(ExitFailed, err)
			}
			report.Untyped(built.Untyped)
			rig, rigErr := config.LoadRig(repo)
			// Without a rig.yaml that loads, nothing wrote the helper tsc reads.
			if rigErr == nil {
				report.CheckTypes(cmd.Context(), tools)
			}
			if report.Unchecked != "" {
				newPrinter(sys.Stderr, false).line(apply.Warn, "values", report.Unchecked)
			}
			if report.TypesUnchecked != "" {
				newPrinter(sys.Stderr, false).line(apply.Warn, "types", report.TypesUnchecked)
			}
			check := config.CheckPin(rig.Pin, sys.Version)
			switch check.Verdict {
			case config.PinMismatch, config.PinTooOld:
				newPrinter(sys.Stderr, false).line(apply.Warn, "pin", "this machine differs from the pin: "+check.Held())
			case config.PinDev:
				newPrinter(sys.Stderr, false).line(apply.Warn, "pin", check.DevWarning())
			case config.Unpinned, config.PinMatches, config.PinSatisfied:
			}
			modules, _ := rigts.Outdated(repo, release(sys.Version))
			for _, s := range modules {
				switch s.State {
				case rigts.ModuleBehind, rigts.ModuleEdited, rigts.ModuleEditedBehind:
					newPrinter(sys.Stderr, false).line(apply.Warn, "modules", moduleLine(s))
				case rigts.ModuleCurrent, rigts.ModuleUnknown:
				}
			}
			if err := printProblems(sys, g, report.Problems); err != nil {
				return fail(ExitFailed, err)
			}
			if len(report.Problems) > 0 {
				return fail(ExitFailed, errQuiet)
			}
			return nil
		},
	}
	return cmd
}

func printProblems(sys *System, g *globals, problems []validate.Problem) error {
	switch {
	case g.json:
		return g.document(append([]validate.Problem{}, problems...))
	case len(problems) == 0:
		g.printer(sys).line(apply.OK, "valid", "no problems found")
	default:
		for _, problem := range problems {
			fmt.Fprintln(sys.Stdout, problem)
		}
	}
	return nil
}
