package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/spf13/cobra"

	"github.com/Aquitano/aqt-rig/internal/apply"
	"github.com/Aquitano/aqt-rig/internal/config"
	"github.com/Aquitano/aqt-rig/internal/hook"
	"github.com/Aquitano/aqt-rig/internal/rigts"
	"github.com/Aquitano/aqt-rig/internal/validate"
)

func buildCommand(sys *System, g *globals) *cobra.Command {
	return &cobra.Command{
		Use:   "build",
		Short: "Run rig.ts, write .rig/rig.lock.yaml and .rig/aqt-rig.ts, and report the problems validate finds without tools",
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
			changed, err := runtimeFor(sys).Build(cmd.Context(), repo)
			if err != nil {
				return fail(ExitFailed, err)
			}
			if changed {
				p.line(apply.OK, "built", config.LockFile+" from "+config.EntryFile)
			} else {
				p.line(apply.OK, "built", config.LockFile+" is up to date")
			}
			problems := validate.Check(repo)
			for _, problem := range problems {
				fmt.Fprintln(sys.Stdout, problem)
			}
			if len(problems) > 0 {
				return fail(ExitFailed, errQuiet)
			}
			return nil
		},
	}
}

func runtimeFor(sys *System) rigts.Runtime {
	return rigts.Runtime{Home: sys.Home, Stderr: sys.Stderr}
}

// builtMachine is g.machine after building the lock file again when it is not fresh. With
// write false, as for a dry run or diff, the build stays in memory until stop is called.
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
	if _, err := config.LoadRig(repo); err != nil {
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
	rt := runtimeFor(sys)
	if !write {
		built, err := rt.Evaluate(ctx, repo)
		if err != nil {
			return stop, unbuiltError{why: why, err: err}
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

// unbuiltError is a lock file that is not fresh, from a rig.ts that does not build.
type unbuiltError struct {
	why string
	err error
}

func (e unbuiltError) Error() string { return e.why + " and could not be built\n" + e.err.Error() }
func (e unbuiltError) Unwrap() error { return e.err }

// prepareClone makes the clone's pre-push hook match rig.yaml.
func prepareClone(ctx context.Context, p printer, repo string) {
	rig, err := config.LoadRig(repo)
	if err != nil {
		return
	}
	ensureHook(ctx, p.line, repo, rig)
}

// ensureHook makes the clone's pre-push hook match rig.yaml and says what it did.
func ensureHook(ctx context.Context, say apply.Printer, repo string, rig config.Rig) {
	if !isGitRepo(repo) {
		return
	}
	result, err := hook.Ensure(ctx, repo, rig.Hooks.PrePush)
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
