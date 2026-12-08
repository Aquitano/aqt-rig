package cli

import (
	"github.com/spf13/cobra"

	"github.com/Aquitano/aqt-rig/internal/apply"
	"github.com/Aquitano/aqt-rig/internal/rigts"
)

// ejectResult is the module eject copied into the repo, and every file it wrote or changed.
type ejectResult struct {
	Module string   `json:"module"`
	Files  []string `json:"files"`
}

func ejectCommand(sys *System, g *globals) *cobra.Command {
	return &cobra.Command{
		Use:   "eject <module>",
		Short: "Copy a module of aqt-rig's library, such as agents, into the repo and import it from there",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			repo, _, err := g.repoPath(sys)
			if err != nil {
				return fail(ExitFailed, err)
			}
			files, err := rigts.Eject(cmd.Context(), repo, args[0], release(sys.Version))
			p := g.printer(sys)
			for _, file := range files {
				p.line(apply.OK, "eject", file)
			}
			if err != nil {
				return fail(ExitFailed, err)
			}
			g.result = ejectResult{Module: args[0], Files: files}
			p.line(apply.Info, "eject", "the repo imports "+args[0]+" from "+rigts.EjectFolder+"/"+args[0]+" now; commit it with the files above")
			return nil
		},
	}
}
