package apply

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/Aquitano/aqt-rig/internal/config"
	"github.com/Aquitano/aqt-rig/internal/generated"
	"github.com/Aquitano/aqt-rig/internal/git"
	"github.com/Aquitano/aqt-rig/internal/links"
	"github.com/Aquitano/aqt-rig/internal/skills"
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

func (r *run) generated(plan config.Plan, variables map[string]string, overwrite map[string]bool) []generated.Outcome {
	recorded := map[string]bool{}
	for _, link := range r.before.Links {
		recorded[link.Path] = true
	}
	env := generated.Env{Repo: r.env.Repo, Home: r.env.Home, Store: r.store, Variables: variables, Overwrite: overwrite, Recorded: recorded}
	outcomes := generated.Plan(env, generated.Files(plan))
	if !r.opts.DryRun {
		outcomes = generated.Execute(r.env.Repo, r.store, outcomes)
	}
	for _, o := range outcomes {
		level, text := describeFile(o, r.opts.DryRun)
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

func describeFile(o generated.Outcome, dryRun bool) (Level, string) {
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
	case generated.NeedsValues:
		return Fail, "waits for " + joined(o.Missing) + "; run aqt-rig apply in a terminal or add them to secrets.yaml"
	case generated.BrokenTemplate:
		return Fail, "the template cannot render"
	}
	return Fail, "unknown state"
}

// links plans the config's links and the generated files' links together, and executes them
// unless this is a dry run. It reports whether any link failed.
func (r *run) links(plan config.Plan, outcomes []generated.Outcome) ([]links.Result, bool) {
	var wants []links.Want
	for _, link := range plan.Links {
		wants = append(wants, links.Want{Target: link.Target, Path: config.ExpandHome(link.Target, r.env.Home), Source: link.Source})
	}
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
	var clean []string
	for _, dir := range plan.Clean {
		clean = append(clean, config.ExpandHome(dir, r.env.Home))
	}
	entries := links.Plan(links.Input{Home: r.env.Home, Repo: r.env.Repo, Want: wants, Clean: clean, Recorded: r.before.Links})
	var results []links.Result
	if r.opts.DryRun {
		for _, e := range entries {
			results = append(results, links.Result{Entry: e})
		}
	} else {
		results = links.Execute(entries, r.confirm())
	}
	return results, r.reportLinks(results)
}

func (r *run) confirm() links.Confirm {
	if r.opts.Unattended || r.env.Prompter == nil {
		return nil
	}
	return func(e links.Entry) (bool, error) {
		return r.env.Prompter.Confirm(e.Target + " is a real file where a link to the repo belongs. Replace it? [y/N] ")
	}
}

func (r *run) reportLinks(results []links.Result) bool {
	failed := false
	inPlace, unrecorded := 0, 0
	recorded := map[string]bool{}
	for _, link := range r.before.Links {
		recorded[link.Path] = true
	}
	for _, result := range results {
		if result.Action == links.InPlace {
			inPlace++
			if !recorded[result.Path] {
				unrecorded++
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
			failed = true
			r.fail(result.Target)
		}
		r.print(level, "link", result.Target+": "+text)
	}
	text := fmt.Sprintf("%d in place", inPlace)
	if unrecorded > 0 {
		text += fmt.Sprintf(", %d of them %s", unrecorded, would(r.opts.DryRun, "not recorded yet; apply records them", "recorded now"))
	}
	r.print(OK, "links", text)
	return failed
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
	profiles, err := skills.LoadProfiles(r.env.Repo)
	if errors.Is(err, os.ErrNotExist) {
		return
	}
	var plan skills.Plan
	if err == nil {
		plan, err = skills.MakePlan(r.env.Home, r.env.Repo, profiles, func(command string) bool {
			return steps.LookPath(command, steps.ToolPath(r.env.Home, r.env.Getenv), r.env.Getenv)
		})
	}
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

// ownSkills reminds the owner of own skills with uncommitted changes, which sync pushes.
// Without git or rig.yaml there is nothing to remind of.
func (r *run) ownSkills() {
	rig, err := config.LoadRig(r.env.Repo)
	if err != nil {
		return
	}
	copied, err := config.CopiedSkills(r.env.Repo, rig)
	if err != nil {
		return
	}
	uncommitted, err := git.Uncommitted(r.ctx, r.env.Repo)
	if err != nil {
		return
	}
	own := map[string]bool{}
	for path := range uncommitted {
		for _, scope := range rig.Sync.Commit {
			rest, inScope := strings.CutPrefix(path, strings.TrimSuffix(scope, "/")+"/")
			name, _, inSkill := strings.Cut(rest, "/")
			if inScope && inSkill && !copied[name] {
				own[name] = true
			}
		}
	}
	if len(own) > 0 {
		r.print(Info, "skills", fmt.Sprintf("%d own skills not committed; aqt-rig sync pushes them", len(own)))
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
