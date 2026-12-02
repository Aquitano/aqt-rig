package apply

import (
	"fmt"
	"path/filepath"
	"strings"

	"github.com/Aquitano/aqt-rig/internal/config"
	"github.com/Aquitano/aqt-rig/internal/generated"
	"github.com/Aquitano/aqt-rig/internal/git"
	"github.com/Aquitano/aqt-rig/internal/links"
	"github.com/Aquitano/aqt-rig/internal/secrets"
	"github.com/Aquitano/aqt-rig/internal/skills"
	"github.com/Aquitano/aqt-rig/internal/state"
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

func (r *run) generated() []generated.Outcome {
	env := generated.Env{Repo: r.env.Repo, Home: r.env.Home, Store: r.store, Variables: r.variables, Secrets: r.shared.Names, Unavailable: r.shared.Unavailable(r.variables), Overwrite: r.overwrite, Recorded: r.before.LinkPaths()}
	outcomes := generated.Plan(env, generated.Files(r.plan))
	if !r.opts.DryRun {
		outcomes = generated.Execute(r.env.Repo, r.store, outcomes)
	}
	for _, o := range outcomes {
		level, text := describeFile(o, r.opts.DryRun, r.shared)
		if o.Adopt != "" {
			text += "; an app replaced its link with a real file, which " + would(r.opts.DryRun, "moves", "moved") + " into out/"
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
	return outcomes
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
	}
	return Fail, "unknown state"
}

func (r *run) configWants() []links.Want {
	var wants []links.Want
	for _, link := range r.plan.Links {
		wants = append(wants, links.Want{Target: link.Target, Path: config.ExpandHome(link.Target, r.env.Home), Source: link.Source})
	}
	return wants
}

func (r *run) generatedWants(outcomes []generated.Outcome) []links.Want {
	var wants []links.Want
	for _, o := range outcomes {
		out := filepath.Join(r.env.Repo, generated.OutDir, o.Name)
		pending := o.Write || o.Adopt != ""
		if !pending && !links.Exists(out) {
			continue
		}
		wants = append(wants, links.Want{
			Target: o.Target, Path: config.ExpandHome(o.Target, r.env.Home), Source: generated.OutDir + "/" + o.Name,
			Pending: pending && r.opts.DryRun, Moved: o.Adopt != "",
		})
	}
	return wants
}

// links plans links and executes them unless this is a dry run. Only a run that cleans removes
// dead links from the config's clean folders.
func (r *run) links(wants []links.Want, clean bool, recorded []state.Link) []links.Result {
	var dirs []string
	for _, dir := range r.plan.Clean {
		if clean {
			dirs = append(dirs, config.ExpandHome(dir, r.env.Home))
		}
	}
	entries := links.Plan(links.Input{Home: r.env.Home, Repo: r.env.Repo, Want: wants, Clean: dirs, Recorded: recorded})
	var results []links.Result
	if r.opts.DryRun {
		for _, e := range entries {
			results = append(results, links.Result{Entry: e})
		}
	} else {
		results = links.Execute(entries, r.confirm())
	}
	r.reportLinks(results)
	return results
}

func (r *run) confirm() links.Confirm {
	if r.opts.Unattended || r.env.Prompter == nil {
		return nil
	}
	return func(e links.Entry) (bool, error) {
		return r.env.Prompter.Confirm(r.ctx, e.Target+" is a real file where a link to the repo belongs. Replace it? [y/N] ")
	}
}

func (r *run) reportLinks(results []links.Result) {
	inPlace, notOurs := 0, 0
	ours := map[string]bool{}
	for _, link := range links.Made(results, r.before.Links) {
		ours[link.Path] = true
	}
	for _, result := range results {
		if result.Action == links.InPlace {
			inPlace++
			if !ours[result.Path] {
				notOurs++
			}
			continue
		}
		level, text := describeLink(result, r.opts.DryRun)
		if result.Err != nil {
			level, text = Fail, fmt.Sprintf("%s: %v", text, result.Err)
		}
		// A dry run cannot know whether someone at the terminal agrees to replace a real file.
		if result.Failed() && (!r.opts.DryRun || result.Action != links.InTheWay) {
			level = Fail
			r.linkFailed = true
			r.fail(result.Target)
		}
		r.print(level, "link", result.Target+": "+text)
	}
	text := fmt.Sprintf("%d in place", inPlace)
	if notOurs > 0 {
		text += fmt.Sprintf(", %d of them made outside aqt-rig, which never removes them", notOurs)
	}
	r.print(OK, "links", text)
}

func describeLink(result links.Result, dryRun bool) (Level, string) {
	switch result.Action {
	case links.Create:
		return OK, would(dryRun, "would be created", "created")
	case links.Relink:
		return OK, would(dryRun, "would be pointed at the repo again", "pointed at the repo again")
	case links.InTheWay:
		if result.Replaced {
			return OK, "real file replaced with a link"
		}
		return Warn, "a real file is in the way, kept; apply in a terminal asks to replace it"
	case links.SourceMissing:
		return Fail, "its source is missing from the repo"
	case links.RemoveDead:
		return OK, would(dryRun, "dead link would be removed", "dead link removed")
	case links.RemoveStale:
		return OK, would(dryRun, "no longer in the profile, would be removed", "no longer in the profile, removed")
	case links.InPlace:
		return OK, "in place"
	}
	return Fail, "unknown action"
}

func (r *run) skills() {
	plan, err := skills.Load(r.env.Home, r.env.Repo, r.env.Getenv)
	if err != nil {
		r.print(Fail, "skills", err.Error())
		r.fail("skills")
		return
	}
	if !r.opts.DryRun {
		for _, err := range skills.Execute(plan) {
			r.print(Fail, "skills", err.Error())
			r.fail("skills")
		}
	}
	for _, agent := range plan.Agents {
		r.reportAgent(agent)
	}
	if s := plan.Synced; s != nil {
		if s.Blocked {
			r.print(Warn, "skills", fmt.Sprintf("%s was not moved: %s already exists", s.From, s.To))
		} else {
			r.print(OK, "skills", fmt.Sprintf("%s %s %s", s.From, would(r.opts.DryRun, "would move to", "moved to"), s.To))
		}
	}
}

func (r *run) reportAgent(agent skills.Agent) {
	if agent.Blocked {
		r.print(Fail, "skills", agent.Name+": "+agent.Dir+" links somewhere else; no skill linked")
		r.fail("skills")
		return
	}
	counts := map[skills.Status]int{}
	var notLinked []string
	for _, s := range agent.Skills {
		counts[s.Status]++
		switch s.Status {
		case skills.CommandMissing:
			notLinked = append(notLinked, fmt.Sprintf("%s (command %s not on the tool path)", s.Name, s.Command))
		case skills.InTheWay:
			notLinked = append(notLinked, s.Name+" (a real folder is in the way)")
			r.fail("skill " + agent.Name + "/" + s.Name)
		case skills.Link, skills.Linked, skills.Excluded:
		}
	}
	text := fmt.Sprintf("%s: %d linked", agent.Name, counts[skills.Linked])
	if n := counts[skills.Link]; n > 0 {
		text += fmt.Sprintf(", %d %s", n, would(r.opts.DryRun, "to link", "newly linked"))
	}
	if n := len(agent.Removals); n > 0 {
		text += fmt.Sprintf(", %d stale %s", n, would(r.opts.DryRun, "to remove", "removed"))
	}
	if agent.FolderLink {
		text += ", the folder link " + would(r.opts.DryRun, "becomes", "became") + " a folder"
	}
	r.print(OK, "skills", text)
	if len(notLinked) > 0 {
		level := Info
		if counts[skills.InTheWay] > 0 {
			level = Warn
		}
		r.print(level, "skills", agent.Name+": not linked: "+strings.Join(notLinked, ", "))
	}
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
