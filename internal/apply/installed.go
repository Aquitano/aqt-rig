package apply

import (
	"fmt"
	"maps"
	"slices"

	"github.com/Aquitano/aqt-rig/internal/config"
	"github.com/Aquitano/aqt-rig/internal/generated"
	"github.com/Aquitano/aqt-rig/internal/state"
	"github.com/Aquitano/aqt-rig/internal/steps"
)

// undoReleased runs, latest first and before the calls, the undo of each installed step the plan
// no longer declares for this machine. A record of the current profile is the step of its name, or
// the step it was renamed to. A record of another profile moves to the current one when that
// profile declares the same step and has no record of its name, and is released otherwise, for
// good: a released record is never moved later. A step whose condition cannot be decided waits, so
// does a step whose env waits for a value and may be the record's, and so does every undo of an
// unattended run, with its record as it was.
func (r *run) undoReleased() error {
	if err := r.interrupted(); err != nil {
		return err
	}
	before := r.undoWaiting
	r.undoWaiting = nil
	waiting := r.renameRecords()
	for i := len(r.installed) - 1; i >= 0; i-- {
		recorded := r.installed[i]
		step := recorded
		if step.Profile == r.plan.Profile && waiting[step.Name] {
			continue
		}
		at := r.stepAt(step.Name)
		moves, waits := r.moves(at, step)
		if waits {
			continue
		}
		switch {
		case step.Profile == r.plan.Profile:
			step.Released = false
		case moves:
			step.Profile = r.plan.Profile
		default:
			step.Released = true
		}
		r.installed[i] = step
		why, released := r.releasedSince(step, at)
		if released && r.opts.Unattended {
			r.installed[i] = recorded
			r.undoWaiting = append(r.undoWaiting, step.Name)
			r.print(Warn, "step", step.Name+": undo waits for aqt-rig apply run by hand, since "+why.String())
			r.item(Item{Kind: KindStep, Target: step.Name, Action: ActionWait, Reason: ReasonUndoByHand})
			continue
		}
		if step.Profile != recorded.Profile {
			r.saveSteps()
		}
		if !released {
			continue
		}
		if err := r.interrupted(); err != nil {
			r.keepWaiting(before, r.installed[:i+1])
			return err
		}
		if err := r.runStep(func() { r.undoAt(i, why, before) }); err != nil {
			r.keepWaiting(before, r.installed[:i])
			return err
		}
	}
	return nil
}

// undoAt runs the undo of the record at i and drops the record once it is undone. An undo that an
// interrupt cut short keeps the name it waited under.
func (r *run) undoAt(i int, why generated.Why, before []string) {
	if r.undo(r.installed[i], why) {
		r.installed = slices.Delete(r.installed, i, i+1)
	} else if r.interrupted() != nil {
		r.keepWaiting(before, r.installed[i:i+1])
	}
	r.saveSteps()
}

// keepWaiting names again each undo that waited before this run, among the records whose undo an
// interrupt kept from running to its end.
func (r *run) keepWaiting(before []string, undecided []state.InstalledStep) {
	for _, s := range undecided {
		if slices.Contains(before, s.Name) && !slices.Contains(r.undoWaiting, s.Name) {
			r.undoWaiting = append(r.undoWaiting, s.Name)
		}
	}
}

// stepAt is the place in the plan of the step of a name, or -1.
func (r *run) stepAt(name string) int {
	return slices.IndexFunc(r.plan.Calls, func(c config.Call) bool { return c.Kind == config.StepCall && c.Name == name })
}

// releasedSince says whether a record is released, and why: the plan does not declare its step for
// this machine. The step at is the one of its name, or -1.
func (r *run) releasedSince(step state.InstalledStep, at int) (why generated.Why, released bool) {
	switch {
	case step.Profile != r.plan.Profile:
		return generated.OtherProfile, true
	case at < 0:
		return generated.LineGone, true
	case r.verdicts[at].decision == config.DoesNotHold:
		return generated.WhenFalse, true
	}
	return 0, false
}

// rename is the step at a record was renamed to, and whether that step waits for a value of its
// env.
type rename struct {
	at    int
	waits bool
}

// renameRecords gives each record of the current profile whose name the plan no longer declares the
// name of the one step it was renamed to, and returns the names of the records whose step waits for
// a value of its env, which wait with it.
func (r *run) renameRecords() (waiting map[string]bool) {
	renames := r.renames()
	waiting = map[string]bool{}
	for _, i := range slices.Sorted(maps.Keys(renames)) {
		old, name := r.installed[i].Name, r.plan.Calls[renames[i].at].Name
		if renames[i].waits {
			waiting[old] = true
			continue
		}
		r.installed[i].Name = name
		if hash, ok := r.before.Unchanged[old]; ok {
			r.before.Unchanged[name], r.unchanged[name], r.unchanged[old] = hash, hash, ""
			delete(r.before.Unchanged, old)
		}
		r.print(Info, "step", old+": "+would(r.opts.DryRun, "would now be step ", "now step ")+name+", kept installed")
	}
	if len(renames) > len(waiting) {
		r.saveSteps()
	}
	return waiting
}

// renames are, by the place of the record, the steps records of the current profile were renamed
// to: a record whose name the plan no longer declares, and the one declared step of another name
// with no record that matches it, when no other such record matches that step.
func (r *run) renames() map[int]rename {
	recorded := map[string]bool{}
	var orphans []int
	for i, s := range r.installed {
		if s.Profile != r.plan.Profile {
			continue
		}
		recorded[s.Name] = true
		if r.stepAt(s.Name) < 0 {
			orphans = append(orphans, i)
		}
	}
	renames := map[int]rename{}
	for _, i := range orphans {
		found := r.renameMatches(r.installed[i], recorded)
		if len(found) != 1 {
			continue
		}
		rivals := 0
		for _, j := range orphans {
			if slices.Contains(r.renameMatches(r.installed[j], recorded), found[0]) {
				rivals++
			}
		}
		if rivals == 1 {
			renames[i] = found[0]
		}
	}
	return renames
}

// renameMatches are the declared steps with no record that may be a record renamed: they hold here
// or cannot be decided, run the recorded command or have the recorded undo, and may get the
// recorded env.
func (r *run) renameMatches(s state.InstalledStep, recorded map[string]bool) []rename {
	var found []rename
	for at, c := range r.plan.Calls {
		if c.Kind != config.StepCall || recorded[c.Name] || r.verdicts[at].decision == config.DoesNotHold || !sameCommand(c, s) {
			continue
		}
		if same, waits := r.sameEnv(c, s.Env); same {
			found = append(found, rename{at: at, waits: waits})
		}
	}
	return found
}

// sameEnv says whether step c may get the recorded env: the same names, and each value this
// machine knows equal to the recorded one. waits says a value is not known, so only a later run
// can tell.
func (r *run) sameEnv(c config.Call, env map[string]string) (same, waits bool) {
	if len(c.Env) != len(env) {
		return false, false
	}
	for name, value := range c.Env {
		was, ok := env[name]
		resolved := r.known.Resolve(value)
		switch {
		case !ok:
			return false, false
		case len(resolved.Missing) > 0:
			waits = true
		case resolved.Plain() != was:
			return false, false
		}
	}
	return true, waits
}

// sameCommand says whether step c runs the recorded command or has the recorded undo.
func sameCommand(c config.Call, recorded state.InstalledStep) bool {
	return asRecorded(c.Run) == recorded.Run || c.Undo != nil && asRecorded(*c.Undo) == recorded.Undo
}

// undo runs the undo of a released step, and says whether it succeeded.
func (r *run) undo(step state.InstalledStep, why generated.Why) bool {
	command := steps.Action{Kind: config.ActionKind(step.Undo.Kind), Arg: step.Undo.Arg, Env: step.Env}
	undone := Item{Kind: KindStep, Target: step.Name, Action: ActionUndo, Reason: reasonOfWhy(why)}
	if r.opts.DryRun {
		r.item(undone)
		r.print(Warn, "step", step.Name+": would be undone, since "+why.String())
		r.printCommand(command)
		return false
	}
	started, took, err := r.runner.Undo(r.ctx, command)
	change := state.StepChange{Name: step.Name, Outcome: state.StepUndone, DurationMS: took.Milliseconds()}
	switch {
	case err == nil:
		r.print(OK, "step", step.Name+": undone, since "+why.String())
	case started && r.gone(step):
		r.print(OK, "step", step.Name+": undo failed, but it was already gone, so its record goes")
	default:
		r.print(Fail, "step", fmt.Sprintf("%s: undo failed, the next run tries again: %v", step.Name, err))
		r.item(Item{Kind: KindStep, Target: step.Name, Action: ActionFail, Reason: ReasonError})
		r.fail(step.Name)
		if started {
			change.Outcome = state.StepFailed
			r.changes.Steps = append(r.changes.Steps, change)
		}
		return false
	}
	r.item(undone)
	delete(r.before.Unchanged, step.Name)
	r.unchanged[step.Name] = ""
	r.changes.Steps = append(r.changes.Steps, change)
	return true
}

// gone says whether the recorded check of a step fails, after its undo failed, so what it installed
// is already gone. A record without a check, a check that cannot run to its end and an interrupted
// run say nothing is gone.
func (r *run) gone(step state.InstalledStep) bool {
	if step.Check == nil || r.ctx.Err() != nil {
		return false
	}
	passed, err := r.runner.Check(r.ctx, steps.Action{Kind: config.ActionKind(step.Check.Kind), Arg: step.Check.Arg, Env: step.Env})
	return err == nil && !passed && r.ctx.Err() == nil
}

// keepInstalled records installs Rig performed. By default an edited undo takes effect on
// the next apply. A strict undo stays with the version that actually ran.
func (r *run) keepInstalled(c config.Call, step steps.Step, outcome steps.Outcome) (changed bool) {
	i := slices.IndexFunc(r.installed, func(s state.InstalledStep) bool { return s.Name == c.Name && s.Profile == r.plan.Profile })
	switch {
	case c.Undo == nil && i >= 0:
		r.installed = slices.Delete(r.installed, i, i+1)
		return true
	case c.Undo == nil || i < 0 && outcome != steps.Installed:
		return false
	case c.StrictUndo && outcome != steps.Installed:
		// Opting in also disables the previous check as proof of removal.
		changed = r.installed[i].Check != nil
		r.installed[i].Check = nil
		return changed
	}
	now := state.InstalledStep{Name: c.Name, Profile: r.plan.Profile, Run: asRecorded(c.Run), Undo: asRecorded(*c.Undo), Env: step.Run.Env}
	if !c.StrictUndo {
		now.Check = recordedCheck(c.Check)
	}
	if i < 0 {
		r.installed = append(r.installed, now)
		return true
	}
	before := r.installed[i]
	r.installed[i] = now
	if before.Undo != now.Undo {
		r.print(Info, "step", c.Name+": "+would(r.opts.DryRun, "undo would change", "undo changed"))
	}
	return !sameRecord(before, now)
}

// sameRecord says whether two records of one step hold the same.
func sameRecord(a, b state.InstalledStep) bool {
	sameCheck := a.Check == b.Check || a.Check != nil && b.Check != nil && *a.Check == *b.Check
	return a.Run == b.Run && a.Undo == b.Undo && a.Released == b.Released && sameCheck && maps.Equal(a.Env, b.Env)
}

// saveSteps saves the records of steps as this run leaves them so far, so a run cut off later keeps
// them. The end of the run saves them again, so a failure here only warns.
func (r *run) saveSteps() {
	if r.opts.DryRun {
		return
	}
	if err := r.store.Update(r.putSteps); err != nil {
		r.print(Warn, "step", "the records of steps could not be saved yet, the end of the run tries again: "+err.Error())
	}
}

// putSteps puts the records of steps and the unchanged() hashes this run leaves into st, both at
// once: an undo forgets a step's hash with its record, and a hash without its record, or the other
// way round, would let an unchanged() check pass that should fail.
func (r *run) putSteps(st *state.State) {
	st.Installed = r.installed
	for name, hash := range r.unchanged {
		if hash == "" {
			delete(st.Unchanged, name)
			continue
		}
		if st.Unchanged == nil {
			st.Unchanged = map[string]string{}
		}
		st.Unchanged[name] = hash
	}
}

// moves says a record of another profile that is not released is the step at of the current
// profile: the step holds here or cannot be decided, no record of the current profile has its name, and the step runs the same command or has
// the same undo, with the same env on this machine. waits says a value of that env is not known, so
// only a later run can tell, and the record waits with the step.
func (r *run) moves(at int, recorded state.InstalledStep) (moves, waits bool) {
	if at < 0 || recorded.Profile == r.plan.Profile || recorded.Released || r.verdicts[at].decision == config.DoesNotHold ||
		slices.ContainsFunc(r.installed, func(s state.InstalledStep) bool { return s.Name == recorded.Name && s.Profile == r.plan.Profile }) {
		return false, false
	}
	c := r.plan.Calls[at]
	if !sameCommand(c, recorded) {
		return false, false
	}
	return r.sameEnv(c, recorded.Env)
}

// recordedCheck is the check a record keeps to tell whether what the step installed is gone: one
// whose text says it all, not one that reads the repo, which may have changed by then.
func recordedCheck(check config.Action) *state.Command {
	switch check.Kind {
	case config.OnPath, config.Exists, config.IsLink, config.Shell, config.Pwsh:
		recorded := asRecorded(check)
		return &recorded
	case config.Unchanged, config.Script, config.Installer, config.Download:
	}
	return nil
}

func asRecorded(a config.Action) state.Command {
	return state.Command{Kind: string(a.Kind), Arg: a.Arg}
}
