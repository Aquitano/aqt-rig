package cli

import (
	"fmt"
	"maps"
	"slices"

	"github.com/spf13/cobra"

	"github.com/Aquitano/aqt-rig/internal/apply"
	"github.com/Aquitano/aqt-rig/internal/config"
	"github.com/Aquitano/aqt-rig/internal/validate"
)

// problemsResult is the result of a command that lists problems as validate --json does.
type problemsResult struct {
	Problems []validate.Problem `json:"problems"`
}

type listedProfile struct {
	Name string    `json:"name"`
	OS   config.OS `json:"os"`
}

// profilesCommand lists the profiles, so that a program can offer them. Like validate it takes
// no lock and runs nothing but rig.ts.
func profilesCommand(sys *System, g *globals) *cobra.Command {
	return &cobra.Command{
		Use:     "profiles",
		Short:   "List the profiles rig.ts declares, and the default for each OS",
		Example: "aqt-rig profiles",
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			repo, _, err := g.repoPath(sys)
			if err != nil {
				return fail(ExitFailed, err)
			}
			if _, err := runRig(cmd.Context(), sys, repo, false); err != nil {
				return fail(ExitFailed, err)
			}
			p := g.printer(sys)
			profiles, err := config.LoadProfiles(repo)
			if err != nil {
				problems := validate.Check(repo)
				if len(problems) == 0 {
					return fail(ExitFailed, err)
				}
				for _, problem := range problems {
					fmt.Fprintln(p.w, problem)
				}
				g.result = problemsResult{problems}
				return fail(ExitFailed, errQuiet)
			}
			listed := []listedProfile{}
			for _, name := range slices.Sorted(maps.Keys(profiles.Named)) {
				listed = append(listed, listedProfile{name, profiles.Named[name].OS})
				p.line(apply.Info, "profile", fmt.Sprintf("%s, for %s", name, profiles.Named[name].OS))
			}
			for _, system := range slices.Sorted(maps.Keys(profiles.Default)) {
				p.line(apply.Info, "default", fmt.Sprintf("%s for %s", profiles.Default[system], system))
			}
			g.result = struct {
				Profiles []listedProfile      `json:"profiles"`
				Default  map[config.OS]string `json:"default"`
			}{listed, profiles.Default}
			return nil
		},
	}
}
