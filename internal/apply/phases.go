package apply

import (
	"errors"
	"fmt"

	"github.com/Aquitano/aqt-rig/internal/config"
	"github.com/Aquitano/aqt-rig/internal/generated"
	"github.com/Aquitano/aqt-rig/internal/git"
	"github.com/Aquitano/aqt-rig/internal/links"
	"github.com/Aquitano/aqt-rig/internal/names"
	"github.com/Aquitano/aqt-rig/internal/skills"
	"github.com/Aquitano/aqt-rig/internal/state"
	"github.com/Aquitano/aqt-rig/internal/steps"
	"github.com/Aquitano/aqt-rig/internal/values"
)

func (r *run) steps(phase state.StepPhase, results []steps.Result) {
	for _, result := range results {
		name := result.Step.Name
		switch result.Outcome {
		case steps.Present:
			r.print(OK, "step", name+": present")
		case steps.Installed:
			r.print(OK, "step", name+": installed")
			r.stepRan(phase, result, state.StepInstalled)
		case steps.WouldRun:
			r.print(Warn, "step", name+": would run "+result.Step.Run)
		case steps.Failed:
			r.print(Fail, "step", fmt.Sprintf("%s: failed: %v", name, result.Err))
			r.fail(name)
			if result.Started {
				r.stepRan(phase, result, state.StepFailed)
			}
		}
	}
}

func (r *run) stepRan(phase state.StepPhase, result steps.Result, outcome state.StepOutcome) {
	r.changes.Steps = append(r.changes.Steps, state.StepChange{Name: result.Step.Name, Phase: phase, Outcome: outcome, DurationMS: result.Took.Milliseconds()})
}

func (r *run) generatedEnv() generated.Env {
	return generated.Env{
		Repo: r.env.Repo, Home: r.env.Home, Store: r.store, Overwrite: r.overwrite, Recorded: r.before.LinkPaths(), Replace: r.replace,
		Variables: r.values.Variables, Secrets: r.values.Sensitive, Unavailable: r.values.Unavailable,
	}
}

func (r *run) generated() {
	env := r.generatedEnv()
	outcomes := generated.Plan(env, generated.Files(r.plan))
	if !r.opts.DryRun {
		outcomes = generated.Execute(env, outcomes)
	}
	for _, o := range outcomes {
		level, text := describeFile(o, r.opts.DryRun, r.values)
		if (o.Found.Kind == links.Replaceable || o.Found.Kind == links.OtherLink) && o.Write {
			text += "; " + would(r.opts.DryRun, "would replace", "replaced") + " the link to " + o.Found.Target
		}
		if o.Moved != "" {
			text += "; the folder in the way moved to " + skills.Display(o.Moved, r.env.Home)
		}
		switch {
		case errors.Is(o.Err, links.ErrInRepo):
			level, text = Fail, links.ErrInRepo.Error()
		case o.Err != nil:
			level, text = Fail, fmt.Sprintf("%s: %v", text, o.Err)
		}
		switch o.State {
		case generated.NeedsValues:
			r.report.Waiting = append(r.report.Waiting, o.Name)
		case generated.InTheWay:
			r.report.InTheWay = append(r.report.InTheWay, config.ExpandHome(o.Target, r.env.Home))
		case generated.Created, generated.InStep, generated.Updated, generated.AppEdited, generated.Merged, generated.Waiting,
			generated.Overwritten, generated.BrokenLive, generated.Unreadable, generated.BrokenTemplate:
		}
		r.print(level, "file", o.Name+": "+text)
		if level == Fail {
			r.fail(o.Name)
		}
		if change, ok := o.Change(r.env.Home); ok {
			r.changes.Files = append(r.changes.Files, change)
		}
	}
}

func describeFile(o generated.Outcome, dryRun bool, machine values.Machine) (Level, string) {
	switch o.State {
	case generated.Created:
		return OK, would(dryRun, "would be created", "created")
	case generated.InStep:
		return OK, "in step"
	case generated.Updated:
		return OK, would(dryRun, "would be updated from the template", "updated from the template")
	case generated.AppEdited:
		return Info, "changed by an app, kept"
	case generated.Merged:
		text := would(dryRun, "would merge the template's changes", "merged the template's changes")
		if len(o.Conflicts) > 0 {
			text += "; both changed " + names.List(o.Conflicts) + ", the app's value stays"
		}
		return Warn, text
	case generated.Waiting:
		return Warn, "changed outside aqt-rig, kept; a template update waits (aqt-rig diff, apply --overwrite " + o.Name + ")"
	case generated.Overwritten:
		return OK, would(dryRun, "would be replaced with the template", "replaced with the template")
	case generated.BrokenLive:
		return Fail, "not valid JSON, kept; retried next run"
	case generated.Unreadable:
		return Fail, "cannot be read, kept; retried next run"
	case generated.NeedsValues:
		return Warn, "waits for " + names.List(o.Missing) + "; " + machine.Hint(o.Missing)
	case generated.BrokenTemplate:
		return Fail, "the template cannot render"
	case generated.InTheWay:
		return Warn, inTheWay(o, machine)
	}
	return Fail, "unknown state"
}

func inTheWay(o generated.Outcome, machine values.Machine) string {
	text := o.Found.String() + " is in the way, kept; apply in a terminal asks to replace it"
	switch {
	case o.IfReplaced != nil:
		text += "; " + ifReplaced(*o.IfReplaced, machine)
	case len(o.Missing) > 0:
		text += "; it also waits for " + names.List(o.Missing) + "; " + machine.Hint(o.Missing)
	}
	return text
}

// ifReplaced says what a yes to replacing a link in the way would do with what it points to.
func ifReplaced(o generated.Outcome, machine values.Machine) string {
	_, then := describeFile(o, true, machine)
	switch {
	case !o.Write:
		return "a yes leaves it for now: " + then
	case o.Changes:
		return "a yes makes it a real file and changes its content: " + then
	}
	return "a yes makes it a real file with the content it points to, unchanged: " + then
}

// remindOwnSkills reminds the owner of own skills with uncommitted changes, which sync commits.
// Without git or rig.yaml there is nothing to remind of.
func (r *run) remindOwnSkills() {
	rig, err := config.LoadRig(r.env.Repo)
	if err != nil {
		return
	}
	scope, err := config.NewScope(r.env.Repo, rig)
	if err != nil {
		return
	}
	committed, err := git.Repo{Dir: r.env.Repo}.FoldersWith(r.ctx, git.Head(r.ctx, r.env.Repo), config.SkillFile, scope.Dirs)
	if err != nil {
		return
	}
	scope.AddSkills(committed)
	uncommitted, err := git.Uncommitted(r.ctx, r.env.Repo)
	if err != nil {
		return
	}
	own := map[string]bool{}
	for path := range uncommitted {
		if scope.Own(path) {
			skill, _ := scope.SkillOf(path)
			own[skill.Name] = true
		}
	}
	if len(own) > 0 {
		r.print(Info, "skills", fmt.Sprintf("%d own skills not committed; aqt-rig sync commits them", len(own)))
	}
}

func would(dryRun bool, planned, done string) string {
	if dryRun {
		return planned
	}
	return done
}
