package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/Aquitano/aqt-rig/internal/apply"
	"github.com/Aquitano/aqt-rig/internal/config"
	"github.com/Aquitano/aqt-rig/internal/hook"
	"github.com/Aquitano/aqt-rig/internal/rigts"
)

func runtimeFor(sys *System) rigts.Runtime {
	return rigts.Runtime{Home: sys.Home, Getenv: sys.Getenv, Environ: sys.Environ, Stderr: sys.Stderr}
}

// builtMachine is the machine found works on after running rig.ts, and with write also installing
// the pre-push hook and writing .rig/aqt-rig.ts, unless the repo does not declare the profile the
// machine should use. Write only a repo chosenRepo gave; one the user did not choose is read
// without its programs. With pinned it first refuses, as holdForPin does, before it builds or
// writes anything.
func (g *globals) builtMachine(ctx context.Context, sys *System, found config.Repo, remembered config.Machine, write, pinned bool) (machine, error) {
	repo := found.Path
	p := g.printer(sys)
	if pinned {
		if err := holdForPin(p, repo, sys.Version); err != nil {
			return machine{}, err
		}
	}
	if _, err := runRig(ctx, sys, repo, false); err != nil {
		return machine{}, err
	}
	m, err := machineAt(repo, remembered)
	m.notChosen = !found.Chosen()
	if !write || errors.Is(err, config.ErrUnknownProfile) {
		return m, err
	}
	prepareClone(ctx, p, repo)
	if _, rigErr := config.LoadRig(repo); rigErr != nil {
		return m, err
	}
	_, helperErr := runtimeFor(sys).RefreshHelper(ctx, repo)
	switch {
	case ctx.Err() != nil:
		return machine{}, fmt.Errorf("interrupted: %w", ctx.Err())
	case err == nil && helperErr != nil:
		return machine{}, helperErr
	}
	return m, err
}

var errPinned = fmt.Errorf("incompatible release: %w", errQuiet)

func holdForPin(p printer, repo, version string) error {
	rig, _ := config.LoadRig(repo)
	if apply.HeldByPin(p.line, config.CheckPin(rig.Pin, version)) {
		return fail(ExitAttention, errPinned)
	}
	return nil
}

// runRig runs rig.ts, so that what it gives, a plan or why it does not build, is what this
// process reads, and with write also writes .rig/aqt-rig.ts. A rig.yaml that does not load is
// left to the command that reads it.
func runRig(ctx context.Context, sys *System, repo string, write bool) (config.Built, error) {
	if _, err := config.LoadRig(repo); err != nil {
		return config.Built{}, nil //nolint:nilerr // The command that reads rig.yaml reports its problems.
	}
	rt := runtimeFor(sys)
	run := rt.Evaluate
	if write {
		run = rt.Build
	}
	built, err := run(ctx, repo)
	if ctx.Err() != nil {
		return config.Built{}, fmt.Errorf("interrupted: %w", ctx.Err())
	}
	built.Err = err
	config.UsePlan(repo, built)
	return built, nil
}

// prepareClone installs the clone's pre-push hook and says what it did.
func prepareClone(ctx context.Context, p printer, repo string) {
	if !isGitRepo(repo) {
		return
	}
	result, err := hook.Ensure(ctx, repo)
	switch {
	case err != nil:
		p.line(apply.Warn, "hook", err.Error())
	case result.NeedsOwner():
		p.line(apply.Warn, "hook", result.Message())
	case result.Message() != "":
		p.line(apply.Info, "hook", result.Message())
	}
}

func isGitRepo(repo string) bool {
	_, err := os.Stat(filepath.Join(repo, ".git"))
	return err == nil
}
