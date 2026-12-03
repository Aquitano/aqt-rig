package cli

import (
	"context"
	"errors"

	"github.com/spf13/cobra"

	"github.com/Aquitano/aqt-rig/internal/apply"
	"github.com/Aquitano/aqt-rig/internal/config"
	"github.com/Aquitano/aqt-rig/internal/rigts"
)

func buildCommand(sys *System, g *globals) *cobra.Command {
	return &cobra.Command{
		Use:   "build",
		Short: "Run rig.ts and write rig.lock.yaml and .rig/aqt-rig.ts",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			repo, _, err := g.repoPath(sys)
			if err != nil {
				return fail(ExitFailed, err)
			}
			p := g.printer(sys)
			changed, err := runtimeFor(cmd.Context(), sys, p).Build(cmd.Context(), repo)
			if err != nil {
				return fail(ExitFailed, err)
			}
			if changed {
				p.line(apply.OK, "built", config.LockFile+" from "+config.EntryFile+"; commit it with the TypeScript")
			} else {
				p.line(apply.OK, "built", config.LockFile+" is up to date")
			}
			return nil
		},
	}
}

func runtimeFor(ctx context.Context, sys *System, p printer) rigts.Runtime {
	rt := rigts.Runtime{Home: sys.Home, Getenv: sys.Getenv, Stderr: sys.Stderr, Starting: func(use string) {
		p.line(apply.Info, "build", "running "+config.EntryFile+" with "+use+" through mise exec, which installs it on first use")
	}}
	if sys.Terminal && sys.Prompter != nil {
		rt.Ask = func(question string) (bool, error) { return sys.Prompter.Confirm(ctx, question) }
	}
	return rt
}

// builtMachine is g.machine after building rig.lock.yaml again when a TypeScript repo's is not
// fresh. Only commands someone runs do that; sync and the timer never run rig.ts.
func (g *globals) builtMachine(ctx context.Context, sys *System) (machine, error) {
	repo, _, err := g.repoPath(sys)
	if err != nil {
		return machine{}, err
	}
	if err := rebuild(ctx, sys, g.printer(sys), repo); err != nil {
		return machine{}, err
	}
	return g.machine(sys)
}

func rebuild(ctx context.Context, sys *System, p printer, repo string) error {
	if rig, err := config.LoadRig(repo); err != nil || rig.Config != config.TypeScript {
		return nil //nolint:nilerr // The command that reads rig.yaml reports its problems.
	}
	status, err := config.CheckLock(repo)
	if err != nil || status.State == config.LockFresh {
		return err
	}
	if _, err := runtimeFor(ctx, sys, p).Build(ctx, repo); err != nil {
		return errors.Join(errors.New(config.LockFile+" is "+string(status.State)+" ("+status.Why+") and could not be built again"), err)
	}
	p.line(apply.Warn, "built", config.LockFile+" was "+string(status.State)+" ("+status.Why+"); built it again from "+config.EntryFile+", commit it")
	return nil
}
