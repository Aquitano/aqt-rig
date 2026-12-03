package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"

	"github.com/Aquitano/aqt-rig/internal/apply"
	"github.com/Aquitano/aqt-rig/internal/config"
	"github.com/Aquitano/aqt-rig/internal/git"
	"github.com/Aquitano/aqt-rig/internal/rigts"
)

func buildCommand(sys *System, g *globals) *cobra.Command {
	var check bool
	cmd := &cobra.Command{
		Use:   "build",
		Short: "Run rig.ts and write rig.lock.yaml and .rig/aqt-rig.ts",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			repo, _, err := g.repoPath(sys)
			if err != nil {
				return fail(ExitFailed, err)
			}
			p := g.printer(sys)
			rt := runtimeFor(cmd.Context(), sys, p)
			if check {
				return checkLock(cmd.Context(), rt, p, repo)
			}
			held, err := takeRunLock(sys)
			if err != nil {
				return fail(ExitFailed, err)
			}
			defer func() { _ = held.Release() }()
			if rig, err := config.LoadRig(repo); err == nil && rig.Config == config.TypeScript {
				ensureDriver(cmd.Context(), p, repo)
			}
			changed, err := rt.Build(cmd.Context(), repo)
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
	cmd.Flags().BoolVar(&check, "check", false, "build in memory and fail when the result differs from rig.lock.yaml, as on another machine; write nothing")
	return cmd
}

// checkLock builds rig.ts in memory and compares the result with the committed lock file, so a
// config repo's CI on another OS finds a lock file that depends on the machine that built it.
func checkLock(ctx context.Context, rt rigts.Runtime, p printer, repo string) error {
	built, err := rt.Evaluate(ctx, repo)
	if err != nil {
		return fail(ExitFailed, err)
	}
	committed, err := os.ReadFile(filepath.Join(repo, config.LockFile))
	if err != nil {
		return fail(ExitFailed, err)
	}
	if differs := differingLine(committed, built); differs != "" {
		return fail(ExitFailed, fmt.Errorf("%s is not what %s builds here; first difference: %s", config.LockFile, config.EntryFile, differs))
	}
	p.line(apply.OK, "checked", config.LockFile+" is what "+config.EntryFile+" builds here")
	return nil
}

// differingLine names the first line where two lock files differ, with CRLF read as LF.
func differingLine(committed, built []byte) string {
	a := strings.Split(strings.ReplaceAll(string(committed), "\r\n", "\n"), "\n")
	b := strings.Split(string(built), "\n")
	for i := range max(len(a), len(b)) {
		var left, right string
		if i < len(a) {
			left = a[i]
		}
		if i < len(b) {
			right = b[i]
		}
		if left != right {
			return fmt.Sprintf("line %d is %q, the build gives %q", i+1, left, right)
		}
	}
	return ""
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
// fresh. With write false, as for a dry run or diff, the build stays in memory until stop is
// called. Only commands someone runs build; sync and the timer never run rig.ts.
func (g *globals) builtMachine(ctx context.Context, sys *System, write bool) (m machine, stop func(), err error) {
	stop = func() {}
	repo, _, err := g.repoPath(sys)
	if err != nil {
		return machine{}, stop, err
	}
	if stop, err = rebuild(ctx, sys, g.printer(sys), repo, write); err != nil {
		return machine{}, stop, err
	}
	m, err = g.machine(sys)
	return m, stop, err
}

func rebuild(ctx context.Context, sys *System, p printer, repo string, write bool) (stop func(), err error) {
	stop = func() {}
	if rig, err := config.LoadRig(repo); err != nil || rig.Config != config.TypeScript {
		return stop, nil //nolint:nilerr // The command that reads rig.yaml reports its problems.
	}
	if write {
		ensureDriver(ctx, p, repo)
		if _, err := rigts.WriteHelper(repo); err != nil {
			return stop, err
		}
	}
	status, err := config.CheckLock(repo)
	if err != nil || status.State == config.LockFresh || status.State == config.LockNewer {
		return stop, err
	}
	why := config.LockFile + " is " + string(status.State) + " (" + status.Why + ")"
	rt := runtimeFor(ctx, sys, p)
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
	p.line(apply.Warn, "built", config.LockFile+" was "+string(status.State)+" ("+status.Why+"); built it again from "+config.EntryFile+", commit it")
	return stop, nil
}

// ensureDriver makes sure a TypeScript repo's clone has the merge driver for rig.lock.yaml, for
// the owner's own merges. Sync passes the driver to git itself, so a clone that cannot take it
// is only a warning.
func ensureDriver(ctx context.Context, p printer, repo string) {
	if !isGitRepo(repo) {
		return
	}
	wrote, err := git.EnsureLockDriver(ctx, repo)
	switch {
	case err != nil:
		p.line(apply.Warn, "git", err.Error())
	case wrote:
		p.line(apply.Info, "git", "merges keep this side of "+config.LockFile+", which aqt-rig build writes again")
	}
}

func isGitRepo(repo string) bool {
	_, err := os.Stat(filepath.Join(repo, ".git"))
	return err == nil
}
