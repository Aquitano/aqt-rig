package cli

import (
	"context"

	"github.com/Aquitano/aqt-rig/internal/apply"
	"github.com/Aquitano/aqt-rig/internal/config"
	"github.com/Aquitano/aqt-rig/internal/extensions"
	"github.com/Aquitano/aqt-rig/internal/report"
	"github.com/Aquitano/aqt-rig/internal/state"
	"github.com/Aquitano/aqt-rig/internal/status"
)

// afterRun follows every sync, apply and upgrade that is not a dry run and did not find its lock
// held: the report, then the extensions. What goes wrong is said in lines and changes no exit
// code. An aqt-rig that an extension started runs no extensions.
func (g *globals) afterRun(ctx context.Context, sys *System, event report.Event, source report.Source, say apply.Printer) {
	g.sendReport(ctx, sys, event, source, say)
	if sys.Getenv(extensions.EventVariable) == "" {
		// Like the report, extensions observe how an interrupted run ended; their own limit bounds them.
		g.runExtensions(context.WithoutCancel(ctx), sys, event, say)
	}
}

// runExtensions installs the extensions of the commit the checkout is on, when they are not
// installed yet, and runs what is installed with the status as status collects it, so they run
// whatever state the config and the working tree are in.
func (g *globals) runExtensions(ctx context.Context, sys *System, event report.Event, say apply.Printer) {
	failed := func(err error) { say(apply.Fail, "extension", err.Error()) }
	remembered, _ := config.LoadMachine(sys.Home)
	found, err := config.FindRepo(g.repo, sys.Getenv("AQT_RIG_REPO"), sys.Dir, remembered, sys.Home)
	if err != nil {
		failed(err)
		return
	}
	store := state.Open(sys.Home)
	if err := extensions.Install(ctx, store, found.Path); err != nil {
		failed(err)
	}
	env, err := statusEnv(sys, found.Path, rememberedFor(remembered, found.Path, sys.Home), false)
	if err != nil {
		failed(err)
		return
	}
	s, err := status.Collect(ctx, env)
	if err != nil {
		failed(err)
		return
	}
	body, err := statusJSON(s)
	if err != nil {
		failed(err)
		return
	}
	failures, err := extensions.Run(ctx, extensions.Env{
		Store: store, Home: sys.Home, Repo: found.Path, Getenv: sys.Getenv, Environ: sys.Environ,
		Stdout: sys.Stdout, Stderr: sys.Stderr, Event: event, Status: body, Now: sys.Now,
		Node: func(ctx context.Context, want config.Runtime) (string, error) {
			return runtimeFor(ctx, sys, g.printer(sys)).NodeBinary(ctx, want)
		},
	})
	for _, f := range failures {
		say(apply.Fail, "extension", f.Name+" failed: "+f.Error)
	}
	if err != nil {
		failed(err)
	}
}
