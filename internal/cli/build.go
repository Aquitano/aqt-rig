package cli

import (
	"context"
	"errors"
	"os"
	"path/filepath"

	"github.com/spf13/cobra"

	"github.com/Aquitano/aqt-rig/internal/apply"
	"github.com/Aquitano/aqt-rig/internal/config"
	"github.com/Aquitano/aqt-rig/internal/hook"
	"github.com/Aquitano/aqt-rig/internal/rigts"
)

func buildCommand(sys *System, g *globals) *cobra.Command {
	return &cobra.Command{
		Use:   "build",
		Short: "Run rig.ts and write .rig/rig.lock.yaml and .rig/aqt-rig.ts",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			p := g.printer(sys)
			repo, _, err := g.repoPath(sys)
			if err != nil {
				return fail(ExitFailed, err)
			}
			held, err := takeRunLock(sys)
			if err != nil {
				return fail(ExitFailed, err)
			}
			defer func() { _ = held.Release() }()
			prepareClone(cmd.Context(), p, repo)
			changed, err := runtimeFor(cmd.Context(), sys).Build(cmd.Context(), repo)
			if err != nil {
				return fail(ExitFailed, err)
			}
			if changed {
				p.line(apply.OK, "built", config.LockFile+" from "+config.EntryFile)
			} else {
				p.line(apply.OK, "built", config.LockFile+" is up to date")
			}
			return nil
		},
	}
}

func runtimeFor(ctx context.Context, sys *System) rigts.Runtime {
	rt := rigts.Runtime{Home: sys.Home, Getenv: sys.Getenv, Environ: sys.Environ, Stderr: sys.Stderr}
	if sys.Terminal && sys.Prompter != nil {
		rt.Ask = func(question string) (bool, error) { return sys.Prompter.Confirm(ctx, question) }
	}
	return rt
}

// builtMachine is g.machine after building the lock file again when a TypeScript repo's is not
// fresh. With write false, as for a dry run or diff, the build stays in memory until stop is
// called.
func (g *globals) builtMachine(ctx context.Context, sys *System, write bool) (m machine, stop func(), err error) {
	stop = func() {}
	p := g.printer(sys)
	repo, remembered, err := g.repoPath(sys)
	if err != nil {
		return machine{}, stop, err
	}
	if stop, err = rebuild(ctx, sys, p, repo, write); err != nil {
		return machine{}, stop, err
	}
	m, err = machineAt(repo, remembered)
	return m, stop, err
}

func rebuild(ctx context.Context, sys *System, p printer, repo string, write bool) (stop func(), err error) {
	stop = func() {}
	rig, err := config.LoadRig(repo)
	if err != nil || rig.Config != config.TypeScript {
		return stop, nil //nolint:nilerr // The command that reads rig.yaml reports its problems.
	}
	if write {
		prepareClone(ctx, p, repo)
		if _, err := rigts.WriteHelper(ctx, repo); err != nil {
			return stop, err
		}
	}
	status, err := config.CheckLock(repo)
	if err != nil || status.State == config.LockFresh {
		return stop, err
	}
	why := config.LockFile + " is " + string(status.State) + " (" + status.Why + ")"
	rt := runtimeFor(ctx, sys)
	if !write {
		built, err := rt.Evaluate(ctx, repo)
		if err != nil {
			return stop, errors.Join(errors.New(why+" and could not be built"), err)
		}
		p.line(apply.Warn, "built", why+"; planned from "+config.EntryFile+" as it is, and the next apply or aqt-rig build writes it")
		return config.UseLock(repo, built), nil
	}
	if _, err := rt.Build(ctx, repo); err != nil {
		return stop, errors.Join(errors.New(why+" and could not be built again"), err)
	}
	p.line(apply.Warn, "built", config.LockFile+" was "+string(status.State)+" ("+status.Why+"); built it again from "+config.EntryFile)
	return stop, nil
}

// prepareClone makes the clone's pre-push hook match rig.yaml in a TypeScript repo.
func prepareClone(ctx context.Context, p printer, repo string) {
	rig, err := config.LoadRig(repo)
	if err != nil || rig.Config != config.TypeScript {
		return
	}
	ensureHook(ctx, p.line, repo, rig)
}

// ensureHook makes the clone's pre-push hook match rig.yaml and says what it did.
func ensureHook(ctx context.Context, say apply.Printer, repo string, rig config.Rig) {
	if !isGitRepo(repo) {
		return
	}
	result, err := hook.Ensure(ctx, repo, hook.Wanted(rig))
	switch {
	case err != nil:
		say(apply.Warn, "hook", err.Error())
	case result.NeedsOwner():
		say(apply.Warn, "hook", result.Message())
	case result.Message() != "":
		say(apply.Info, "hook", result.Message())
	}
}

func isGitRepo(repo string) bool {
	_, err := os.Stat(filepath.Join(repo, ".git"))
	return err == nil
}
