// Package apply makes a machine match the checkout as it is: install steps, links, skill links,
// after-link steps, generated files, in that order.
package apply

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/Aquitano/aqt-rig/internal/config"
	"github.com/Aquitano/aqt-rig/internal/generated"
	"github.com/Aquitano/aqt-rig/internal/git"
	"github.com/Aquitano/aqt-rig/internal/links"
	"github.com/Aquitano/aqt-rig/internal/names"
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
	// ReplaceInTheWay replaces everything in the way without asking, as init does.
	ReplaceInTheWay bool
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
	Home string
	Repo string
	OS   config.OS
	// Profile is the profile to apply. When it is empty, apply chooses one from Machine.
	Profile string
	Machine config.Machine
	// ID is the id fleet.yaml gives the machine, which machines.yaml may assign a profile.
	ID      string
	Getenv  func(string) string
	Environ []string
	// Stdout and Stderr receive the output of install steps.
	Stdout io.Writer
	Stderr io.Writer
	// Prompter asks questions at a terminal. It is nil when there is none.
	Prompter values.Prompter
	Print    Printer
	Now      func() time.Time
	// BuildLock builds the lock file of a repo with lock: local without asking anything. An
	// unattended run calls it when that lock file is not fresh; nil means it cannot build.
	BuildLock func(ctx context.Context) error
}

// Report is how a run ended.
type Report struct {
	// Failed names the steps, files, links and skills that failed.
	Failed []string
	// HeldBack lists the uncommitted files that made an unattended run hold back.
	HeldBack []string
	// Waiting names the generated files that wait for values.
	Waiting []string
	// InTheWay lists the absolute paths of links and generated files left in the way.
	InTheWay []string
	// Stale is why an unattended run held back on a lock file that is not fresh: a committed one
	// that is stale, or a local one it could not build.
	Stale string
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
	values    values.Machine
	overwrite map[string]bool
	// replace are generated files' targets where someone agreed to replace what is in the way.
	replace map[string]links.Found
	runner  steps.Runner
	// made are the links aqt-rig made, nil until the links phase ran. They replace the saved
	// records only then, so a run that stops earlier keeps the records another run saved
	// meanwhile.
	made       *[]state.Link
	linkFailed bool
	// layout is where this run's skill links come from and go, nil until it planned them.
	layout *state.SkillLayout
}

// Run applies the checkout to the machine. An error means the run stopped before it finished,
// or was interrupted, and is saved as the last apply's result; failures of single steps, files
// or links are in the report.
func Run(ctx context.Context, env Env, opts Options) (Report, error) {
	r := &run{ctx: ctx, env: env, opts: opts, store: state.Open(env.Home), head: git.Head(ctx, env.Repo), replace: map[string]links.Found{}}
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
		Failed: r.report.Failed, HeldBack: r.report.HeldBack, Waiting: r.report.Waiting, InTheWay: r.report.InTheWay, Stale: r.report.Stale,
	}
	if err != nil {
		result.Error = err.Error()
	}
	save := func(st *state.State) {
		st.Apply = result
		if r.made != nil {
			st.Links = *r.made
		}
		if r.layout != nil {
			st.Skills = r.layout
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
		if err := phase(); err != nil {
			return err
		}
	}
	return r.interrupted()
}

// prepare reads the plan and returns the phases to run. An unattended run that holds back runs
// only the skill links.
func (r *run) prepare() ([]func() error, error) {
	if phases, held, err := r.buildLocalLock(); err != nil || held {
		return phases, err
	}
	var plan config.Plan
	var loadErr error
	if r.env.Profile == "" {
		// Sync leaves the profile to apply, which chooses it only after a local lock file is built.
		var choice config.Choice
		choice, loadErr = config.ChooseProfile(r.env.Machine, r.env.ID, r.env.Repo, r.env.OS)
		r.env.Profile = choice.Profile
	}
	if loadErr == nil {
		plan, loadErr = config.Load(r.env.Repo, r.env.Profile, r.env.OS)
	}
	held, err := r.heldBack(plan, loadErr)
	switch {
	case err != nil:
		return nil, err
	case len(held) > 0:
		r.report.HeldBack = held
		r.print(Warn, "held", fmt.Sprintf("uncommitted changes in %s; skills only, the next run catches up", names.List(held)))
		return []func() error{r.skillsOnly}, nil
	case loadErr != nil && r.opts.Unattended:
		if why := staleLock(r.ctx, r.env.Repo); why != "" {
			r.report.HeldBack, r.report.Stale = []string{config.LockFile}, why
			r.print(Warn, "held", why+"; skills only")
			return []func() error{r.skillsOnly}, nil
		}
		return nil, loadErr
	case loadErr != nil:
		return nil, loadErr
	}
	r.plan = plan
	if r.overwrite, err = overwriteNames(plan, r.opts.Overwrite); err != nil {
		return nil, err
	}
	r.print(Info, "profile", fmt.Sprintf("%s on %s", plan.Profile, plan.OS))
	r.runner = steps.Runner{Home: r.env.Home, Repo: r.env.Repo, Getenv: r.env.Getenv, Environ: r.env.Environ, Stdout: r.env.Stdout, Stderr: r.env.Stderr}
	if r.opts.Unattended {
		r.runner.Limits = steps.Unattended
	}
	return []func() error{r.install, r.link, r.afterLink, r.generate, r.ownSkills}, nil
}

func (r *run) install() error {
	r.steps(r.runner.Run(r.ctx, r.plan.Install, r.opts.DryRun))
	return nil
}

// link makes the config's links and the skill links as one phase, with one question for
// everything in their way. The records of links at generated files' targets carry over to the
// generate phase, which owns them. Skill links are never recorded.
func (r *run) link() error {
	recorded, carried := r.splitRecorded()
	skillPlan := r.skillPlan()
	wants := r.configWants()
	if skillPlan != nil {
		wants = append(wants, skillPlan.Wants(r.env.Home)...)
	}
	entries := r.planLinks(wants, true, recorded)
	generatedInTheWay := generated.InTheWayOf(generated.Env{Repo: r.env.Repo, Home: r.env.Home, Recorded: r.before.LinkPaths()}, generated.Files(r.plan))
	replace := r.replaceInTheWay(append(links.InTheWayOf(entries), generatedInTheWay...))
	if err := r.interrupted(); err != nil {
		return err
	}
	if replace {
		for _, e := range generatedInTheWay {
			r.replace[e.Path] = e.Found
		}
	}
	files, skillLinks := splitSkills(r.executeLinks(entries, replace), skillPlan)
	made := append(links.Made(files, recorded), carried...)
	r.made = &made
	r.reportLinks(files)
	r.reportSkills(skillPlan, skillLinks)
	return nil
}

func (r *run) afterLink() error {
	if r.linkFailed {
		r.print(Warn, "after", "after-link steps skipped, linking failed")
		return nil
	}
	r.steps(r.runner.Run(r.ctx, r.plan.AfterLink, r.opts.DryRun))
	return nil
}

// generate reads the values and writes the generated files to their targets. A recorded link
// a file replaced, such as one into the old out/ folder, leaves the records.
func (r *run) generate() error {
	if err := r.readValues(); err != nil {
		return err
	}
	if err := r.interrupted(); err != nil {
		return err
	}
	r.generated()
	targets := r.generatedPaths()
	made := slices.DeleteFunc(slices.Clone(*r.made), func(link state.Link) bool {
		_, isLink := links.Target(link.Path)
		return targets[filepath.Clean(link.Path)] && !isLink
	})
	r.made = &made
	return nil
}

// skillsOnly links skills and nothing else, and leaves the link records alone.
func (r *run) skillsOnly() error {
	skillPlan := r.skillPlan()
	if skillPlan == nil {
		return nil
	}
	_, skillLinks := splitSkills(r.executeLinks(r.planLinks(skillPlan.Wants(r.env.Home), false, nil), false), skillPlan)
	r.reportSkills(skillPlan, skillLinks)
	return nil
}

func (r *run) ownSkills() error {
	r.remindOwnSkills()
	return nil
}

// splitRecorded parts the recorded links into those at generated files' targets and the rest.
func (r *run) splitRecorded() (rest, generated []state.Link) {
	targets := r.generatedPaths()
	for _, link := range r.before.Links {
		if targets[filepath.Clean(link.Path)] {
			generated = append(generated, link)
		} else {
			rest = append(rest, link)
		}
	}
	return rest, generated
}

func (r *run) generatedPaths() map[string]bool {
	paths := map[string]bool{}
	for _, file := range generated.Files(r.plan) {
		paths[filepath.Clean(config.ExpandHome(file.Target, r.env.Home))] = true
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

// heldBack decides whether an unattended run holds back: a file it reads, the schema and the
// shared values included, or the config file that did not load, has uncommitted changes.
func (r *run) heldBack(plan config.Plan, loadErr error) ([]string, error) {
	if !r.opts.Unattended {
		return nil, nil
	}
	uncommitted, err := git.Uncommitted(r.ctx, r.env.Repo)
	if err != nil {
		return nil, err
	}
	inputs := slices.Concat(plan.Inputs, []string{secrets.File, secrets.Schema, config.MachinesFile}, config.LockInputs(r.env.Repo))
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

// readValues loads the values after the after-link steps, which may install Varlock and SOPS,
// and at a terminal asks for the missing ones and loads again.
func (r *run) readValues() error {
	tools := secrets.Tools{Home: r.env.Home, Repo: r.env.Repo, Getenv: r.env.Getenv, Environ: r.env.Environ}
	user := values.User(r.env.Getenv)
	loaded, err := values.Load(r.ctx, tools, r.plan, user)
	if err != nil {
		return err
	}
	missing := loaded.Missing(generated.Files(r.plan))
	if len(missing) > 0 && !r.opts.DryRun && !r.opts.Unattended && r.env.Prompter != nil {
		r.print(Info, "values", "this machine needs "+names.List(missing))
		if err := loaded.Ask(r.ctx, tools, missing, r.env.Prompter, r.env.Stdout); err != nil {
			return err
		}
		if loaded, err = values.Load(r.ctx, tools, r.plan, user); err != nil {
			return err
		}
	}
	for _, problem := range loaded.Problems {
		r.print(Warn, "values", problem)
	}
	r.values = loaded
	return nil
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

// buildLocalLock builds the lock file of a repo with lock: local when an unattended run finds it
// not fresh while rig.yaml, rig.ts and the files it lists are committed. When the build fails, the
// run holds back: it links skills from a stale lock file, and nothing from a missing or edited
// one, which says nothing about skills.
func (r *run) buildLocalLock() (phases []func() error, held bool, err error) {
	rig, err := config.LoadRig(r.env.Repo)
	if !r.opts.Unattended || err != nil || rig.Config != config.TypeScript || rig.Lock != config.LockLocal {
		return nil, false, nil //nolint:nilerr // The plan reports a rig.yaml that does not load.
	}
	status, err := config.CheckLock(r.env.Repo)
	if err != nil || status.State == config.LockNewer {
		return nil, false, nil //nolint:nilerr // As above, for a lock file that cannot be read.
	}
	notCommitted, err := git.Repo{Dir: r.env.Repo}.NotCommitted(r.ctx, slices.Concat([]string{"rig.yaml", config.EntryFile}, status.Files))
	if err != nil {
		return nil, false, err
	}
	if len(notCommitted) > 0 {
		return r.holdForInputs(status, notCommitted)
	}
	path := rig.LockPath()
	if status.State == config.LockFresh {
		return r.holdUnlessHead(path, status)
	}
	failure := "this run has no way to build it"
	if r.env.BuildLock != nil {
		r.print(Info, "build", fmt.Sprintf("%s is %s (%s); building it from %s", path, status.State, status.Why, config.EntryFile))
		if err = r.env.BuildLock(r.ctx); err == nil {
			r.print(OK, "built", path+" from "+config.EntryFile)
			built, err := config.CheckLock(r.env.Repo)
			if err != nil {
				return nil, false, err
			}
			return r.holdUnlessHead(path, built)
		}
		if r.ctx.Err() != nil {
			return nil, false, r.interrupted()
		}
		failure = strings.Join(strings.Fields(err.Error()), " ")
	}
	why := fmt.Sprintf("%s is %s and could not be built here: %s", path, status.State, failure)
	r.report.HeldBack, r.report.Stale = []string{path}, why
	if status.State != config.LockStale {
		r.print(Warn, "held", why+"; skills wait too, since the lock file says which agent gets which")
		return nil, true, nil
	}
	r.print(Warn, "held", why+"; skills only")
	return []func() error{r.skillsOnly}, true, nil
}

// holdUnlessHead holds an unattended run back unless the local lock file was built from exactly
// the files of the commit the run started on: each byte string it records equals that commit's
// blob for the path, and rig.yaml, which the run reads again, equals the commit's. Git's status
// cannot decide this, since a file marked assume-unchanged or one that is ignored does not show
// in it, and a checkout that moved during the build is held back as well.
func (r *run) holdUnlessHead(lockPath string, lock config.LockStatus) (phases []func() error, held bool, err error) {
	data, err := os.ReadFile(filepath.Join(r.env.Repo, filepath.FromSlash(lockPath)))
	if err != nil {
		return nil, false, err
	}
	inputs := config.LockInputsOf(data)
	head := map[string][]byte{}
	if r.head != "" {
		if head, err = (git.Repo{Dir: r.env.Repo}).ReadFilesAt(r.ctx, r.head, append(slices.Clone(inputs), "rig.yaml")); err != nil {
			return nil, false, err
		}
	}
	differ := config.LockDiffers(data, head)
	rigYAML, err := os.ReadFile(filepath.Join(r.env.Repo, "rig.yaml"))
	if err != nil || !config.SameText(rigYAML, head["rig.yaml"]) {
		differ = append(differ, "rig.yaml")
	}
	return r.holdForInputs(lock, differ)
}

// holdForInputs holds an unattended run back on the inputs of a local lock file that are not
// HEAD's, since only what is committed may build and apply. Skills still link from a lock file
// that says which agent gets which.
func (r *run) holdForInputs(lock config.LockStatus, differ []string) (phases []func() error, held bool, err error) {
	if len(differ) == 0 {
		return nil, false, nil
	}
	r.report.HeldBack = differ
	if lock.State != config.LockFresh && lock.State != config.LockStale {
		r.print(Warn, "held", fmt.Sprintf("uncommitted changes in %s; skills wait too, since the lock file says which agent gets which", names.List(differ)))
		return nil, true, nil
	}
	r.print(Warn, "held", fmt.Sprintf("uncommitted changes in %s; skills only, the next run catches up", names.List(differ)))
	return []func() error{r.skillsOnly}, true, nil
}

// staleLock says why a committed rig.lock.yaml is stale, which happens after a merge that kept
// one side's lock file, or is "" when it is not stale. An unattended run never builds it.
func staleLock(ctx context.Context, repo string) string {
	if rig, err := config.LoadRig(repo); err != nil || rig.Lock != config.LockCommitted {
		return ""
	}
	status, err := config.CheckLock(repo)
	if err != nil || status.State != config.LockStale {
		return ""
	}
	after := ""
	if git.IsMerge(ctx, repo) {
		after = " after a merge"
	}
	return fmt.Sprintf("%s is stale%s (%s); run aqt-rig apply at a terminal, then commit it", config.LockFile, after, status.Why)
}
