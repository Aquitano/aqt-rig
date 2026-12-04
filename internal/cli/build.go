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
	"github.com/Aquitano/aqt-rig/internal/hook"
	"github.com/Aquitano/aqt-rig/internal/rigts"
	"github.com/Aquitano/aqt-rig/internal/secrets"
	"github.com/Aquitano/aqt-rig/internal/validate"
)

func buildCommand(sys *System, g *globals) *cobra.Command {
	var check bool
	cmd := &cobra.Command{
		Use:   "build",
		Short: "Run rig.ts and write rig.lock.yaml and .rig/aqt-rig.ts",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			p := g.printer(sys)
			repo, _, err := g.repoPath(sys)
			if err != nil {
				return fail(ExitFailed, err)
			}
			rt := runtimeFor(cmd.Context(), sys, p)
			rig, _ := config.LoadRig(repo)
			if check && rig.Lock == config.LockLocal {
				return checkLocal(cmd.Context(), sys, rt, p, repo)
			}
			if check {
				return checkLock(cmd.Context(), rt, p, repo)
			}
			held, err := takeRunLock(sys)
			if err != nil {
				return fail(ExitFailed, err)
			}
			defer func() { _ = held.Release() }()
			prepareClone(cmd.Context(), p, repo)
			changed, err := rt.Build(cmd.Context(), repo)
			if err != nil {
				return fail(ExitFailed, err)
			}
			switch {
			case !changed:
				p.line(apply.OK, "built", rig.LockPath()+" is up to date")
			case rig.Lock == config.LockLocal:
				p.line(apply.OK, "built", rig.LockPath()+" from "+config.EntryFile)
			default:
				p.line(apply.OK, "built", rig.LockPath()+" from "+config.EntryFile+"; commit it with the TypeScript")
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

// checkLocal builds rig.ts in memory and reports what validate would find in the result, since a
// repo with lock: local commits no lock file to compare with.
func checkLocal(ctx context.Context, sys *System, rt rigts.Runtime, p printer, repo string) error {
	built, err := rt.Evaluate(ctx, repo)
	if err != nil {
		return fail(ExitFailed, err)
	}
	defer config.UseLock(repo, built)()
	report, err := validate.Run(ctx, secrets.Tools{Home: sys.Home, Repo: repo, Getenv: sys.Getenv, Environ: sys.Environ})
	if err != nil {
		return fail(ExitFailed, err)
	}
	if report.Unchecked != "" {
		newPrinter(sys.Stderr, false).line(apply.Warn, "values", report.Unchecked)
	}
	for _, problem := range report.Problems {
		fmt.Fprintln(sys.Stdout, problem)
	}
	if len(report.Problems) > 0 {
		return fail(ExitFailed, fmt.Errorf("what %s builds here has %d problems", config.EntryFile, len(report.Problems)))
	}
	p.line(apply.OK, "checked", config.EntryFile+" builds here without problems; lock: local commits no "+config.LockFile+" to compare with")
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
	p := g.printer(sys)
	repo, remembered, err := g.repoPath(sys)
	if err != nil {
		return machine{}, stop, err
	}
	if stop, err = rebuild(ctx, sys, p, repo, write); err != nil {
		return machine{}, stop, err
	}
	m, err = machineAt(sys.Home, repo, remembered)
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
		if _, err := rigts.WriteHelper(repo); err != nil {
			return stop, err
		}
	}
	status, err := config.CheckLock(repo)
	if err != nil || status.State == config.LockFresh || status.State == config.LockNewer {
		return stop, err
	}
	why := rig.LockPath() + " is " + string(status.State) + " (" + status.Why + ")"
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
	built := rig.LockPath() + " was " + string(status.State) + " (" + status.Why + "); built it again from " + config.EntryFile
	if rig.Lock == config.LockCommitted {
		built += ", commit it"
	}
	p.line(apply.Warn, "built", built)
	return stop, nil
}

// prepareClone sets up what a TypeScript repo's lock mode asks of the clone: the pre-push hook as
// rig.yaml says, and with lock: committed the merge driver for the owner's own merges, and no
// leftover .rig/rig.lock.yaml. Sync passes the driver to git itself, so a clone that cannot take
// it is only a warning.
func prepareClone(ctx context.Context, p printer, repo string) {
	rig, err := config.LoadRig(repo)
	if err != nil || rig.Config != config.TypeScript {
		return
	}
	ensureHook(ctx, p.line, repo, rig)
	if rig.Lock != config.LockCommitted {
		return
	}
	if removed, err := rigts.RemoveLocalLock(repo); err != nil {
		p.line(apply.Warn, "lock", err.Error())
	} else if removed {
		p.line(apply.Info, "lock", "removed "+config.LocalLockFile+", which nothing reads while rig.yaml says lock: committed")
	}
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
