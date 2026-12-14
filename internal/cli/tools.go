package cli

import (
	"context"
	"errors"
	"fmt"
	"runtime"
	"strings"

	"github.com/spf13/cobra"

	"github.com/Aquitano/aqt-rig/internal/apply"
	"github.com/Aquitano/aqt-rig/internal/extensions"
	"github.com/Aquitano/aqt-rig/internal/secrets"
	"github.com/Aquitano/aqt-rig/internal/state"
)

type toolInstall string

const (
	installAsk   toolInstall = "ask"
	installAuto  toolInstall = "auto"
	installNever toolInstall = "never"
)

const installToolsUsage = "download a missing Varlock, TypeScript or Node the repo needs: ask at a terminal, auto, or never"

func secretTools(sys *System, repo string) secrets.Tools {
	return secrets.Tools{Home: sys.Home, Repo: repo, Getenv: sys.Getenv, Environ: sys.Environ}
}

func toolsCommand(sys *System, g *globals) *cobra.Command {
	var installFlag string
	cmd := &cobra.Command{
		Use:     "tools",
		Short:   "Download the Varlock, TypeScript or Node a repo you chose needs, and apply nothing",
		Example: "aqt-rig tools",
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			install := installAsk
			if err := choose(&install, installFlag, installAsk, installAuto, installNever); err != nil {
				return fail(ExitUsage, fmt.Errorf("--install-tools: %w", err))
			}
			repo, remembered, err := g.chosenRepo(sys, "tools")
			if err != nil {
				return fail(ExitFailed, err)
			}
			held, err := takeRunLock(sys)
			if err != nil {
				return fail(ExitFailed, err)
			}
			defer func() { _ = held.Release() }()
			tools := secretTools(sys, repo.Path)
			needed, err := neededTools(cmd.Context(), sys, tools, remembered.ExtensionsOff)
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

// prepareTools offers the tools the repo needs in one question.
func prepareTools(ctx context.Context, sys *System, p printer, repo string, extensionsOff bool, policy toolInstall) error {
	tools := secretTools(sys, repo)
	needed, err := neededTools(ctx, sys, tools, extensionsOff)
	if err != nil {
		return err
	}
	_, err = installTools(ctx, sys, p, tools, policy, needed, "run this init again with --install-tools=auto to download")
	return err
}

// neededTools are the tools aqt-rig downloads that the repo needs and this machine lacks.
func neededTools(ctx context.Context, sys *System, tools secrets.Tools, extensionsOff bool) ([]secrets.Tool, error) {
	var needed []secrets.Tool
	if tools.HasSchema() && !tools.HasVarlock(ctx) {
		needed = append(needed, secrets.Varlock)
	}
	if tools.HasTSConfig() && !tools.HasTypeScript(ctx) {
		needed = append(needed, secrets.TypeScript)
	}
	if !extensionsOff {
		node, err := needsNode(ctx, sys, tools.Repo)
		if err != nil {
			return needed, err
		}
		if node {
			needed = append(needed, secrets.Node)
		}
	}
	return needed, nil
}

// needsNode says the commit the checkout is on has an extension, and no node is there to run it,
// as extensions look for one.
func needsNode(ctx context.Context, sys *System, repo string) (bool, error) {
	has, err := extensions.HasExtension(ctx, repo)
	if err != nil || !has {
		return false, err
	}
	_, err = extensionEnv(sys, state.Open(sys.Home), repo).Node(ctx)
	if errors.Is(err, extensions.ErrNoNode) && ctx.Err() == nil {
		return true, nil
	}
	return false, err
}

// installTools installs the tools the policy allows, and returns those still missing. A tool
// with no download for this platform, or that fails to install, is a warning, so init goes on to
// apply. retry says how to download what the policy left out.
func installTools(ctx context.Context, sys *System, p printer, tools secrets.Tools, policy toolInstall, needed []secrets.Tool, retry string) ([]secrets.Tool, error) {
	var offered, missing []secrets.Tool
	var size int64
	for _, tool := range needed {
		asset, ok := sys.Downloads[tool]
		if !ok {
			p.line(apply.Warn, "tools", fmt.Sprintf("%s is not available for %s/%s", tool, secrets.HostOS(), runtime.GOARCH))
			missing = append(missing, tool)
			continue
		}
		offered = append(offered, tool)
		size += asset.Size
	}
	if len(offered) == 0 {
		return missing, nil
	}
	names := make([]string, len(offered))
	for i, tool := range offered {
		names[i] = tool.String()
	}
	listed := strings.Join(names, " and ")
	install := false
	switch policy {
	case installAuto:
		install = true
	case installAsk:
		if sys.Terminal && sys.Prompter != nil {
			question := fmt.Sprintf("Download %s (%.0f MB) into aqt-rig's state folder? [y/N] ", listed, float64(size)/1e6)
			yes, err := sys.Prompter.Confirm(ctx, question)
			if err != nil {
				return needed, err
			}
			install = yes
		}
	case installNever:
	}
	if !install {
		p.line(apply.Warn, "tools", listed+" not found; "+retry)
		return append(missing, offered...), nil
	}
	for _, tool := range offered {
		if err := tools.Install(ctx, sys.HTTP, tool, sys.Downloads[tool]); err != nil {
			if ctx.Err() != nil {
				return needed, ctx.Err()
			}
			p.line(apply.Warn, "tools", err.Error())
			missing = append(missing, tool)
			continue
		}
		p.line(apply.OK, "tools", "installed "+tool.String()+", SHA-256 "+sys.Downloads[tool].SHA256)
	}
	return missing, nil
}
