package cli

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/spf13/cobra"

	"github.com/Aquitano/aqt-rig/internal/apply"
	"github.com/Aquitano/aqt-rig/internal/jobs"
	"github.com/Aquitano/aqt-rig/internal/state"
	"github.com/Aquitano/aqt-rig/internal/status"
	"github.com/Aquitano/aqt-rig/internal/timer"
)

func jobsCommand(sys *System, g *globals) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "jobs",
		Short: "List this machine's jobs: how often each runs, how it last ran, and when it is due",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			p := g.printer(sys)
			env, err := g.jobsEnv(cmd.Context(), sys, p.line)
			if err != nil {
				return fail(ExitFailed, err)
			}
			plan, err := jobs.Load(env)
			if err != nil {
				return fail(ExitFailed, err)
			}
			st, err := state.Open(sys.Home).Load()
			if err != nil {
				return fail(ExitFailed, fmt.Errorf("read the state: %w", err))
			}
			list := status.JobsOf(plan, st.Jobs, env.Repo)
			g.result = list
			if len(list.Declared) == 0 {
				p.line(apply.Info, "jobs", "profile "+plan.Profile+" declares none")
			}
			for _, j := range list.Declared {
				level := apply.Info
				if j.Error != "" {
					level = apply.Fail
				}
				p.line(level, "job", describeJob(j, sys.Now()))
			}
			return nil
		},
	}
	cmd.AddCommand(jobsRunCommand(sys, g))
	return cmd
}

func jobsRunCommand(sys *System, g *globals) *cobra.Command {
	var scheduled bool
	cmd := &cobra.Command{
		Use:   "run [name...]",
		Short: "Run the named jobs now, one after another in the order rig.ts declares them",
		RunE: func(cmd *cobra.Command, names []string) error {
			switch {
			case scheduled && len(names) > 0:
				return errors.New("--scheduled runs every job that is due; give no names with it")
			case !scheduled && len(names) == 0:
				return errors.New("name the jobs to run; aqt-rig jobs lists them")
			}
			p := g.printer(sys)
			env, err := g.jobsEnv(cmd.Context(), sys, p.line)
			if err != nil {
				return fail(ExitFailed, err)
			}
			result, err := jobs.Run(cmd.Context(), env, jobs.Options{Names: names, Scheduled: scheduled})
			switch {
			case errors.Is(err, jobs.ErrBusy):
				p.line(apply.Info, "jobs", "another jobs run is in progress; this one stops")
				return nil
			case errors.Is(err, jobs.ErrUnknownJob):
				return err
			case err != nil:
				return fail(ExitFailed, err)
			case len(result.Failed) > 0:
				p.line(apply.Fail, "failed", joinNames(result.Failed))
				return fail(ExitFailed, errQuiet)
			case len(result.HeldBack) > 0:
			case len(result.Ran) == 0:
				p.line(apply.OK, "done", "no job was due")
			default:
				p.line(apply.OK, "done", joinNames(result.Ran))
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&scheduled, timer.ScheduledFlag, false, "run as the timer does: every job that is due, none while a config file is not what HEAD holds")
	_ = cmd.Flags().MarkHidden(timer.ScheduledFlag)
	return cmd
}

// jobsEnv is the machine the jobs run on, after running rig.ts, with the profile left for jobs to
// choose as sync's apply does.
func (g *globals) jobsEnv(ctx context.Context, sys *System, say apply.Printer) (jobs.Env, error) {
	m, remembered, err := g.repoAndOS(sys)
	if err != nil {
		return jobs.Env{}, err
	}
	if err := runRig(ctx, sys, m.repo, false); err != nil {
		return jobs.Env{}, err
	}
	return jobs.Env{
		Home: sys.Home, Repo: m.repo, OS: m.os, Machine: remembered, Getenv: sys.Getenv, Environ: sys.Environ,
		Stdout: sys.Stdout, Stderr: sys.Stderr, Print: say, Now: sys.Now,
	}, nil
}

func describeJob(j status.Job, now time.Time) string {
	at := func(t *time.Time) string { return t.Local().Format("2006-01-02 15:04") }
	text := j.Name + ", " + string(j.Every)
	switch {
	case j.LastStart == nil:
		return text + ", never ran here, due now"
	case j.Error != "":
		text += fmt.Sprintf(", last started %s and failed: %s", at(j.LastStart), j.Error)
	default:
		text += fmt.Sprintf(", last started %s and succeeded", at(j.LastStart))
	}
	return text + pick(j.Due(now), ", due now", ", due "+at(j.DueAt))
}
