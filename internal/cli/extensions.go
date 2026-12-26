package cli

import (
	"context"
	"errors"

	"github.com/Aquitano/aqt-rig/internal/apply"
	"github.com/Aquitano/aqt-rig/internal/command"
	"github.com/Aquitano/aqt-rig/internal/config"
	"github.com/Aquitano/aqt-rig/internal/extensions"
	"github.com/Aquitano/aqt-rig/internal/lock"
	"github.com/Aquitano/aqt-rig/internal/report"
	"github.com/Aquitano/aqt-rig/internal/secrets"
	"github.com/Aquitano/aqt-rig/internal/state"
	"github.com/Aquitano/aqt-rig/internal/status"
)

// afterRun follows every sync, apply and upgrade that is not a dry run and did not find its lock
// held: the extensions, once for each of events, then one report for the first, so the report
// says how the extensions went. A sync that also upgraded is the events sync and upgrade. What
// goes wrong is said in lines and changes no exit code. An aqt-rig that an extension started runs
// no extensions.
func (g *globals) afterRun(ctx context.Context, sys *System, events []report.Event, source report.Source, say apply.Printer) {
	if sys.Getenv(extensions.EventVariable) == "" {
		running := ctx
		if !sys.Terminal {
			// Like the report, unattended extensions observe how an interrupted run ended, and their
			// own limit bounds them. At a terminal an interrupt stops them, so Ctrl-C never waits
			// out their limit.
			running = context.WithoutCancel(ctx)
		}
		if held := g.runExtensions(running, sys, events, say); held != nil {
			// Held until the report is sent, so no other run's extensions land in it.
			defer func() { _ = held.Release() }()
		}
	}
	g.sendReport(ctx, sys, events[0], source, say)
}

// runExtensions installs and runs the extensions of the remembered checkout under the extensions
// lock, and returns the lock still held, or nil when it ran none. A command on another repo
// neither installs nor runs any, since this machine has one install, and machine.yaml can turn
// them off. While another run installs or runs extensions, this one skips them.
func (g *globals) runExtensions(ctx context.Context, sys *System, events []report.Event, say apply.Printer) *lock.Lock {
	remembered, err := config.LoadMachine(sys.Home)
	if err != nil {
		return nil
	}
	repo, ok := g.reportedCheckout(sys, remembered)
	if !ok || remembered.ExtensionsOff {
		return nil
	}
	store := state.Open(sys.Home)
	held, err := store.LockToWrite(extensions.LockFile(store))
	switch {
	case errors.Is(err, state.ErrRollbackHold):
		say(apply.Info, "extension", "none run while a rollback holds this machine")
		return nil
	case errors.Is(err, lock.ErrHeld):
		say(apply.Info, "extension", "another aqt-rig run is running the extensions; this run skips them")
		return nil
	case err != nil:
		say(apply.Fail, "extension", err.Error())
		return nil
	}
	g.installAndRun(ctx, sys, store, repo, remembered, events, say)
	return held
}

// installAndRun installs the extensions of the commit repo is on, when they are not installed
// yet, and runs what is installed with the status as status collects it, so they run whatever
// state the working tree is in. It runs none that the commit cannot vouch for. With none installed it
// collects no status.
func (g *globals) installAndRun(ctx context.Context, sys *System, store state.Store, repo string, remembered config.Machine, events []report.Event, say apply.Printer) {
	failed := func(err error) { say(apply.Fail, "extension", err.Error()) }
	st, err := store.Load()
	if err != nil {
		failed(err)
		return
	}
	rig, _ := config.LoadRig(repo)
	if status.HeldBack(st.Sync, repo, rig, sys.Version) {
		say(apply.Info, "extension", "none run until this machine runs the release the repo pins")
		return
	}
	if err := extensions.Install(ctx, store, repo); err != nil {
		failed(err)
		if notRemoved := (extensions.NotRemovedError{}); !errors.As(err, &notRemoved) {
			if st.Extensions != nil {
				say(apply.Info, "extension", "none run until the extensions of the commit are installed")
			}
			return
		}
	}
	switch st, err = store.Load(); {
	case err != nil:
		failed(err)
		return
	case st.Extensions == nil:
		return
	}
	env, err := statusEnv(ctx, sys, repo, remembered)
	if err != nil {
		failed(err)
		return
	}
	collecting, cancel := context.WithTimeout(ctx, report.CollectTimeout)
	s, err := status.Collect(collecting, env)
	cancel()
	if err != nil {
		failed(err)
		return
	}
	body, err := statusJSON(s)
	if err != nil {
		failed(err)
		return
	}
	run := extensionEnv(sys, store, repo)
	run.Stdout, run.Stderr, run.Events, run.Status, run.Now = sys.Stdout, sys.Stderr, events, body, sys.Now
	failures, err := extensions.Run(ctx, run)
	for _, f := range failures {
		say(apply.Fail, "extension", f.Name+" failed after "+string(f.Event)+": "+f.Error)
	}
	if err != nil {
		failed(err)
	}
}

// extensionEnv is where extensions find node, which init's check for one shares.
func extensionEnv(sys *System, store state.Store, repo string) extensions.Env {
	env := extensions.Env{Store: store, Home: sys.Home, Repo: repo, Path: command.ToolPath(sys.Home, sys.Getenv), Getenv: sys.Getenv, Environ: sys.Environ}
	if _, ok := sys.Downloads[secrets.Node]; ok {
		env.OwnNode = secretTools(sys, repo).Own(secrets.Node)
	}
	return env
}
