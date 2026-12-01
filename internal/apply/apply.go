// Package apply makes a machine match the checkout as it is: install steps, generated files,
// links, skill links, after-link steps, in that order.
package apply

import (
	"context"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"slices"
	"time"

	"github.com/Aquitano/aqt-rig/internal/config"
	"github.com/Aquitano/aqt-rig/internal/generated"
	"github.com/Aquitano/aqt-rig/internal/git"
	"github.com/Aquitano/aqt-rig/internal/links"
	"github.com/Aquitano/aqt-rig/internal/state"
	"github.com/Aquitano/aqt-rig/internal/steps"
	"github.com/Aquitano/aqt-rig/internal/values"
)

type Options struct {
	// DryRun prints the plan and writes nothing.
	DryRun bool
	// Unattended is a run nobody watches, such as sync's. It never asks, never replaces a real
	// file with a link, and holds back while a file it reads has uncommitted changes.
	Unattended bool
	// Overwrite names generated files, by output name or target, to replace with the template.
	Overwrite []string
}

// Level says how a printed line reads: as information, as done, as a warning or as a failure.
type Level int

const (
	Info Level = iota
	OK
	Warn
	Fail
)

// Printer prints one line of the report.
type Printer func(level Level, label, text string)

// Env is the machine apply works on. Home and Repo are explicit, so a test never touches the
// real ones.
type Env struct {
	Home    string
	Repo    string
	OS      config.OS
	Profile string
	Getenv  func(string) string
	Environ []string
	// Stdout and Stderr receive the output of install steps.
	Stdout io.Writer
	Stderr io.Writer
	// Prompter asks questions at a terminal. It is nil when there is none.
	Prompter values.Prompter
	Print    Printer
	Now      func() time.Time
}

// Report is how a run ended.
type Report struct {
	// Failed names the steps, files, links and skills that failed.
	Failed []string
	// HeldBack lists the uncommitted files that made an unattended run hold back.
	HeldBack []string
}

// ErrUnknownFile is an --overwrite name that matches no generated file.
var ErrUnknownFile = errors.New("no generated file has this name")

type run struct {
	ctx    context.Context
	env    Env
	opts   Options
	store  state.Store
	before state.State
	// head is the commit the checkout was on before the plan was read, which is what this run
	// applies even if the checkout moves while it runs.
	head   string
	report Report
	// made are the links aqt-rig made. They replace the saved records only once linked, so a run
	// that stops earlier keeps the records another run saved meanwhile.
	made   []state.Link
	linked bool
}

// Run applies the checkout to the machine. An error means the run stopped before it finished,
// or was interrupted, and is saved as the last apply's result; failures of single steps, files
// or links are in the report.
func Run(ctx context.Context, env Env, opts Options) (Report, error) {
	r := &run{ctx: ctx, env: env, opts: opts, store: state.Open(env.Home), head: git.Head(ctx, env.Repo)}
	var err error
	if r.before, err = r.store.Load(); err != nil {
		return Report{}, fmt.Errorf("read the state: %w", err)
	}
	err = r.run()
	if opts.DryRun || errors.Is(err, ErrUnknownFile) {
		return r.report, err
	}
	result := &state.ApplyResult{
		At: env.Now(), Unattended: opts.Unattended, Head: r.head,
		Failed: r.report.Failed, HeldBack: r.report.HeldBack,
	}
	if err != nil {
		result.Error = err.Error()
	}
	save := func(st *state.State) {
		st.Apply = result
		if r.linked {
			st.Links = r.made
		}
	}
	if saveErr := r.store.Update(save); saveErr != nil {
		return r.report, errors.Join(err, fmt.Errorf("save the state: %w", saveErr))
	}
	return r.report, err
}

func (r *run) run() error {
	env, opts, ctx := r.env, r.opts, r.ctx
	plan, err := config.Load(env.Repo, env.Profile, env.OS)
	held, heldErr := r.heldBack(plan, err)
	switch {
	case heldErr != nil:
		return heldErr
	case len(held) > 0:
		r.report.HeldBack = held
		r.print(Warn, "held", fmt.Sprintf("uncommitted changes in %s; skills only, the next run catches up", joined(held)))
		if err := r.interrupted(); err != nil {
			return err
		}
		r.skills()
		return r.interrupted()
	case err != nil:
		return err
	}
	overwrite, err := overwriteNames(plan, opts.Overwrite)
	if err != nil {
		return err
	}
	r.print(Info, "profile", fmt.Sprintf("%s on %s", plan.Profile, plan.OS))
	variables, err := r.variables(plan)
	if err != nil {
		return err
	}
	runner := steps.Runner{Home: env.Home, Repo: env.Repo, Getenv: env.Getenv, Environ: env.Environ, Stdout: env.Stdout, Stderr: env.Stderr}
	if opts.Unattended {
		runner.Limits = steps.Unattended
	}
	linkFailed := false
	phases := []func(){
		func() { r.steps(runner.Run(ctx, plan.Install, opts.DryRun)) },
		// Generated files, links and skill links share work, such as an app's file that moves into
		// out/ and gets its link back, so an interrupt waits until all three are done.
		func() {
			outcomes := r.generated(plan, variables, overwrite)
			var results []links.Result
			results, linkFailed = r.links(plan, outcomes)
			r.made, r.linked = links.Made(results, r.before.Links), true
			r.skills()
		},
		func() {
			if linkFailed {
				r.print(Warn, "after", "after-link steps skipped, linking failed")
			} else {
				r.steps(runner.Run(ctx, plan.AfterLink, opts.DryRun))
			}
		},
		r.ownSkills,
	}
	for _, phase := range phases {
		if err := r.interrupted(); err != nil {
			return err
		}
		phase()
	}
	return r.interrupted()
}

// interrupted is the error of a run whose context has ended, so the next phase does not start.
func (r *run) interrupted() error {
	if err := r.ctx.Err(); err != nil {
		return fmt.Errorf("interrupted: %w", err)
	}
	return nil
}

// heldBack decides whether an unattended run holds back: a file it reads, or the config file
// that did not load, has uncommitted changes.
func (r *run) heldBack(plan config.Plan, loadErr error) ([]string, error) {
	if !r.opts.Unattended {
		return nil, nil
	}
	uncommitted, err := git.Uncommitted(r.ctx, r.env.Repo)
	if err != nil {
		return nil, err
	}
	inputs := plan.Inputs
	var configErr *config.Error
	if errors.As(loadErr, &configErr) {
		if rel, err := filepath.Rel(r.env.Repo, configErr.Path); err == nil {
			inputs = append(inputs, filepath.ToSlash(rel))
		}
	}
	var held []string
	for _, input := range inputs {
		if uncommitted[input] && !slices.Contains(held, input) {
			held = append(held, input)
		}
	}
	return held, nil
}

func (r *run) variables(plan config.Plan) (map[string]string, error) {
	machine, err := values.Load(r.env.Repo)
	if err != nil {
		return nil, err
	}
	user := values.User(r.env.Getenv)
	variables := values.Variables(plan.OS, user, machine, plan.Vars)
	missing := generated.MissingValues(generated.Files(plan), variables)
	if len(missing) == 0 || r.opts.DryRun || r.opts.Unattended || r.env.Prompter == nil {
		return variables, nil
	}
	r.print(Info, "values", "this machine needs "+joined(missing))
	answers, err := values.Ask(r.ctx, r.env.Repo, missing, r.env.Prompter, r.env.Stdout)
	if err != nil {
		return nil, err
	}
	for name, value := range answers {
		machine[name] = value
	}
	return values.Variables(plan.OS, user, machine, plan.Vars), nil
}

func overwriteNames(plan config.Plan, names []string) (map[string]bool, error) {
	files := generated.Files(plan)
	chosen := map[string]bool{}
	for _, name := range names {
		i := slices.IndexFunc(files, func(f generated.File) bool { return f.Name == name || f.Target == name })
		if i < 0 {
			return nil, fmt.Errorf("--overwrite %s: %w", name, ErrUnknownFile)
		}
		chosen[files[i].Name] = true
	}
	return chosen, nil
}

func (r *run) print(level Level, label, text string) {
	r.env.Print(level, label, text)
}

func (r *run) fail(name string) {
	r.report.Failed = append(r.report.Failed, name)
}
