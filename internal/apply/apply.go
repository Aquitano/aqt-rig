// Package apply makes a machine match the checkout as it is: the calls of the profile in the
// order rig.ts made them, then the skill links.
package apply

import (
	"context"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/Aquitano/aqt-rig/internal/config"
	"github.com/Aquitano/aqt-rig/internal/engine"
	"github.com/Aquitano/aqt-rig/internal/generated"
	"github.com/Aquitano/aqt-rig/internal/git"
	"github.com/Aquitano/aqt-rig/internal/links"
	"github.com/Aquitano/aqt-rig/internal/lock"
	"github.com/Aquitano/aqt-rig/internal/secrets"
	"github.com/Aquitano/aqt-rig/internal/skills"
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
	// ReplaceInTheWay replaces everything in the way without asking, as init --replace-in-the-way
	// does.
	ReplaceInTheWay bool
	// Overwrite names generated files, by output name or target, that take the profile's version.
	Overwrite []string
	// SettingsOnly writes only the files written key by key, JSON and TOML, so a key an app
	// changed is put back, and saves no apply result: sync's run when there is nothing else to
	// apply.
	SettingsOnly bool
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

// HeldByPin says whether the pin holds a run back, and prints why and how to install the pinned
// release, or the warning a dev build gets.
func HeldByPin(say Printer, check config.PinCheck) bool {
	switch check.Verdict {
	case config.PinMismatch, config.PinTooOld:
		say(Fail, "pin", check.Held())
		if install := check.Want.Install(); install != "" {
			say(Info, "", install)
		}
		return true
	case config.PinDev:
		say(Warn, "pin", check.DevWarning())
	case config.Unpinned, config.PinMatches, config.PinSatisfied:
	}
	return false
}

// Env is the machine apply works on. Home and Repo are explicit, so a test never touches the
// real ones.
type Env struct {
	Home string
	Repo string
	OS   config.OS
	// Profile is the profile to apply. When it is empty, apply chooses one from Machine.
	Profile string
	Machine config.Machine
	Getenv  func(string) string
	Environ []string
	// Stdout and Stderr receive the output of install steps.
	Stdout io.Writer
	Stderr io.Writer
	// Prompter asks questions at a terminal. It is nil when there is none.
	Prompter values.Prompter
	Print    Printer
	Now      func() time.Time
	// Build runs the repo's rig.ts, so that what it gives is the plan this process reads. An
	// unattended run calls it first, since the checkout may have moved since the process began;
	// nil leaves the plan as it is.
	Build func(ctx context.Context)
	// NotChosen is set for a repo the user did not choose: Varlock and git do not run, and no
	// step check that runs a command of the repo.
	NotChosen bool
}

// Report is how a run ended.
type Report struct {
	// Failed names the steps, files, links and skills that failed.
	Failed []string
	// HeldBack lists the inputs, not what HEAD holds, that made an unattended run hold back.
	HeldBack []string
	// Waiting names the generated files that wait for values.
	Waiting []string
	// Kept names the generated files that keep values of their own: leaves or an edit of an app
	// that differ from what the profile wants.
	Kept []string
	// InTheWay lists the absolute paths of links and generated files left in the way.
	InTheWay []string
	// AppChanged are the keys sync() wraps whose value an app changed, which sync shares.
	AppChanged []generated.AppChanged
	// Saved is what the run saved as the last apply's result; nil when it saved none.
	Saved *state.ApplyResult
	// Settings is how a settings-only run ended, a dry run included, which it does not save.
	Settings *state.ApplyResult
	// Profile is the profile the run applied, once it chose one.
	Profile string
	// Items are what the run decided for each target, in the order it decided them.
	Items []Item
	// Incomplete names the parts of the run that were not evaluated, so Items do not say all.
	Incomplete []Gap
}

// ErrUnknownFile is a file named to --overwrite or to diff that matches no generated file.
var ErrUnknownFile = errors.New("no generated file is at this path; name the file by its target, as ~/.gitconfig, or by its absolute path with no .. in it")

// ErrKindChanged is the error of a settings-only run that found a JSON or TOML target still
// holding a record of another kind, which only a full apply settles.
var ErrKindChanged = errors.New("a JSON or TOML target holds a record of another kind")

type run struct {
	ctx        context.Context
	env        Env
	opts       Options
	store      state.Store
	skillsLock *lock.Lock
	before     state.State
	// head is the commit the checkout was on before the plan was read, which is what this run
	// applies even if the checkout moves while it runs.
	head    string
	report  Report
	changes state.Changes

	plan config.Plan
	// values are read once, before the first call, when a call reads one; facts need no Varlock.
	// known is what the calls resolve with, and verdicts how each call's conditions came out
	// then, by its place in the plan.
	values    values.Machine
	facts     map[config.Fact]string
	known     config.Known
	verdicts  []verdict
	overwrite map[string]bool
	// replace are generated files' targets where someone agreed to replace what is in the way.
	replace map[string]links.Entry
	// agreed are the values of files in the way that someone agreed to replace.
	agreed []generated.Question
	// replaceLinks are the paths of links the one question named where someone agreed to replace
	// what is in the way. A yes covers no other path.
	replaceLinks map[string]bool
	runner       steps.Runner
	// recorded are the saved link records apply may change.
	recorded []state.Link
	// settled are the targets whose file of the kind they had before was decided before the
	// calls, and unsettled those whose record of that kind could not be settled.
	settled, unsettled map[string]bool
	afterRelease       map[string]generated.Restoration
	// entries are the planned links by path, and linkResults what became of the links so far.
	entries     map[string]links.Entry
	linkResults []links.Result
	// skillsAsked is what was in the way of skill links when the one question was asked, which a
	// yes covers.
	skillsAsked map[string]links.Entry
	inPlace     int
	// planned says the calls phase started, so the link records it leaves replace the saved ones.
	planned bool
	// installed are the steps whose undo apply may run, as this run leaves them.
	installed []state.InstalledStep
	// undoWaiting names the released steps whose undo an unattended run left for apply run by hand:
	// the last run's, until this run decides the undos again.
	undoWaiting []string
	// unchanged are the hashes of unchanged() checks whose steps succeeded in this run, and an
	// empty one for a step whose undo succeeded, whose hash goes.
	unchanged map[string]string
	// skillRecords are the skill links aqt-rig made, as this run leaves them, and skillsPlanned
	// says the skills phase decided them, so they replace the saved ones.
	skillRecords  []state.Link
	skillsPlanned bool
}

// reached runs at each point of a run where a link's record is saved or its real file moved, where
// a run may be cut off; tests end the run there.
var reached = func(engine.Point) {}

// Run applies the checkout to the machine. An error means the run stopped before it finished,
// or was interrupted, and is saved as the last apply's result; failures of single steps, files
// or links are in the report.
func Run(ctx context.Context, env Env, opts Options) (Report, error) {
	started := env.Now()
	// A checkout whose real path is unknown is saved as none, so no status shows the changes.
	checkout, _ := links.Real(env.Repo)
	r := &run{
		ctx: ctx, env: env, opts: opts, store: state.Open(env.Home), replace: map[string]links.Entry{},
		unchanged: map[string]string{}, facts: values.Facts(env.Home, values.User(env.Getenv), env.OS),
	}
	if !env.NotChosen {
		r.head = git.Head(ctx, env.Repo)
	}
	if opts.DryRun {
		r.afterRelease = map[string]generated.Restoration{}
	}
	var err error
	if err := r.lockSkills(); err != nil {
		return Report{Incomplete: []Gap{GapStopped}}, err
	}
	defer r.releaseSkills()
	if r.before, err = r.store.Load(); err != nil {
		return Report{Incomplete: []Gap{GapStopped}}, fmt.Errorf("read the state: %w", err)
	}
	if r.before.Apply != nil {
		r.undoWaiting = r.before.Apply.UndoWaiting
	}
	err = r.run()
	if err != nil {
		r.gap(GapStopped)
	}
	if opts.DryRun && !opts.SettingsOnly || errors.Is(err, ErrUnknownFile) {
		return r.report, err
	}
	result := &state.ApplyResult{
		StartedAt: started, At: env.Now(), Unattended: opts.Unattended, Head: r.head, Repo: checkout, Changes: r.changes,
		Failed: r.report.Failed, HeldBack: r.report.HeldBack, Waiting: r.report.Waiting, InTheWay: r.report.InTheWay, UndoWaiting: r.undoWaiting,
	}
	if err != nil {
		result.Error = err.Error()
	}
	if opts.SettingsOnly {
		result.UndoWaiting = nil
		r.report.Settings = result
		return r.report, err
	}
	save := func(st *state.State) {
		st.SaveApply(result)
		if r.planned {
			st.Links = records(r.linkResults, r.recorded)
			r.putSteps(st)
		}
		if r.skillsPlanned {
			r.saveSkillRecords(st)
		}
	}
	if saveErr := r.store.Update(save); saveErr != nil {
		return r.report, errors.Join(err, fmt.Errorf("save the state: %w", saveErr))
	}
	reached(engine.Based)
	r.report.Saved = result
	return r.report, err
}

func (r *run) lockSkills() error {
	if r.opts.DryRun {
		return nil
	}
	var err error
	r.skillsLock, err = lock.Take(r.store.SkillsLock())
	return err
}

func (r *run) releaseSkills() {
	if r.skillsLock != nil {
		_ = r.skillsLock.Release()
	}
}

// A step can run skill install --global. Keep the run lock and let the child
// take the skills lock until it has finished both folders.
func (r *run) runStep(step func()) error {
	if r.skillsLock == nil {
		step()
		return nil
	}
	if err := r.skillsLock.Release(); err != nil {
		return fmt.Errorf("release the skills lock: %w", err)
	}
	step()
	var err error
	r.skillsLock, err = lock.Wait(r.store.SkillsLock())
	return err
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
		if err := phase(); err != nil {
			return err
		}
	}
	return r.interrupted()
}

// prepare reads the plan and returns the phases to run. An unattended run that holds back runs
// only the skill links.
func (r *run) prepare() ([]func() error, error) {
	if r.opts.Unattended && r.env.Build != nil {
		r.env.Build(r.ctx)
		if err := r.interrupted(); err != nil {
			return nil, err
		}
	}
	var plan config.Plan
	var loadErr error
	var choice config.Choice
	if r.env.Profile == "" {
		// Sync leaves the profile to apply, which chooses it only after rig.ts ran.
		choice, loadErr = config.ChooseProfile(r.env.Machine, r.env.Repo, r.env.OS)
		r.env.Profile = choice.Profile
	}
	r.report.Profile = r.env.Profile
	if loadErr == nil {
		plan, loadErr = config.Load(r.env.Repo, r.env.Profile, r.env.OS)
	}
	held, err := r.heldBack(plan, choice.Read, loadErr)
	switch {
	case err != nil:
		return nil, err
	case len(held) > 0:
		return r.holdBack(held), nil
	case loadErr != nil:
		return nil, loadErr
	}
	r.plan = plan
	if r.opts.SettingsOnly {
		// Only these calls, so values are read only when one of these files uses one.
		r.plan.Calls = slices.DeleteFunc(slices.Clone(plan.Calls), func(c config.Call) bool {
			_, keyWise := c.Format.KeyWise()
			return c.Kind != config.FileCall || !keyWise
		})
		if r.kindChanged() {
			return nil, ErrKindChanged
		}
		return []func() error{r.settings}, nil
	}
	if r.overwrite, err = overwriteNames(plan, r.opts.Overwrite, r.env.Home); err != nil {
		return nil, err
	}
	r.print(Info, "profile", fmt.Sprintf("%s on %s", plan.Profile, plan.OS))
	r.runner = steps.Runner{Home: r.env.Home, Repo: r.env.Repo, Getenv: r.env.Getenv, Environ: r.env.Environ, Stdout: r.env.Stdout, Stderr: r.env.Stderr, NotChosen: r.env.NotChosen}
	if r.opts.Unattended {
		r.runner.Limits = steps.Unattended
	}
	return []func() error{r.callsPhase, r.skillLinks, r.ownSkills}, nil
}

// holdBack reports the inputs that hold an unattended run back and returns what it still runs:
// the skill links, or nothing in a settings-only run.
func (r *run) holdBack(held []git.Departed) []func() error {
	why := make([]string, len(held))
	for i, d := range held {
		r.report.HeldBack = append(r.report.HeldBack, d.File)
		why[i] = fmt.Sprintf("%s %s", d.File, d.How)
		if d.IgnoredBy != nil {
			why[i] += " and ignored by " + d.IgnoredBy.String()
		}
	}
	r.gap(GapHeldBack)
	if r.opts.SettingsOnly {
		r.print(Warn, "held", strings.Join(why, ", ")+"; settings unchanged until each file matches HEAD")
		return nil
	}
	r.print(Warn, "held", strings.Join(why, ", ")+"; skills only until each file matches HEAD")
	return []func() error{r.skillsOnly}
}

func (r *run) callsPhase() error {
	r.planned = !r.opts.DryRun
	return r.calls()
}

// skillLinks links the skills after the calls, since a step may install a command a skill
// requires, and removes the recorded ones the plan no longer wants. A yes covers only what was in
// the way when the one question was asked.
func (r *run) skillLinks() error {
	plan := r.loadSkills()
	if plan == nil {
		return nil
	}
	recorded, held := r.heldSkillRecords(*plan)
	var asked, others []links.Entry
	for _, e := range r.planLinks(links.Input{Want: plan.Wants(r.env.Home), Recorded: recorded, Skills: true}) {
		if found, ok := r.skillsAsked[e.Path]; ok && found.Found == e.Found && r.replaceLinks[e.Path] {
			asked = append(asked, e.AskedAs(found))
		} else {
			others = append(others, e)
		}
	}
	asked, others = r.claimSkillLinks(asked, others)
	results := slices.Concat(r.executeLinks(asked, true), r.executeLinks(others, false))
	if !r.opts.DryRun {
		reached(engine.Written)
		r.skillRecords, r.skillsPlanned = append(records(results, recorded), held...), true
		if err := r.store.Update(r.saveSkillRecords); err != nil {
			r.print(Warn, "skills", "the records of the skill links wait for the end of the run: "+err.Error())
		}
	}
	r.reportSkills(*plan, results)
	return nil
}

// saveSkillRecords saves the skill records this run decided, which replace the layout of a release
// before 0.8.
func (r *run) saveSkillRecords(st *state.State) {
	st.SkillLinks, st.Skills = r.skillRecords, nil
}

// skillsOnly makes the skill links the last apply recorded and nothing else, removes none, and
// leaves every record alone.
func (r *run) skillsOnly() error {
	plan := skills.Held(skills.Records(r.before, r.env.Home), r.env.Home, r.env.Repo)
	r.reportSkills(plan, r.executeLinks(r.planLinks(links.Input{Want: plan.Wants(r.env.Home), Skills: true}), false))
	return nil
}

// settings writes the files of a settings-only run, each as the calls phase writes it.
func (r *run) settings() error {
	if err := r.readValues(); err != nil {
		return err
	}
	files := generated.Files(r.plan)
	for _, file := range files {
		if err := r.interrupted(); err != nil {
			return err
		}
		r.fileCall(file.Parts[0], files)
	}
	return nil
}

func (r *run) ownSkills() error {
	r.remindOwnSkills()
	return nil
}

// kindChanged says whether a target of the plan holds a recorded link, or records of a file of
// another format.
func (r *run) kindChanged() bool {
	targets := r.generatedPaths()
	located := map[string]bool{}
	for path := range targets {
		located[links.Located(path)] = true
	}
	if slices.ContainsFunc(r.before.Links, func(l state.Link) bool { return located[links.Located(l.Path)] }) {
		return true
	}
	released, _ := generated.Released(r.generatedEnv(), generated.Files(r.plan))
	return slices.ContainsFunc(released, func(f generated.File) bool {
		return targets[filepath.Clean(config.ExpandHome(f.Target, r.env.Home))]
	})
}

func (r *run) generatedPaths() map[string]bool {
	paths := map[string]bool{}
	for _, c := range r.plan.Of(config.FileCall) {
		paths[filepath.Clean(config.ExpandHome(c.Target, r.env.Home))] = true
	}
	return paths
}

// interrupted is the error of a run whose context has ended, so the next phase does not start.
func (r *run) interrupted() error {
	if err := r.ctx.Err(); err != nil {
		return fmt.Errorf("interrupted: %w", err)
	}
	return nil
}

// heldBack decides whether an unattended run holds back: a file it reads, the schema included, or
// the config file that did not load, is not what HEAD holds at its path, on disk or when the plan was
// read from it. machines is that of machines.yaml. It returns each such file once with how it departs.
func (r *run) heldBack(plan config.Plan, machines map[string][]byte, loadErr error) ([]git.Departed, error) {
	if !r.opts.Unattended {
		return nil, nil
	}
	inputs := slices.Concat(plan.Inputs, []string{secrets.Schema, config.MachinesFile})
	var configErr *config.Error
	if errors.As(loadErr, &configErr) {
		inputs = append(inputs, configErr.Path)
	}
	departed, err := git.Repo{Dir: r.env.Repo}.Departures(r.ctx, inputs, machines, plan.Read, plan.Imports)
	if err != nil {
		return nil, err
	}
	var held []git.Departed
	for _, d := range departed {
		if !slices.ContainsFunc(held, func(h git.Departed) bool { return h.File == d.File }) {
			held = append(held, d)
		}
	}
	return held, nil
}

func overwriteNames(plan config.Plan, names []string, home string) (map[string]bool, error) {
	files := generated.Files(plan)
	chosen := map[string]bool{}
	for _, name := range names {
		file, ok := generated.Find(files, name, home)
		if !ok {
			return nil, fmt.Errorf("--overwrite %s: %w", name, ErrUnknownFile)
		}
		chosen[file.Target] = true
	}
	return chosen, nil
}

func (r *run) print(level Level, label, text string) {
	r.env.Print(level, label, text)
}

func (r *run) fail(name string) {
	r.report.Failed = append(r.report.Failed, name)
}
