// Package jobs runs the jobs a profile declares: one after another in the order rig.ts declared
// them, each within its limit, when it is due or when a person names it, and saves how each ended.
package jobs

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/Aquitano/aqt-rig/internal/apply"
	"github.com/Aquitano/aqt-rig/internal/config"
	"github.com/Aquitano/aqt-rig/internal/lock"
	"github.com/Aquitano/aqt-rig/internal/names"
	"github.com/Aquitano/aqt-rig/internal/secrets"
	"github.com/Aquitano/aqt-rig/internal/state"
	"github.com/Aquitano/aqt-rig/internal/status"
	"github.com/Aquitano/aqt-rig/internal/steps"
	"github.com/Aquitano/aqt-rig/internal/values"
)

// Env is the machine the jobs run on.
type Env struct {
	Home string
	Repo string
	OS   config.OS
	// Profile is the profile whose jobs run. When it is empty, Run chooses one from Machine.
	Profile string
	Machine config.Machine
	Getenv  func(string) string
	Environ []string
	// Stdout and Stderr receive the output of the jobs.
	Stdout io.Writer
	Stderr io.Writer
	Print  apply.Printer
	Now    func() time.Time
}

type Options struct {
	// Names are the jobs to run now, due or not. Without names, every job that is due runs.
	Names []string
	// Scheduled is the timer's run, which runs no job while a config file is not what HEAD holds.
	Scheduled bool
}

// Result names the jobs that ran and those of them that failed, and the config files that held a
// scheduled run back.
type Result struct {
	Ran      []string
	Failed   []string
	HeldBack []string
}

var (
	// ErrBusy is another jobs run holding the lock.
	ErrBusy = lock.ErrHeld
	// ErrUnknownJob is a name the profile declares no job for.
	ErrUnknownJob = errors.New("no job is called so")
)

// Load is the plan whose jobs run: of env.Profile, else of the profile env.Machine chooses.
func Load(env Env) (config.Plan, error) {
	profile := env.Profile
	if profile == "" {
		choice, err := config.ChooseProfile(env.Machine, env.Repo, env.OS)
		if err != nil {
			return config.Plan{}, err
		}
		profile = choice.Profile
	}
	return config.Load(env.Repo, profile, env.OS)
}

// Run runs the jobs opts asks for. Its error is a run that ran no job: the lock is held, the plan
// does not load, or the state cannot be saved. A job that fails is in the result.
func Run(ctx context.Context, env Env, opts Options) (Result, error) {
	store := state.Open(env.Home)
	held, err := lock.Take(filepath.Join(store.Dir(), "jobs.lock"))
	if err != nil {
		return Result{}, err
	}
	defer func() { _ = held.Release() }()
	plan, loadErr := Load(env)
	if opts.Scheduled {
		departed, err := apply.HeldBack(ctx, env.Repo, plan, loadErr)
		if err != nil {
			return Result{}, err
		}
		if len(departed) > 0 {
			files, why := make([]string, len(departed)), make([]string, len(departed))
			for i, d := range departed {
				files[i], why[i] = d.File, fmt.Sprintf("%s %s", d.File, d.How)
			}
			env.Print(apply.Warn, "held", strings.Join(why, ", ")+"; no job runs, the next run catches up")
			return Result{HeldBack: files}, saveJobs(store, func(j *state.Jobs) { j.Error, j.HeldBack = "", files })
		}
	}
	if loadErr != nil {
		return Result{}, errors.Join(loadErr, saveJobs(store, func(j *state.Jobs) { j.Error, j.HeldBack = loadErr.Error(), nil }))
	}
	st, err := store.Load()
	if err != nil {
		return Result{}, fmt.Errorf("read the state: %w", err)
	}
	chosen, err := choose(plan, status.JobsOf(plan, st.Jobs, env.Repo), opts, env.Now())
	if err != nil {
		return Result{}, err
	}
	declared := plan.Of(config.JobCall)
	if err := saveJobs(store, func(j *state.Jobs) {
		j.Error, j.HeldBack = "", nil
		maps.DeleteFunc(j.Runs, func(name string, _ state.JobRun) bool {
			return !slices.ContainsFunc(declared, func(c config.Call) bool { return c.Name == name })
		})
	}); err != nil {
		return Result{}, err
	}
	r := runner{ctx: ctx, env: env, store: store}
	if r.known, err = known(ctx, env, plan.OS, chosen); err != nil {
		return Result{}, err
	}
	for _, c := range chosen {
		if ctx.Err() != nil {
			break
		}
		if err := r.job(c); err != nil {
			return r.result, err
		}
	}
	return r.result, nil
}

// choose picks the jobs to run, in declared order: the named ones, or every one that is due.
func choose(plan config.Plan, jobs status.Jobs, opts Options, now time.Time) ([]config.Call, error) {
	declared := plan.Of(config.JobCall)
	var unknown []string
	for _, name := range opts.Names {
		if !slices.ContainsFunc(declared, func(c config.Call) bool { return c.Name == name }) {
			unknown = append(unknown, name)
		}
	}
	if len(unknown) > 0 {
		var all []string
		for _, c := range declared {
			all = append(all, c.Name)
		}
		return nil, fmt.Errorf("%w: %s; profile %s declares %s", ErrUnknownJob, strings.Join(unknown, ", "), plan.Profile, names.List(all))
	}
	var chosen []config.Call
	for i, c := range declared {
		if slices.Contains(opts.Names, c.Name) || len(opts.Names) == 0 && jobs.Declared[i].Due(now) {
			chosen = append(chosen, c)
		}
	}
	return chosen, nil
}

// known loads the values the chosen jobs read, in their conditions or their env, and nothing when
// they read none.
func known(ctx context.Context, env Env, os config.OS, chosen []config.Call) (config.Known, error) {
	facts := values.Facts(env.Home, values.User(env.Getenv), os)
	only := config.Plan{Calls: chosen}
	if len(values.Names(only)) == 0 {
		return config.Known{Facts: facts}, nil
	}
	tools := secrets.Tools{Home: env.Home, Repo: env.Repo, Getenv: env.Getenv, Environ: env.Environ}
	loaded, err := values.Load(ctx, tools, only, facts)
	if err != nil {
		return config.Known{}, err
	}
	for _, problem := range loaded.Problems {
		env.Print(apply.Warn, "values", problem)
	}
	return loaded.Known(), nil
}

type runner struct {
	ctx    context.Context
	env    Env
	store  state.Store
	known  config.Known
	result Result
}

// job runs one job unless its m.when does not hold or it waits for a value, and saves its start
// before it runs, so a run cut off counts as started and as failed.
func (r *runner) job(c config.Call) error {
	decision, failed, named := r.known.Decide(c.When)
	switch decision {
	case config.DoesNotHold:
		r.env.Print(apply.Info, "job", fmt.Sprintf("%s: skipped, since %s does not hold here", c.Name, failed))
		return nil
	case config.Undecided:
		r.env.Print(apply.Warn, "job", fmt.Sprintf("%s: waits for %s, which m.when needs", c.Name, names.List(named)))
		return nil
	case config.Exposes, config.Holds:
	}
	env := map[string]string{}
	var missing, exposed []string
	for _, name := range slices.Sorted(maps.Keys(c.Env)) {
		resolved := r.known.Resolve(c.Env[name])
		missing = append(missing, resolved.Missing...)
		exposed = append(exposed, resolved.Exposed...)
		env[name] = resolved.Plain()
	}
	if decision == config.Exposes {
		exposed = append(exposed, named...)
	}
	switch {
	case len(exposed) > 0:
		return r.finish(c.Name, r.env.Now(), fmt.Errorf("%s is sensitive; a job reads only public values", names.List(exposed)))
	case len(missing) > 0:
		r.env.Print(apply.Warn, "job", fmt.Sprintf("%s: waits for %s", c.Name, names.List(missing)))
		return nil
	}
	start := r.env.Now()
	if err := saveJobs(r.store, func(j *state.Jobs) { j.Runs[c.Name] = state.JobRun{Start: start, Error: state.JobUnfinished} }); err != nil {
		return err
	}
	command := steps.Runner{
		Home: r.env.Home, Repo: r.env.Repo, Getenv: r.env.Getenv, Environ: r.env.Environ, Stdout: r.env.Stdout, Stderr: r.env.Stderr,
		Limits: steps.Limits{Step: c.Limit},
	}
	_, _, err := command.Command(r.ctx, steps.Action{Kind: c.Run.Kind, Arg: c.Run.Arg, Env: env})
	return r.finish(c.Name, start, err)
}

// finish saves how a job that started at start ended, and prints it.
func (r *runner) finish(name string, start time.Time, failure error) error {
	end := r.env.Now()
	run := state.JobRun{Start: start, End: end}
	r.result.Ran = append(r.result.Ran, name)
	took := end.Sub(start).Round(time.Second)
	if failure != nil {
		run.Error = failure.Error()
		r.result.Failed = append(r.result.Failed, name)
		r.env.Print(apply.Fail, "job", fmt.Sprintf("%s: failed after %s: %s", name, took, run.Error))
	} else {
		r.env.Print(apply.OK, "job", fmt.Sprintf("%s: done in %s", name, took))
	}
	return saveJobs(r.store, func(j *state.Jobs) { j.Runs[name] = run })
}

// saveJobs changes the saved jobs under the state lock.
func saveJobs(store state.Store, change func(*state.Jobs)) error {
	err := store.Update(func(st *state.State) {
		if st.Jobs == nil {
			st.Jobs = &state.Jobs{}
		}
		if st.Jobs.Runs == nil {
			st.Jobs.Runs = map[string]state.JobRun{}
		}
		change(st.Jobs)
	})
	if err != nil {
		return fmt.Errorf("save the state: %w", err)
	}
	return nil
}
