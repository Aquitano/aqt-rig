package cli

import (
	"fmt"

	"github.com/spf13/cobra"

	"github.com/Aquitano/aqt-rig/internal/apply"
	"github.com/Aquitano/aqt-rig/internal/rigts"
)

// addResult is the module add copied into the repo, every file it wrote or changed, and the
// places that still name the module, which it left for a person.
type addResult struct {
	Module    string   `json:"module"`
	Files     []string `json:"files"`
	Untouched []string `json:"untouched,omitempty"`
}

func addCommand(sys *System, g *globals) *cobra.Command {
	return &cobra.Command{
		Use:     "add <module>",
		Short:   "Copy a module of aqt-rig's library, such as agents, into the repo and import it from there",
		Example: "aqt-rig add agents",
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			repo, _, err := g.repoPath(sys)
			if err != nil {
				return fail(ExitFailed, err)
			}
			done, err := rigts.Add(cmd.Context(), repo, args[0], release(sys.Version))
			p := g.printer(sys)
			for _, file := range done.Files {
				p.line(apply.OK, "add", file)
			}
			if err != nil {
				return fail(ExitFailed, err)
			}
			g.result = addResult{Module: args[0], Files: done.Files, Untouched: done.Untouched}
			for _, place := range done.Untouched {
				p.line(apply.Warn, "add", place+" still names aqt-rig/"+args[0]+" outside an import with a plain string; change it by hand if it imports the module")
			}
			if len(done.Untouched) > 0 {
				return fail(ExitAttention, errQuiet)
			}
			p.line(apply.Info, "add", "the repo imports "+args[0]+" from "+rigts.ModulesFolder+"/"+args[0]+" now, and "+rigts.ModulesManifest+" records the copy; commit them with the files above")
			return nil
		},
	}
}

// outdatedResult is how each copy lib/modules.json lists stands to the module this aqt-rig ships.
type outdatedResult struct {
	Modules []rigts.ModuleStatus `json:"modules"`
}

func outdatedCommand(sys *System, g *globals) *cobra.Command {
	return &cobra.Command{
		Use:     "outdated",
		Short:   "Say how each module the repo copied stands to the one this aqt-rig ships",
		Example: "aqt-rig outdated",
		Args:    cobra.NoArgs,
		RunE: func(*cobra.Command, []string) error {
			repo, _, err := g.repoPath(sys)
			if err != nil {
				return fail(ExitFailed, err)
			}
			statuses, err := rigts.Outdated(repo, release(sys.Version))
			if err != nil {
				return fail(ExitFailed, err)
			}
			g.result = outdatedResult{Modules: statuses}
			p := g.printer(sys)
			for _, s := range statuses {
				p.line(apply.Info, s.Name, moduleLine(s))
			}
			if len(statuses) == 0 {
				p.line(apply.Info, "outdated", rigts.ModulesManifest+" lists no module; aqt-rig add <module> copies one")
			}
			return nil
		},
	}
}

func moduleLine(s rigts.ModuleStatus) string {
	shipped := "this aqt-rig ships " + s.Shipped
	if s.State == rigts.ModuleUnknown {
		shipped = "this aqt-rig ships none"
	}
	return fmt.Sprintf("%s, copied from %s, %s: %s", s.Path, s.Copied, shipped, s.State)
}
