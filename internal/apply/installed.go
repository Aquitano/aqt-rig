package apply

import (
	"fmt"
	"slices"

	"github.com/Aquitano/aqt-rig/internal/config"
	"github.com/Aquitano/aqt-rig/internal/state"
	"github.com/Aquitano/aqt-rig/internal/steps"
)

// undoReleased runs, latest first and before the calls, the undo of each installed step the plan
// no longer declares for this machine. A step whose condition cannot be decided waits.
func (r *run) undoReleased() error {
	for i := len(r.installed) - 1; i >= 0; i-- {
		step := r.installed[i]
		at := slices.IndexFunc(r.plan.Calls, func(c config.Call) bool { return r.declares(c, step) })
		why := "the line that set it is gone"
		switch {
		case at >= 0 && r.verdicts[at].decision != config.DoesNotHold:
			continue
		case at >= 0:
			why = "its m.when no longer holds"
		case step.Profile != r.plan.Profile:
			why = "the machine took another profile"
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
	i := slices.IndexFunc(r.installed, func(s state.InstalledStep) bool { return r.declares(c, s) })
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

// declares says c is the recorded step: a step of its name in the profile that recorded it, or
// after a switch of profile one that also runs the same command.
func (r *run) declares(c config.Call, recorded state.InstalledStep) bool {
	return c.Kind == config.StepCall && c.Name == recorded.Name && (recorded.Profile == r.plan.Profile || asRecorded(c.Run) == recorded.Run)
}

func asRecorded(a config.Action) state.Command {
	return state.Command{Kind: string(a.Kind), Arg: a.Arg}
}
