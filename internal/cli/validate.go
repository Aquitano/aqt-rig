package cli

import (
	"fmt"

	"github.com/spf13/cobra"

	"github.com/Aquitano/aqt-rig/internal/apply"
	"github.com/Aquitano/aqt-rig/internal/config"
	"github.com/Aquitano/aqt-rig/internal/rigts"
	"github.com/Aquitano/aqt-rig/internal/secrets"
	"github.com/Aquitano/aqt-rig/internal/validate"
)

func validateCommand(sys *System, g *globals) *cobra.Command {
	cmd := &cobra.Command{
		Use:     "validate",
		Short:   "Report every problem in the config, write .rig/aqt-rig.ts, and run nothing",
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
			report, err := validate.Run(cmd.Context(), secrets.Tools{Home: sys.Home, Repo: repo, Getenv: sys.Getenv, Environ: sys.Environ})
			if err != nil {
				return fail(ExitFailed, err)
			}
			report.Untyped(built.Untyped)
			if report.Unchecked != "" {
				newPrinter(sys.Stderr, false).line(apply.Warn, "values", report.Unchecked)
			}
			rig, _ := config.LoadRig(repo)
			check := config.CheckPin(rig.Pin, sys.Version)
			switch check.Verdict {
			case config.PinMismatch, config.PinTooOld:
				newPrinter(sys.Stderr, false).line(apply.Warn, "pin", "this machine differs from the pin: "+check.Held())
			case config.PinDev:
				newPrinter(sys.Stderr, false).line(apply.Warn, "pin", check.DevWarning())
			case config.Unpinned, config.PinMatches, config.PinSatisfied:
			}
			if file := rigts.UnmappedLibImport(cmd.Context(), repo); file != "" {
				newPrinter(sys.Stderr, false).line(apply.Warn, "types", file+" imports from aqt-rig/, which tsconfig.json does not map, so tsc cannot find it; add \"aqt-rig/*\": [\"./.rig/lib/*\"] to compilerOptions.paths")
			}
			modules, _ := rigts.Outdated(repo, release(sys.Version))
			for _, s := range modules {
				switch s.State {
				case rigts.ModuleBehind, rigts.ModuleEdited, rigts.ModuleEditedBehind:
					newPrinter(sys.Stderr, false).line(apply.Warn, "modules", moduleLine(s))
				case rigts.ModuleCurrent, rigts.ModuleUnknown:
				}
			}
			newPrinter(sys.Stderr, false).line(apply.Info, "types", "aqt-rig checks what rig.ts builds, not its types; run tsc --noEmit in the repo, in an editor or CI, for those")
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
