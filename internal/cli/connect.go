package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"runtime"
	"slices"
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

const installToolsUsage = "download a missing Varlock, sops or Node the repo needs: ask at a terminal, auto, or never"

func secretTools(sys *System, repo string) secrets.Tools {
	return secrets.Tools{Home: sys.Home, Repo: repo, Getenv: sys.Getenv, Environ: sys.Environ}
}

// prepareTools offers the tools the repo needs in one question, and says whether the repo uses
// 1Password.
func prepareTools(ctx context.Context, sys *System, p printer, repo string, extensionsOff bool, policy toolInstall) (bool, error) {
	provider, managed, err := secrets.LoadOnePassword(repo)
	if err != nil {
		return false, err
	}
	if managed {
		p.line(apply.Info, "secrets", "this repo uses 1Password")
	}
	tools := secretTools(sys, repo)
	needed, err := neededTools(ctx, sys, tools, managed, extensionsOff)
	if err != nil {
		return managed, err
	}
	missing, err := installTools(ctx, sys, p, tools, policy, needed, "run this init again with --install-tools=auto to download")
	if err != nil {
		return managed, err
	}
	if managed {
		if !slices.Contains(missing, secrets.Varlock) {
			return true, offerOnePassword(ctx, sys, p, tools, provider)
		}
		p.line(apply.Warn, "secrets", "1Password values may wait; run aqt-rig secret connect when ready")
	}
	return managed, nil
}

// neededTools are the tools aqt-rig downloads that the repo needs and this machine lacks.
func neededTools(ctx context.Context, sys *System, tools secrets.Tools, managed, extensionsOff bool) ([]secrets.Tool, error) {
	var needed []secrets.Tool
	if tools.HasSchema() && !tools.HasVarlock(ctx, managed) {
		needed = append(needed, secrets.Varlock)
	}
	if tools.UsesSops() && !tools.HasSops(ctx) {
		needed = append(needed, secrets.Sops)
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

func offerOnePassword(ctx context.Context, sys *System, p printer, tools secrets.Tools, provider secrets.OnePassword) error {
	if tools.CheckOnePassword(ctx, provider) == nil {
		p.line(apply.OK, "secrets", "this run can read the configured 1Password field")
		return nil
	}
	if sys.Getenv(secrets.OnePasswordToken) != "" {
		p.line(apply.Warn, "secrets", "the supplied 1Password token could not read the field; fix it or unset it and run aqt-rig secret connect")
		return nil
	}
	if sys.Terminal && sys.Prompter != nil {
		yes, err := sys.Prompter.Confirm(ctx, "Connect this machine to 1Password now? [y/N] ")
		if err != nil {
			return err
		}
		if yes {
			err := connectOnePassword(ctx, sys, p, tools, provider, false)
			if err == nil {
				return nil
			}
			if ctx.Err() != nil {
				return ctx.Err()
			}
			p.line(apply.Warn, "secrets", err.Error())
		}
	}
	p.line(apply.Warn, "secrets", "1Password values may wait; run aqt-rig secret connect when ready")
	return nil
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
		p.line(apply.OK, "tools", "installed "+tool.String())
	}
	return missing, nil
}

func secretConnectCommand(sys *System, g *globals) *cobra.Command {
	var fromStdin bool
	cmd := &cobra.Command{
		Use:   "connect",
		Short: "Connect this checkout to its configured 1Password vault",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			repo, _, err := g.repoPath(sys)
			if err != nil {
				return fail(ExitFailed, err)
			}
			held, err := takeRunLock(sys)
			if err != nil {
				return fail(ExitFailed, err)
			}
			defer func() { _ = held.Release() }()
			provider, managed, err := secrets.LoadOnePassword(repo)
			if err != nil {
				return fail(ExitFailed, err)
			}
			if !managed {
				return fail(ExitUsage, errors.New("this repo does not declare the aqt-rig 1Password preset"))
			}
			p := g.printer(sys)
			tools := secretTools(sys, repo)
			var needed []secrets.Tool
			if !tools.HasVarlock(cmd.Context(), true) {
				needed = []secrets.Tool{secrets.Varlock}
			}
			missing, err := installTools(cmd.Context(), sys, p, tools, installAsk, needed, "run this secret connect again at a terminal, without --stdin, to download")
			if err != nil {
				return fail(ExitFailed, err)
			}
			if len(missing) > 0 {
				return fail(ExitFailed, errQuiet)
			}
			if err := connectOnePassword(cmd.Context(), sys, p, tools, provider, fromStdin); err != nil {
				return fail(ExitFailed, err)
			}
			p.line(apply.Info, "secrets", "run aqt-rig apply to render files using this connection")
			return nil
		},
	}
	cmd.Flags().BoolVar(&fromStdin, "stdin", false, "read the 1Password service-account token from standard input")
	return cmd
}

func connectOnePassword(ctx context.Context, sys *System, p printer, tools secrets.Tools, provider secrets.OnePassword, fromStdin bool) error {
	var token string
	var err error
	switch {
	case fromStdin:
		token, err = readStdinSecret(io.LimitReader(sys.Stdin, secrets.MaxOnePasswordTokenBytes+3))
	case sys.Terminal && sys.Prompter != nil:
		token, err = sys.Prompter.ReadSecret(ctx, "1Password service-account token: ")
	default:
		return errNoTerminal
	}
	if err != nil {
		return err
	}
	if err := tools.ConnectOnePassword(ctx, provider, token); err != nil {
		return err
	}
	p.line(apply.OK, "secrets", "1Password read verified and token saved locally; scheduled access is checked on the next timer run")
	return nil
}

// verifyScheduledSecrets runs also after a sync that stopped or failed, since an unusable
// credential is often why it did.
func verifyScheduledSecrets(ctx context.Context, sys *System, say apply.Printer, repo string, dryRun bool) {
	if dryRun {
		return
	}
	held, err := takeRunLock(sys)
	if err != nil {
		if !errors.Is(err, errRunning) {
			say(apply.Warn, "secrets", err.Error())
		}
		return
	}
	defer func() { _ = held.Release() }()
	provider, managed, err := secrets.LoadOnePassword(repo)
	if err != nil {
		say(apply.Warn, "secrets", err.Error())
		return
	}
	if !managed {
		return
	}
	checked, err := secretTools(sys, repo).VerifyScheduledOnePassword(ctx, provider)
	if err != nil {
		say(apply.Warn, "secrets", "scheduled 1Password access not verified: "+err.Error())
	} else if checked {
		say(apply.OK, "secrets", "1Password access verified by scheduled sync")
	}
}
