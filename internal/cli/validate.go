package cli

import (
	"fmt"

	"github.com/spf13/cobra"

	"github.com/Aquitano/aqt-rig/internal/apply"
	"github.com/Aquitano/aqt-rig/internal/command"
	"github.com/Aquitano/aqt-rig/internal/config"
	"github.com/Aquitano/aqt-rig/internal/rigts"
	"github.com/Aquitano/aqt-rig/internal/validate"
)

func validateCommand(sys *System, g *globals) *cobra.Command {
	var requireTypes bool
	cmd := &cobra.Command{
		Use:   "validate",
		Short: "Check the config and refresh editor types in a repo you chose",
		Long: "Run rig.ts in aqt-rig's sandbox and check the config. In a repo you chose, validate also writes .rig/aqt-rig.ts " +
			"and runs Varlock, git and tsc. In a repo it only found in the current folder, it skips these steps " +
			"and a check without a problem ends partial with exit code 3.",
		Example: "aqt-rig validate\naqt-rig --repo . validate --require-types",
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			found, _, err := g.readRepo(sys)
			if err != nil {
				return fail(ExitFailed, err)
			}
			repo := found.Path
			built, err := runRig(cmd.Context(), sys, repo, found.Chosen())
			if err != nil {
				return fail(ExitFailed, err)
			}
			// A rig.ts that does not build is a problem Run reports.
			tools := secretTools(sys, repo)
			tools.NotChosen = !found.Chosen()
			report, err := validate.Run(cmd.Context(), tools, built.Untyped)
			if err != nil {
				return fail(ExitFailed, err)
			}
			printNotes(sys, repo, report)
			partial := ""
			if tools.NotChosen {
				partial = "aqt-rig only found this repo in the current folder, so Varlock, git and tsc did not run; --repo " + command.PathArg(repo) + " runs them"
			} else if requireTypes && report.TypesUnchecked != "" {
				partial = "the required TypeScript check did not run"
			}
			if err := printProblems(sys, g, report.Problems, partial); err != nil {
				return fail(ExitFailed, err)
			}
			switch {
			case len(report.Problems) > 0:
				return fail(ExitFailed, errQuiet)
			case partial != "":
				return fail(ExitAttention, errQuiet)
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&requireTypes, "require-types", false, "exit 3 if TypeScript was skipped and no problems were found")
	return cmd
}

// printNotes says on standard error what validate left unchecked, how this machine stands to the
// pin, and which module copies are edited or behind. None of them is a problem of the config.
func printNotes(sys *System, repo string, report validate.Report) {
	rig, _ := config.LoadRig(repo)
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
}

// printProblems prints the problems, and when there are none says so, unless partial says what
// was left out of the check.
func printProblems(sys *System, g *globals, problems []validate.Problem, partial string) error {
	switch {
	case g.json:
		return g.document(append([]validate.Problem{}, problems...))
	case len(problems) == 0 && partial != "":
		g.printer(sys).line(apply.Warn, "partial", "no problems found in what ran, but "+partial)
	case len(problems) == 0:
		g.printer(sys).line(apply.OK, "valid", "no problems found")
	default:
		for _, problem := range problems {
			fmt.Fprintln(sys.Stdout, problem)
		}
	}
	return nil
}
