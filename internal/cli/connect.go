package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/spf13/cobra"

	"github.com/Aquitano/aqt-rig/internal/apply"
	"github.com/Aquitano/aqt-rig/internal/secrets"
)

type varlockInstall string

const (
	varlockAsk   varlockInstall = "ask"
	varlockAuto  varlockInstall = "auto"
	varlockNever varlockInstall = "never"
)

func secretTools(sys *System, repo string) secrets.Tools {
	return secrets.Tools{Home: sys.Home, Repo: repo, Getenv: sys.Getenv, Environ: sys.Environ}
}

func prepareSecrets(ctx context.Context, sys *System, p printer, repo string, policy varlockInstall) (bool, error) {
	provider, managed, err := secrets.LoadOnePassword(repo)
	if err != nil {
		return false, err
	}
	if managed {
		p.line(apply.Info, "secrets", "this repo uses 1Password")
	}
	tools := secretTools(sys, repo)
	available, err := installVarlock(ctx, sys, p, tools, policy, managed)
	if err != nil {
		return managed, err
	}
	if managed {
		if available {
			return true, offerOnePassword(ctx, sys, p, tools, provider)
		}
		p.line(apply.Warn, "secrets", "1Password values may wait; run aqt-rig secret connect when ready")
	}
	return managed, nil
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

func installVarlock(ctx context.Context, sys *System, p printer, tools secrets.Tools, policy varlockInstall, pinned bool) (bool, error) {
	if !tools.HasSchema() {
		return false, nil
	}
	if tools.HasVarlock(ctx, pinned) {
		return true, nil
	}
	install := false
	switch policy {
	case varlockAuto:
		install = true
	case varlockAsk:
		if sys.Terminal && sys.Prompter != nil {
			yes, err := sys.Prompter.Confirm(ctx, "Install Varlock with mise ("+secrets.VarlockTool+")? [y/N] ")
			if err != nil {
				return false, err
			}
			install = yes
		}
	case varlockNever:
	}
	if !install {
		p.line(apply.Warn, "values", "Varlock is unavailable; rerun init with --install-varlock=auto or run mise install "+secrets.VarlockTool)
		return false, nil
	}
	if sys.Runner == nil {
		return false, errNoRunner
	}
	limited, cancel := context.WithTimeout(ctx, 3*time.Minute)
	defer cancel()
	if _, err := sys.Runner(sys.Home)(limited, "mise", "install", secrets.VarlockTool); err != nil {
		return false, fmt.Errorf("install Varlock with mise: %w", err)
	}
	p.line(apply.OK, "values", "installed "+secrets.VarlockTool)
	return true, nil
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
			available, err := installVarlock(cmd.Context(), sys, p, tools, varlockAsk, true)
			if err != nil {
				return fail(ExitFailed, err)
			}
			if !available {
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
