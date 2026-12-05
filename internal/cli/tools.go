package cli

import (
	"fmt"

	"github.com/spf13/cobra"

	"github.com/Aquitano/aqt-rig/internal/apply"
	"github.com/Aquitano/aqt-rig/internal/secrets"
)

func toolsCommand(sys *System, g *globals) *cobra.Command {
	var installFlag string
	cmd := &cobra.Command{
		Use:   "tools",
		Short: "Download the Varlock, sops or Node the repo needs, and apply nothing",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			install := installAsk
			if err := choose(&install, installFlag, installAsk, installAuto, installNever); err != nil {
				return fail(ExitUsage, fmt.Errorf("--install-tools: %w", err))
			}
			repo, remembered, err := g.repoPath(sys)
			if err != nil {
				return fail(ExitFailed, err)
			}
			held, err := takeRunLock(sys)
			if err != nil {
				return fail(ExitFailed, err)
			}
			defer func() { _ = held.Release() }()
			_, managed, err := secrets.LoadOnePassword(repo)
			if err != nil {
				return fail(ExitFailed, err)
			}
			tools := secretTools(sys, repo)
			needed, err := neededTools(cmd.Context(), sys, tools, managed, remembered.ExtensionsOff)
			if err != nil {
				return fail(ExitFailed, err)
			}
			p := g.printer(sys)
			if len(needed) == 0 {
				p.line(apply.OK, "tools", "this machine has every tool the repo needs")
				return nil
			}
			missing, err := installTools(cmd.Context(), sys, p, tools, install, needed, "run this tools command again with --install-tools=auto to download")
			if err != nil {
				return fail(ExitFailed, err)
			}
			if len(missing) > 0 {
				return fail(ExitFailed, errQuiet)
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&installFlag, "install-tools", "ask", installToolsUsage)
	return cmd
}
