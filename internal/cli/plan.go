package cli

import (
	"errors"
	"fmt"

	"github.com/spf13/cobra"

	"github.com/Aquitano/aqt-rig/internal/apply"
	"github.com/Aquitano/aqt-rig/internal/config"
)

func planCommand(sys *System, g *globals) *cobra.Command {
	var from string
	var exitCode bool
	cmd := &cobra.Command{
		Use:     "plan <profile>",
		Short:   "Show what a profile declares on any OS, without reading machine values or running steps",
		Example: "aqt-rig plan win\naqt-rig plan win --from lin",
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if exitCode && from == "" {
				return fail(ExitUsage, errors.New("--exit-code needs --from <profile>"))
			}
			repo, _, err := g.repoPath(sys)
			if err != nil {
				return fail(ExitFailed, err)
			}
			if _, err := runRig(cmd.Context(), sys, repo, false); err != nil {
				return fail(ExitFailed, err)
			}
			profiles, err := config.LoadProfiles(repo)
			if err != nil {
				return fail(ExitFailed, err)
			}
			plan, err := profiles.DescribePlan(repo, args[0])
			if err != nil {
				return fail(ExitFailed, err)
			}
			p := g.printer(sys)
			if from == "" {
				p.line(apply.Info, "profile", fmt.Sprintf("%s, for %s", plan.Profile, plan.OS))
				for _, c := range plan.Calls {
					p.line(apply.Info, "plan", fmt.Sprintf("%s  %s", c.At, c.Call))
				}
				g.result = plan
				return nil
			}
			before, err := profiles.DescribePlan(repo, from)
			if err != nil {
				return fail(ExitFailed, err)
			}
			comparison := plan.Compare(before)
			p.line(apply.Info, "profile", fmt.Sprintf("%s (%s) compared with %s (%s)", plan.Profile, plan.OS, from, before.OS))
			if len(comparison.Changes) == 0 {
				p.line(apply.OK, "plan", "both profiles make the same calls")
			}
			for _, change := range comparison.Changes {
				p.line(apply.Info, "plan", describeChange(change))
			}
			g.result = comparison
			if exitCode && len(comparison.Changes) > 0 {
				return fail(ExitAttention, errQuiet)
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&from, "from", "", "show only the calls that differ from this profile")
	cmd.Flags().BoolVar(&exitCode, "exit-code", false, "exit with 3 when the calls differ from --from")
	return cmd
}
