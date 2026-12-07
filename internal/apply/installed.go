package apply

import (
	"fmt"
	"maps"
	"slices"

	"github.com/Aquitano/aqt-rig/internal/config"
	"github.com/Aquitano/aqt-rig/internal/state"
	"github.com/Aquitano/aqt-rig/internal/steps"
)

// undoReleased runs, latest first and before the calls, the undo of each installed step the plan
// no longer declares for this machine. A record of the current profile is the step of its name, or
// the step it was renamed to. A record of another profile moves to the current one when that
// profile declares the same step and has no record of its name, and is released otherwise, for
// good: a released record is never moved later. A step whose condition cannot be decided waits, and
// so does every undo of an unattended run, with its record as it was.
func (r *run) undoReleased() error {
	waiting := r.renameRecords()
	for i := len(r.installed) - 1; i >= 0; i-- {
		recorded := r.installed[i]
		step := recorded
		if step.Profile == r.plan.Profile && waiting[step.Name] {
			continue
		}
		at := r.stepAt(step.Name)
		switch {
		case step.Profile == r.plan.Profile:
			step.Released = false
		case !step.Released && at >= 0 && r.moves(r.plan.Calls[at], step):
			step.Profile = r.plan.Profile
		default:
			step.Released = true
		}
		r.installed[i] = step
		why, released := r.releasedSince(step, at)
		switch {
		case !released:
			continue
		case r.opts.Unattended:
			r.installed[i] = recorded
			r.undoWaiting = append(r.undoWaiting, step.Name)
			r.print(Warn, "step", step.Name+": undo waits for aqt-rig apply at a terminal, since "+why)
			continue
		}
		if err := r.interrupted(); err != nil {
			return err
		}
		if r.undo(step, why) {
			r.installed = slices.Delete(r.installed, i, i+1)
		}
	}
	return nil
}

// stepAt is the place in the plan of the step of a name, or -1.
func (r *run) stepAt(name string) int {
	return slices.IndexFunc(r.plan.Calls, func(c config.Call) bool { return c.Kind == config.StepCall && c.Name == name })
}

// releasedSince says whether a record is released, and why: the plan does not declare its step for
// this machine. The step at is the one of its name, or -1.
func (r *run) releasedSince(step state.InstalledStep, at int) (why string, released bool) {
	switch {
	case step.Profile != r.plan.Profile:
		return "the machine took another profile", true
	case at < 0:
		return "the line that set it is gone", true
	case r.verdicts[at].decision == config.DoesNotHold:
		return "its m.when no longer holds", true
	}
	return "", false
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
// or cannot be decided, run the recorded command or have the recorded undo, and get the recorded
// env or wait for a value of it.
func (r *run) renameMatches(s state.InstalledStep, recorded map[string]bool) []rename {
	var found []rename
	for at, c := range r.plan.Calls {
		if c.Kind != config.StepCall || recorded[c.Name] || r.verdicts[at].decision == config.DoesNotHold || !sameCommand(c, s) {
			continue
		}
		step, missing, exposed := r.step(c)
		if waits := len(missing)+len(exposed) > 0; waits || maps.Equal(step.Run.Env, s.Env) {
			found = append(found, rename{at: at, waits: waits})
		}
	}
	return found
}

// sameCommand says whether step c runs the recorded command or has the recorded undo.
func sameCommand(c config.Call, recorded state.InstalledStep) bool {
	return asRecorded(c.Run) == recorded.Run || c.Undo != nil && asRecorded(*c.Undo) == recorded.Undo
}

// undo runs the undo of a released step, and says whether it succeeded.
func (r *run) undo(step state.InstalledStep, why string) bool {
	command := steps.Action{Kind: config.ActionKind(step.Undo.Kind), Arg: step.Undo.Arg, Env: step.Env}
	if r.opts.DryRun {
		r.print(Warn, "step", step.Name+": would be undone, since "+why)
		r.printCommand(command)
		return false
	}
	started, took, err := r.runner.Undo(r.ctx, command)
	change := state.StepChange{Name: step.Name, Outcome: state.StepUndone, DurationMS: took.Milliseconds()}
	switch {
	case err == nil:
		r.print(OK, "step", step.Name+": undone, since "+why)
	case started && r.gone(step):
		r.print(OK, "step", step.Name+": undo failed, but it was already gone, so its record goes")
	default:
		r.print(Fail, "step", fmt.Sprintf("%s: undo failed, the next run tries again: %v", step.Name, err))
		r.fail(step.Name)
		if started {
			change.Outcome = state.StepFailed
			r.changes.Steps = append(r.changes.Steps, change)
		}
		return false
	}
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
	return err == nil && !passed
}

// keepInstalled records a step whose run succeeded here with the undo it declares, keeps the undo
// of one recorded before in step with the config, and forgets one that declares no undo any more.
func (r *run) keepInstalled(c config.Call, step steps.Step, outcome steps.Outcome) {
	i := slices.IndexFunc(r.installed, func(s state.InstalledStep) bool { return s.Name == c.Name && s.Profile == r.plan.Profile })
	switch {
	case c.Undo == nil && i >= 0:
		r.installed = slices.Delete(r.installed, i, i+1)
	case c.Undo == nil:
	case i >= 0 || outcome == steps.Installed:
		now := state.InstalledStep{Name: c.Name, Profile: r.plan.Profile, Run: asRecorded(c.Run), Undo: asRecorded(*c.Undo), Check: recordedCheck(c.Check), Env: step.Run.Env}
		if i >= 0 {
			r.installed[i] = now
		} else {
			r.installed = append(r.installed, now)
		}
	}
}

// moves says a record of another profile is the step c of the current profile: no record of the
// current profile has its name, and c runs the same command or has the same undo, with the same env
// on this machine.
func (r *run) moves(c config.Call, recorded state.InstalledStep) bool {
	if slices.ContainsFunc(r.installed, func(s state.InstalledStep) bool { return s.Name == recorded.Name && s.Profile == r.plan.Profile }) {
		return false
	}
	step, missing, _ := r.step(c)
	return len(missing) == 0 && sameCommand(c, recorded) && maps.Equal(step.Run.Env, recorded.Env)
}

// recordedCheck is the check a record keeps to tell whether what the step installed is gone: one
// whose text says it all, not one that reads the repo, which may have changed by then.
func recordedCheck(check config.Action) *state.Command {
	switch check.Kind {
	case config.OnPath, config.Exists, config.IsLink, config.Shell, config.Pwsh:
		recorded := asRecorded(check)
		return &recorded
	case config.Unchanged, config.Script, config.Installer:
	}
	return nil
}

func asRecorded(a config.Action) state.Command {
	return state.Command{Kind: string(a.Kind), Arg: a.Arg}
}
