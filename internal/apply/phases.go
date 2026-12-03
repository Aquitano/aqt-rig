package apply

import (
	"fmt"
	"strings"

	"github.com/Aquitano/aqt-rig/internal/config"
	"github.com/Aquitano/aqt-rig/internal/generated"
	"github.com/Aquitano/aqt-rig/internal/git"
	"github.com/Aquitano/aqt-rig/internal/links"
	"github.com/Aquitano/aqt-rig/internal/secrets"
	"github.com/Aquitano/aqt-rig/internal/steps"
)

func (r *run) steps(results []steps.Result) {
	for _, result := range results {
		name := result.Step.Name
		switch result.Outcome {
		case steps.Present:
			r.print(OK, "step", name+": present")
		case steps.Installed:
			r.print(OK, "step", name+": installed")
		case steps.WouldRun:
			r.print(Warn, "step", name+": would run "+result.Step.Run)
		case steps.Failed:
			r.print(Fail, "step", fmt.Sprintf("%s: failed: %v", name, result.Err))
			r.fail(name)
		}
	}
}

func (r *run) generatedEnv() generated.Env {
	return generated.Env{
		Repo: r.env.Repo, Home: r.env.Home, Store: r.store, Variables: r.variables, Secrets: r.shared.Names,
		Unavailable: r.shared.Unavailable(r.variables), Overwrite: r.overwrite, Recorded: r.before.LinkPaths(), Replace: r.replace,
	}
}

func (r *run) generated() {
	env := r.generatedEnv()
	outcomes := generated.Plan(env, generated.Files(r.plan))
	if !r.opts.DryRun {
		outcomes = generated.Execute(env, outcomes)
	}
	for _, o := range outcomes {
		level, text := describeFile(o, r.opts.DryRun, r.shared)
		if o.Found.Kind == links.Replaceable && o.Write {
			text += "; " + would(r.opts.DryRun, "would replace", "replaced") + " the link to " + o.Found.Target
		}
		if o.Err != nil {
			level, text = Fail, fmt.Sprintf("%s: %v", text, o.Err)
		}
		// A dry run does not ask, but the apply after it does at a terminal.
		if r.opts.DryRun && !r.opts.Unattended && o.State == generated.NeedsValues {
			level = Warn
		}
		r.print(level, "file", o.Name+": "+text)
		if level == Fail {
			r.fail(o.Name)
		}
	}
}

func describeFile(o generated.Outcome, dryRun bool, shared secrets.Shared) (Level, string) {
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
			text += "; both changed " + joined(o.Conflicts) + ", the app's value stays"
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
		if hint := shared.Hint(o.Missing); hint != "" {
			return Fail, "waits for " + joined(o.Missing) + "; " + hint
		}
		return Fail, "waits for " + joined(o.Missing) + "; run aqt-rig apply in a terminal or add them to secrets.yaml"
	case generated.BrokenTemplate:
		return Fail, "the template cannot render"
	case generated.InTheWay:
		return Warn, o.Found.String() + " is in the way, kept; apply in a terminal asks to replace it"
	}
	return Fail, "unknown state"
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

func joined(items []string) string {
	return strings.Join(items, ", ")
}
