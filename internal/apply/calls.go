package apply

import (
	"cmp"
	"errors"
	"fmt"
	"maps"
	"path/filepath"
	"slices"

	"github.com/Aquitano/aqt-rig/internal/config"
	"github.com/Aquitano/aqt-rig/internal/engine"
	"github.com/Aquitano/aqt-rig/internal/generated"
	"github.com/Aquitano/aqt-rig/internal/links"
	"github.com/Aquitano/aqt-rig/internal/names"
	"github.com/Aquitano/aqt-rig/internal/secrets"
	"github.com/Aquitano/aqt-rig/internal/skills"
	"github.com/Aquitano/aqt-rig/internal/state"
	"github.com/Aquitano/aqt-rig/internal/steps"
	"github.com/Aquitano/aqt-rig/internal/values"
)

// verdict is how the conditions of a call came out when the run started: the condition that does
// not hold, or the names that leave one undecided or that one exposes.
type verdict struct {
	decision config.Decision
	failed   config.Condition
	named    []string
}

// calls applies the calls of the plan in order: the values are read and every condition decided
// first, then what is in the way of the calls that hold is asked about once, before the first
// change, and each link, file and step is made at its place. Skill links follow.
func (r *run) calls() error {
	r.recorded = r.linksInHome(KindLink, r.before.Links)
	r.skillRecords = r.linksInHome(KindSkill, skills.Records(r.before, r.env.Home))
	r.installed = slices.Clone(r.before.Installed)
	if err := r.readValues(); err != nil {
		return errors.Join(err, r.prepareWorker())
	}
	r.decideConditions()
	if err := r.prepareWorker(); err != nil {
		return err
	}
	if err := r.undoReleased(); err != nil {
		return err
	}
	files := generated.Files(r.plan)
	if err := r.settleKindChanges(files); err != nil {
		return err
	}
	wants, held := r.linkWants()
	entries := r.planLinks(links.Input{Want: wants, Recorded: r.linkRecords(held)})
	skillEntries := r.planLinks(links.Input{Want: r.skillWants(), Recorded: r.skillRecords, Skills: true})
	if err := r.askInTheWay(slices.Concat(entries, skillEntries), files); err != nil {
		return err
	}
	r.skillsAsked = map[string]links.Entry{}
	for _, e := range skillEntries {
		if e.Action == links.InTheWay {
			r.skillsAsked[e.Path] = e
		}
	}
	r.entries = map[string]links.Entry{}
	for _, e := range entries {
		if e.Action == links.RemoveStale || e.Action == links.Forget || e.Action == links.MoveBack {
			r.link(e)
		} else {
			r.entries[e.Path] = e
		}
	}
	if err := r.runCalls(files); err != nil {
		return err
	}
	if err := r.releasedFiles(files); err != nil {
		return err
	}
	r.reportLinkCount()
	return nil
}

// linksInHome are the recorded links whose path and moved-aside copy lie in the home folder. Any
// other record was made for another home, such as the one this home was copied from, and is
// forgotten without looking at what is there.
func (r *run) linksInHome(kind ItemKind, recorded []state.Link) []state.Link {
	return slices.DeleteFunc(slices.Clone(recorded), func(l state.Link) bool {
		if links.InHome(l.Path, r.env.Home) && (l.MovedTo == "" || links.InHome(l.MovedTo, r.env.Home)) {
			return false
		}
		r.item(Item{Kind: kind, Target: l.Path, Path: l.Path, Action: ActionForget, Reason: ReasonOutsideHome})
		r.print(Info, "link", l.Path+": "+would(r.opts.DryRun, "recorded outside this home folder, so aqt-rig would forget it and change nothing there", "recorded outside this home folder, so aqt-rig forgets it and changes nothing there"))
		return true
	})
}

// decideConditions decides the conditions of every call once, before the first change.
func (r *run) decideConditions() {
	r.verdicts = make([]verdict, len(r.plan.Calls))
	for i, c := range r.plan.Calls {
		decision, failed, named := r.known.Decide(c.When)
		r.verdicts[i] = verdict{decision: decision, failed: failed, named: named}
	}
}

// settleKindChanges settles what a target holds of a kind it no longer has, before the one
// question and before anything of the new kind is made there: a link where a file is declared
// now, and a file where a link or a file of another format is declared now. A target whose old
// record is not settled gets nothing of the new kind in this run.
func (r *run) settleKindChanges(files []generated.File) error {
	r.unsettled, r.settled = map[string]bool{}, map[string]bool{}
	fileTargets := r.generatedPaths()
	r.settleLinks(fileTargets)
	// releasedFiles reports a record file that cannot be read, after the calls.
	released, _ := generated.Released(r.generatedEnv(), files)
	linkTargets := map[string]bool{}
	for _, c := range r.plan.Of(config.LinkCall) {
		linkTargets[filepath.Clean(config.ExpandHome(c.Target, r.env.Home))] = true
	}
	for _, file := range released {
		path := filepath.Clean(config.ExpandHome(file.Target, r.env.Home))
		if !fileTargets[path] && !linkTargets[path] {
			continue
		}
		if err := r.interrupted(); err != nil {
			return err
		}
		r.settled[path] = true
		if r.generated(file) || !r.opts.DryRun && r.keepsRecordsOf(file) {
			r.unsettled[path] = true
		}
	}
	return nil
}

func (r *run) settleLinks(fileTargets map[string]bool) {
	var old []state.Link
	for _, l := range r.recorded {
		if fileTargets[filepath.Clean(l.Path)] {
			old = append(old, l)
		}
	}
	for _, e := range r.planLinks(links.Input{Recorded: old}) {
		r.link(e)
		if !slices.ContainsFunc(r.linkResults, func(result links.Result) bool { return result.Path == e.Path && !result.Failed() }) {
			r.unsettled[e.Path] = true
		} else if r.opts.DryRun && (e.Action == links.RemoveStale || e.Action == links.MoveBack) {
			r.afterRelease[e.Path] = generated.Restoration{Copy: e.Restore}
		}
	}
}

// keepsRecordsOf says whether the records of file are still there after it was given back.
func (r *run) keepsRecordsOf(file generated.File) bool {
	stored, ok, err := r.store.Records(file.Target)
	return err != nil || ok && stored.Format == string(file.Format) && len(stored.Records) > 0
}

// linkRecords are the recorded links apply plans: not those at a file's target, which
// settleKindChanges settled, nor those at a held link target, which stay as they are.
func (r *run) linkRecords(held map[string]bool) []state.Link {
	fileTargets := r.generatedPaths()
	return slices.DeleteFunc(slices.Clone(r.recorded), func(l state.Link) bool {
		return fileTargets[filepath.Clean(l.Path)] || held[filepath.Clean(l.Path)]
	})
}

// refuseUnsettled prints a call at a target whose record of another kind is not settled, and
// says whether it is one.
func (r *run) refuseUnsettled(c config.Call, label string) bool {
	if !r.unsettled[filepath.Clean(config.ExpandHome(c.Target, r.env.Home))] {
		return false
	}
	r.fail(c.Target)
	r.callItem(c, ActionFail, ReasonKindUnsettled, nil)
	r.print(Fail, label, c.Target+": what aqt-rig made here before as another kind could not be given back, so nothing is made here in this run")
	return true
}

// linkWants are the links whose conditions hold, and held the targets of those that wait or
// expose a value, whose recorded links stay. A link whose condition does not hold is neither, so
// a link apply made for it is removed, as for a link the profile no longer declares.
func (r *run) linkWants() (wants []links.Want, held map[string]bool) {
	held = map[string]bool{}
	for i, c := range r.plan.Calls {
		if c.Kind != config.LinkCall {
			continue
		}
		path := config.ExpandHome(c.Target, r.env.Home)
		switch r.verdicts[i].decision {
		case config.Holds:
			wants = append(wants, links.Want{Target: c.Target, Path: path, Source: c.Source})
		case config.Undecided, config.Exposes:
			held[filepath.Clean(path)] = true
		case config.DoesNotHold:
		}
	}
	return wants, held
}

// askInTheWay asks once whether to replace what is in the way of the links and files: a link, a
// real file or a folder at a target, and a value of a file aqt-rig has no record of.
func (r *run) askInTheWay(entries []links.Entry, files []generated.File) error {
	if r.opts.DryRun {
		return r.interrupted()
	}
	linksInTheWay := links.InTheWayOf(entries)
	generatedInTheWay := generated.InTheWayOf(r.generatedEnv(), files)
	valuesInTheWay := generated.ValuesInTheWay(r.generatedEnv(), files)
	replace := r.replaceInTheWay(append(slices.Clone(linksInTheWay), generatedInTheWay...), valuesInTheWay)
	if err := r.interrupted(); err != nil {
		return err
	}
	r.replaceLinks = map[string]bool{}
	if replace {
		for _, e := range generatedInTheWay {
			r.replace[e.Path] = e
		}
		for _, e := range linksInTheWay {
			r.replaceLinks[e.Path] = true
		}
		r.agreed = valuesInTheWay
	}
	return nil
}

// runCalls makes each call of the plan in order, and each file once, at its first part.
func (r *run) runCalls(files []generated.File) error {
	written := map[string]bool{}
	for i, c := range r.plan.Calls {
		if err := r.interrupted(); err != nil {
			return err
		}
		v := r.verdicts[i]
		switch c.Kind {
		case config.LinkCall:
			r.linkCall(c, v)
		case config.FileCall:
			if !written[c.Target] {
				written[c.Target] = true
				r.fileCall(c, files)
			}
		case config.StepCall:
			r.stepCall(c, v)
		case config.CleanCall:
			r.cleanCall(c, v)
		}
	}
	return nil
}

// held prints a call that does not hold, waits for names, or exposes them, and says whether it
// did.
func (r *run) held(c config.Call, label string, v verdict) bool {
	switch v.decision {
	case config.DoesNotHold:
		r.callItem(c, ActionSkip, ReasonConditionFalse, nil)
		r.print(Info, label, fmt.Sprintf("%s: skipped, since %s does not hold here", r.name(c), v.failed))
		return true
	case config.Undecided:
		r.report.Waiting = append(r.report.Waiting, r.name(c))
		r.callItem(c, ActionWait, ReasonWaitsForValues, v.named)
		r.print(Warn, label, fmt.Sprintf("%s: waits for %s, which m.when needs; %s", r.name(c), names.List(v.named), r.values.Hint(v.named)))
		return true
	case config.Exposes:
		r.fail(r.name(c))
		r.callItem(c, ActionFail, ReasonExposesValue, nil)
		r.print(Fail, label, fmt.Sprintf("%s: %v", r.name(c), config.ExposedError(v.named)))
		return true
	case config.Holds:
	}
	return false
}

func (r *run) name(c config.Call) string {
	if c.Kind == config.StepCall {
		return c.Name
	}
	return c.Target
}

func (r *run) linkCall(c config.Call, v verdict) {
	if r.refuseUnsettled(c, "link") || r.held(c, "link", v) {
		return
	}
	if e, ok := r.entries[filepath.Clean(config.ExpandHome(c.Target, r.env.Home))]; ok {
		r.link(e)
	}
}

// link carries out one link entry and prints it.
func (r *run) link(e links.Entry) {
	replace := r.replaceLinks[e.Path]
	if replace && !r.opts.DryRun && e.Action == links.InTheWay && isReal(e.Found) {
		e.Backup = links.FreeBackup(e.Backup)
		if err := r.claimLinks(func(st *state.State) *[]state.Link { return &st.Links }, e); err != nil {
			r.item(Item{Kind: KindLink, Target: e.Target, Path: e.Path, Action: ActionFail, Reason: ReasonError})
			r.print(Fail, "link", fmt.Sprintf("%s: nothing replaced, the record of where it moves could not be saved: %v", e.Target, err))
			r.fail(e.Target)
			return
		}
		reached(engine.Claimed)
	}
	results := r.executeLinks([]links.Entry{e}, replace)
	if slices.ContainsFunc(results, func(result links.Result) bool { return result.Moved != "" }) {
		reached(engine.Written)
	}
	r.linkResults = append(r.linkResults, results...)
	for _, result := range results {
		r.reportLink(result)
	}
}

// claimLinks saves the records of links about to be made into the records of their kind, with
// where a real file or folder in the way moves, so a run cut off after the move still knows where
// to move it back from. A record that already names a copy keeps it, since that copy is what the
// link replaced first.
func (r *run) claimLinks(kind func(*state.State) *[]state.Link, entries ...links.Entry) error {
	return r.store.Update(func(st *state.State) {
		records := kind(st)
		for _, e := range entries {
			same := func(l state.Link) bool { return filepath.Clean(l.Path) == e.Path }
			movedTo := ""
			if isReal(e.Found) {
				movedTo = e.Backup
			}
			if i := slices.IndexFunc(*records, same); i >= 0 {
				movedTo = cmp.Or((*records)[i].MovedTo, movedTo)
			}
			*records = append(slices.DeleteFunc(*records, same), state.Link{Path: e.Path, Source: e.Source, MovedTo: movedTo})
		}
	})
}

func (r *run) cleanCall(c config.Call, v verdict) {
	if r.held(c, "clean", v) {
		return
	}
	var dirs []string
	for _, dir := range c.Folders {
		dirs = append(dirs, config.ExpandHome(dir, r.env.Home))
	}
	for _, e := range links.Plan(links.Input{Home: r.env.Home, Repo: r.env.Repo, Clean: dirs}) {
		if _, wanted := r.entries[e.Path]; !wanted {
			r.link(e)
		}
	}
}

func (r *run) fileCall(c config.Call, files []generated.File) {
	if r.refuseUnsettled(c, "file") {
		return
	}
	file := files[slices.IndexFunc(files, func(f generated.File) bool { return f.Target == c.Target })]
	if generated.Render(r.known, file).None {
		if _, recorded, err := r.store.Records(file.Target); err != nil || !recorded {
			if err != nil {
				r.gap(GapRecordsUnread)
			}
			r.callItem(c, ActionSkip, ReasonConditionFalse, nil)
			if !r.opts.SettingsOnly {
				r.print(Info, "file", file.Target+": skipped, since no part of it holds here")
			}
			return
		}
	}
	r.generated(file)
}

// releasedFiles gives back what aqt-rig wrote into files the plan no longer declares at all,
// after the calls.
func (r *run) releasedFiles(files []generated.File) error {
	released, err := generated.Released(r.generatedEnv(), files)
	if err != nil {
		r.print(Fail, "file", err.Error())
		r.gap(GapRecordsUnread)
		r.fail("records")
	}
	for _, file := range released {
		if err := r.interrupted(); err != nil {
			return err
		}
		if r.settled[filepath.Clean(config.ExpandHome(file.Target, r.env.Home))] {
			continue
		}
		r.generated(file)
	}
	return nil
}

func (r *run) stepCall(c config.Call, v verdict) {
	if r.held(c, "step", v) {
		return
	}
	step, missing, exposed := r.step(c)
	switch {
	case len(exposed) > 0:
		r.fail(c.Name)
		r.callItem(c, ActionFail, ReasonExposesValue, nil)
		r.print(Fail, "step", fmt.Sprintf("%s: %v", c.Name, config.ExposedError(exposed)))
		return
	case len(missing) > 0:
		r.report.Waiting = append(r.report.Waiting, c.Name)
		r.callItem(c, ActionWait, ReasonWaitsForValues, missing)
		r.print(Warn, "step", fmt.Sprintf("%s: waits for %s; %s", c.Name, names.List(missing), r.values.Hint(missing)))
		return
	}
	result := r.runner.Run(r.ctx, step, r.opts.DryRun)
	r.stepResult(result)
	changed := r.keepInstalled(c, step, result.Outcome)
	if result.Outcome == steps.Installed && c.Check.Kind == config.Unchanged {
		r.unchanged[c.Name] = result.Hash
		changed = true
	}
	if changed {
		r.saveSteps()
	}
}

// step is the step c declares with the values of the machine its env names, and the names of
// the values it waits for or would show.
func (r *run) step(c config.Call) (step steps.Step, missing, exposed []string) {
	env := map[string]string{}
	for _, name := range slices.Sorted(maps.Keys(c.Env)) {
		resolved := r.known.Resolve(c.Env[name])
		missing = append(missing, resolved.Missing...)
		exposed = append(exposed, resolved.Sensitive...)
		env[name] = resolved.Plain()
	}
	action := func(a config.Action) steps.Action {
		return steps.Action{Kind: a.Kind, Arg: a.Arg, File: a.File, Env: env}
	}
	step = steps.Step{Name: c.Name, Unchanged: r.before.Unchanged[c.Name], Check: action(c.Check), Run: action(c.Run)}
	return step, missing, exposed
}

// warnUnguarded warns of this machine's values file when git does not ignore it, in a repo the
// user chose, since only there does git run.
func (r *run) warnUnguarded() {
	if r.env.NotChosen {
		return
	}
	unguarded, err := values.FindUnguarded(r.ctx, r.env.Repo)
	if err != nil {
		r.print(Warn, "values", err.Error())
	}
	for _, u := range unguarded {
		r.print(Warn, "values", u.Problem())
	}
}

// readValues loads the values once, before the first call, when a call of the profile reads one,
// and at a terminal asks for the missing ones and loads again. A value a step writes, or a
// Varlock it installs, is read by the next run.
func (r *run) readValues() error {
	r.known = config.Known{Facts: r.facts}
	r.warnUnguarded()
	if len(values.Names(r.plan)) == 0 {
		return nil
	}
	tools := secrets.Tools{Home: r.env.Home, Repo: r.env.Repo, Getenv: r.env.Getenv, Environ: r.env.Environ, NotChosen: r.env.NotChosen}
	loaded, err := values.Load(r.ctx, tools, r.plan, r.facts)
	if err != nil {
		return err
	}
	missing := loaded.Missing(r.plan)
	asks := len(missing) > 0 && !r.opts.DryRun && !r.opts.Unattended && r.env.Prompter != nil
	if asks {
		if ignored, err := values.LocalIgnored(r.ctx, r.env.Repo); err != nil || !ignored {
			r.print(Warn, "values", "this machine needs "+names.List(missing)+", but git does not ignore "+values.Local+", where apply keeps them; add "+values.Local+" to .gitignore, then apply again")
			asks = false
		}
	}
	if asks {
		r.print(Info, "values", "this machine needs "+names.List(missing))
		if err := loaded.Ask(r.ctx, missing, r.env.Prompter, r.env.Stdout); err != nil {
			return err
		}
		if loaded, err = values.Load(r.ctx, tools, r.plan, r.facts); err != nil {
			return err
		}
	}
	if loaded.Unread() != nil {
		r.gap(GapValuesUnread)
	}
	for _, problem := range loaded.Problems {
		r.print(Warn, "values", problem)
	}
	r.values, r.known = loaded, loaded.Known
	return nil
}

// records are the link records to save: the links of results that are aqt-rig's, and the
// recorded ones without a result, so a run that stops keeps them.
func records(results []links.Result, recorded []state.Link) []state.Link {
	made := links.Made(results, recorded)
	for _, link := range recorded {
		if !slices.ContainsFunc(results, func(result links.Result) bool { return result.Path == filepath.Clean(link.Path) }) {
			made = append(made, link)
		}
	}
	return made
}
