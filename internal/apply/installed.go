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
// no longer declares for this machine. A record of the current profile is the step of its name. A
// record of another profile moves to the current one when that profile declares the same step and
// has no record of its name, and is released otherwise, for good: a released record is never moved
// later. A step whose condition cannot be decided waits, and so does every undo of an unattended
// run, with its record as it was.
func (r *run) undoReleased() error {
	for i := len(r.installed) - 1; i >= 0; i-- {
		recorded := r.installed[i]
		step := recorded
		at := slices.IndexFunc(r.plan.Calls, func(c config.Call) bool { return c.Kind == config.StepCall && c.Name == step.Name })
		switch {
		case step.Profile == r.plan.Profile:
			step.Released = false
		case !step.Released && at >= 0 && r.moves(r.plan.Calls[at], step):
			step.Profile = r.plan.Profile
		default:
			step.Released = true
		}
		r.installed[i] = step
		why := "the line that set it is gone"
		switch {
		case step.Profile != r.plan.Profile:
			why = "the machine took another profile"
		case at >= 0 && r.verdicts[at].decision != config.DoesNotHold:
			continue
		case at >= 0:
			why = "its m.when no longer holds"
		}
		if r.opts.Unattended {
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
	if err != nil {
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
	r.print(OK, "step", step.Name+": undone, since "+why)
	r.changes.Steps = append(r.changes.Steps, change)
	return true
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
		now := state.InstalledStep{Name: c.Name, Profile: r.plan.Profile, Run: asRecorded(c.Run), Undo: asRecorded(*c.Undo), Env: step.Run.Env}
		if i >= 0 {
			r.installed[i] = now
		} else {
			r.installed = append(r.installed, now)
		}
	}
}

// moves says a record of another profile is the step c of the current profile: no record of the
// current profile has its name, and c runs the same command with the same env on this machine.
func (r *run) moves(c config.Call, recorded state.InstalledStep) bool {
	if slices.ContainsFunc(r.installed, func(s state.InstalledStep) bool { return s.Name == recorded.Name && s.Profile == r.plan.Profile }) {
		return false
	}
	step, missing, _ := r.step(c)
	return len(missing) == 0 && asRecorded(c.Run) == recorded.Run && maps.Equal(step.Run.Env, recorded.Env)
}

func asRecorded(a config.Action) state.Command {
	return state.Command{Kind: string(a.Kind), Arg: a.Arg}
}
