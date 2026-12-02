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
	"github.com/Aquitano/aqt-rig/internal/secrets"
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
	// Saved is what the run saved as the last apply's result; nil when it saved none.
	Saved *state.ApplyResult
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

	plan      config.Plan
	variables map[string]string
	shared    secrets.Shared
	overwrite map[string]bool
	runner    steps.Runner
	// made are the links aqt-rig made, nil until the links phase ran. They replace the saved
	// records only then, so a run that stops earlier keeps the records another run saved
	// meanwhile.
	made       *[]state.Link
	linkFailed bool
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
		if r.made != nil {
			st.Links = *r.made
		}
	}
	if saveErr := r.store.Update(save); saveErr != nil {
		return r.report, errors.Join(err, fmt.Errorf("save the state: %w", saveErr))
	}
	r.report.Saved = result
	return r.report, err
}

func (r *run) run() error {
	phases, err := r.prepare()
	if err != nil {
		return err
	}
	for _, phase := range phases {
		if err := r.interrupted(); err != nil {
			return err
		}
		phase()
	}
	return r.interrupted()
}

// prepare reads the plan and returns the phases to run. An unattended run that holds back runs
// only the skill links.
func (r *run) prepare() ([]func(), error) {
	plan, loadErr := config.Load(r.env.Repo, r.env.Profile, r.env.OS)
	held, err := r.heldBack(plan, loadErr)
	switch {
	case err != nil:
		return nil, err
	case len(held) > 0:
		r.report.HeldBack = held
		r.print(Warn, "held", fmt.Sprintf("uncommitted changes in %s; skills only, the next run catches up", joined(held)))
		return []func(){r.skills}, nil
	case loadErr != nil:
		return nil, loadErr
	}
	r.plan = plan
	if r.overwrite, err = overwriteNames(plan, r.opts.Overwrite); err != nil {
		return nil, err
	}
	r.print(Info, "profile", fmt.Sprintf("%s on %s", plan.Profile, plan.OS))
	if r.variables, err = r.readVariables(); err != nil {
		return nil, err
	}
	r.runner = steps.Runner{Home: r.env.Home, Repo: r.env.Repo, Getenv: r.env.Getenv, Environ: r.env.Environ, Stdout: r.env.Stdout, Stderr: r.env.Stderr}
	if r.opts.Unattended {
		r.runner.Limits = steps.Unattended
	}
	return []func(){r.install, r.link, r.afterLink, r.ownSkills}, nil
}

func (r *run) install() {
	r.steps(r.runner.Run(r.ctx, r.plan.Install, r.opts.DryRun))
}

// link writes generated files, links and skill links as one phase: they share work, such as an
// app's file that moves into out/ and gets its link back, so an interrupt waits until all three
// are done.
func (r *run) link() {
	outcomes := r.generated()
	results := r.links(outcomes)
	made := links.Made(results, r.before.Links)
	r.made = &made
	r.skills()
}

func (r *run) afterLink() {
	if r.linkFailed {
		r.print(Warn, "after", "after-link steps skipped, linking failed")
		return
	}
	r.steps(r.runner.Run(r.ctx, r.plan.AfterLink, r.opts.DryRun))
}

// interrupted is the error of a run whose context has ended, so the next phase does not start.
func (r *run) interrupted() error {
	if err := r.ctx.Err(); err != nil {
		return fmt.Errorf("interrupted: %w", err)
	}
	return nil
}

// heldBack decides whether an unattended run holds back: a file it reads, the shared secrets
// included, or the config file that did not load, has uncommitted changes.
func (r *run) heldBack(plan config.Plan, loadErr error) ([]string, error) {
	if !r.opts.Unattended {
		return nil, nil
	}
	uncommitted, err := git.Uncommitted(r.ctx, r.env.Repo)
	if err != nil {
		return nil, err
	}
	inputs := slices.Concat(plan.Inputs, []string{secrets.File, secrets.Schema})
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

func (r *run) readVariables() (map[string]string, error) {
	machine, err := values.Load(r.env.Repo)
	if err != nil {
		return nil, err
	}
	tools := secrets.Tools{Home: r.env.Home, Repo: r.env.Repo, Getenv: r.env.Getenv, Environ: r.env.Environ}
	shared, err := tools.Read(r.ctx)
	if err != nil {
		return nil, err
	}
	if shared.Unread != nil {
		r.print(Warn, "secrets", shared.Unread.Error())
	}
	r.shared = shared
	user := values.User(r.env.Getenv)
	variables := values.Variables(r.plan.OS, user, shared.Values, machine, r.plan.Vars)
	// A shared name is never asked for: its value belongs in the encrypted file, not secrets.yaml.
	missing := slices.DeleteFunc(generated.MissingValues(generated.Files(r.plan), variables), func(name string) bool {
		return slices.Contains(shared.Names, name)
	})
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
	return values.Variables(r.plan.OS, user, shared.Values, machine, r.plan.Vars), nil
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
