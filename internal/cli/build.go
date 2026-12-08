package cli

import (
	"context"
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

// builtMachine is g.machine after running rig.ts, and with write also making the hook match
// rig.yaml and writing .rig/aqt-rig.ts.
func (g *globals) builtMachine(ctx context.Context, sys *System, write bool) (machine, error) {
	repo, remembered, err := g.repoPath(sys)
	if err != nil {
		return machine{}, err
	}
	if write {
		prepareClone(ctx, g.printer(sys), repo)
	}
	if _, err := runRig(ctx, sys, repo, write); err != nil {
		return machine{}, err
	}
	return machineAt(repo, remembered)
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
