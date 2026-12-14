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
		Use:   "validate",
		Short: "Report every problem in the config and its types, and write .rig/aqt-rig.ts",
		Long: "Report every problem in the config and its types, and write .rig/aqt-rig.ts. It runs rig.ts in aqt-rig's sandbox, tsc, " +
			"and, in a repo you chose with --repo or machine.yaml, git and Varlock, whose config can start other programs. " +
			"In a repo it only found in the current folder, neither runs, and the check ends with exit code 3 when that left part of it out.",
		Example: "aqt-rig validate",
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			found, _, err := g.readRepo(sys)
			if err != nil {
				return fail(ExitFailed, err)
			}
			repo := found.Path
			rt := runtimeFor(sys)
			rt.NotChosen = !found.Chosen()
			built, err := runRigIn(cmd.Context(), rt, repo, true)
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
			partial := leftOut(tools.NotChosen && tools.HasSchema(), report.IgnoresUnchecked != "")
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
	if report.IgnoresUnchecked != "" {
		newPrinter(sys.Stderr, false).line(apply.Warn, "git", report.IgnoresUnchecked)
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

// leftOut is what a check of a repo the user did not choose left out, since Varlock or git did not
// run, or "" when the check is whole.
func leftOut(varlock, git bool) string {
	switch {
	case varlock && git:
		return "Varlock and git did not run, so the values and the files git ignores went unchecked"
	case varlock:
		return "Varlock did not run, so the values went unchecked"
	case git:
		return "git did not run, so the files git ignores went unchecked"
	}
	return ""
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
