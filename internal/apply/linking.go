package apply

import (
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"github.com/Aquitano/aqt-rig/internal/config"
	"github.com/Aquitano/aqt-rig/internal/links"
	"github.com/Aquitano/aqt-rig/internal/names"
	"github.com/Aquitano/aqt-rig/internal/skills"
	"github.com/Aquitano/aqt-rig/internal/state"
)

func (r *run) configWants() []links.Want {
	var wants []links.Want
	for _, link := range r.plan.Links {
		wants = append(wants, links.Want{Target: link.Target, Path: config.ExpandHome(link.Target, r.env.Home), Source: link.Source})
	}
	return wants
}

// skillPlan decides which skill goes to which agent and removes the links of skills an agent
// no longer gets. It is nil when the plan cannot be read.
func (r *run) skillPlan() *skills.Plan {
	plan, err := skills.Load(r.env.Home, r.env.Repo, r.env.Getenv)
	if err != nil {
		r.print(Fail, "skills", err.Error())
		r.fail("skills")
		return nil
	}
	if !r.opts.DryRun {
		for _, err := range slices.Concat(skills.Retire(r.before.Skills, plan, r.env.Home, r.env.Repo), skills.Prune(plan)) {
			r.print(Fail, "skills", err.Error())
			r.fail("skills")
		}
		layout := plan.Layout(r.env.Repo)
		r.layout = &layout
	}
	return &plan
}

// planLinks plans links. Only a run that cleans removes dead links from the config's clean
// folders.
func (r *run) planLinks(wants []links.Want, clean bool, recorded []state.Link) []links.Entry {
	var dirs []string
	for _, dir := range r.plan.Clean {
		if clean {
			dirs = append(dirs, config.ExpandHome(dir, r.env.Home))
		}
	}
	return links.Plan(links.Input{Home: r.env.Home, Repo: r.env.Repo, Want: wants, Clean: dirs, Recorded: recorded, Store: r.store})
}

// executeLinks carries out the plan unless this is a dry run.
func (r *run) executeLinks(entries []links.Entry, replace bool) []links.Result {
	if r.opts.DryRun {
		results := make([]links.Result, 0, len(entries))
		for _, e := range entries {
			results = append(results, links.Result{Entry: e, Err: links.Refused(e)})
		}
		return results
	}
	return links.Execute(entries, replace)
}

// replaceInTheWay asks once, at a terminal, whether to replace everything in the way.
func (r *run) replaceInTheWay(inTheWay []links.Entry) bool {
	if len(inTheWay) == 0 || r.opts.DryRun {
		return false
	}
	if r.opts.ReplaceInTheWay {
		return true
	}
	if r.opts.Unattended || r.env.Prompter == nil {
		return false
	}
	var moved, others []string
	for _, e := range inTheWay {
		if isReal(e.Found) {
			moved = append(moved, fmt.Sprintf("%s (%s)", e.Target, e.Found))
		} else {
			others = append(others, fmt.Sprintf("%s (%s)", e.Target, e.Found))
		}
	}
	question := fmt.Sprintf("%s in the way: %s. ", count(len(inTheWay), "path is", "paths are"), names.List(append(moved, others...)))
	if len(moved) > 0 {
		// Every real file and folder a yes moves is named, however many there are.
		question += fmt.Sprintf("Replacing moves %s aside to a .pre-aqt-rig path: %s. ", count(len(moved), "real file or folder", "real files and folders"), strings.Join(moved, ", "))
	}
	if len(inTheWay) == 1 {
		question += "Replace it? [y/N] "
	} else {
		question += "Replace them all? [y/N] "
	}
	replace, err := r.env.Prompter.Confirm(r.ctx, question)
	if err != nil {
		r.print(Warn, "links", "no answer, nothing in the way replaced: "+err.Error())
	}
	return replace && err == nil
}

// splitSkills parts link results into the config's links and the skill links.
func splitSkills(results []links.Result, plan *skills.Plan) (files []links.Result, skillLinks map[string]links.Result) {
	isSkill := map[string]bool{}
	if plan != nil {
		for _, want := range plan.Wants("") {
			isSkill[filepath.Clean(want.Path)] = true
		}
	}
	skillLinks = map[string]links.Result{}
	for _, result := range results {
		if isSkill[result.Path] {
			skillLinks[result.Path] = result
		} else {
			files = append(files, result)
		}
	}
	return files, skillLinks
}

func (r *run) reportLinks(results []links.Result) {
	inPlace, notOurs, copies := 0, 0, 0
	ours := map[string]bool{}
	for _, link := range links.Made(results, r.before.Links) {
		ours[link.Path] = true
	}
	for _, result := range results {
		copyInStep := result.Action == links.KeepCopy && result.Change == links.CopyInStep && result.Err == nil
		if result.Action != links.InPlace && !copyInStep {
			r.reportLink(result)
			continue
		}
		inPlace++
		if copyInStep {
			copies++
		}
		if !ours[result.Path] {
			notOurs++
		}
	}
	text := fmt.Sprintf("%d in place", inPlace)
	if notOurs > 0 {
		text += fmt.Sprintf(", %d of them made outside aqt-rig, which never removes them", notOurs)
	}
	if copies > 0 {
		text += fmt.Sprintf(", %s, since Windows refused file links", count(copies, "of them is a copy", "of them are copies"))
	}
	r.print(OK, "links", text)
}

func (r *run) reportLink(result links.Result) {
	level, text := describeLink(result, r.opts.DryRun)
	if result.Action == links.InTheWay && !result.Replaced {
		r.report.InTheWay = append(r.report.InTheWay, result.Path)
	}
	if result.Copied {
		text += "; Windows refused the link, so it is a copy that apply keeps in step"
	}
	if result.Moved != "" {
		text += "; it moved to " + skills.Display(result.Moved, r.env.Home)
	}
	switch {
	case errors.Is(result.Err, links.ErrInRepo):
		level, text = Fail, links.ErrInRepo.Error()
	case result.Err != nil:
		level, text = Fail, fmt.Sprintf("%s: %v", text, result.Err)
	}
	if result.Failed() {
		level = Fail
		r.linkFailed = true
		r.fail(result.Target)
	}
	r.print(level, "link", result.Target+": "+text)
}

func describeLink(result links.Result, dryRun bool) (Level, string) {
	switch result.Action {
	case links.Create:
		return OK, would(dryRun, "would be created", "created")
	case links.Relink:
		return OK, would(dryRun, "would be pointed at the repo again", "pointed at the repo again")
	case links.InTheWay:
		if result.Replaced {
			return OK, result.Found.String() + " was in the way, replaced with a link"
		}
		return Warn, result.Found.String() + " is in the way, kept; apply in a terminal asks to replace it"
	case links.SourceMissing:
		return Fail, "its source is missing from the repo"
	case links.RemoveDead:
		return OK, would(dryRun, "dead link would be removed", "dead link removed")
	case links.RemoveStale:
		return OK, would(dryRun, "no longer in the profile, would be removed", "no longer in the profile, removed")
	case links.KeepCopy:
		return describeCopy(result.Change, dryRun)
	case links.RemoveCopy:
		if result.Kept {
			return Info, "no longer in the profile; its copy changed here, so it stays as your file"
		}
		return OK, would(dryRun, "no longer in the profile, its copy would be removed unless it changed here", "no longer in the profile, copy removed")
	case links.InPlace:
		return OK, "in place"
	}
	return Fail, "unknown action"
}

func (r *run) reportSkills(plan *skills.Plan, results map[string]links.Result) {
	if plan == nil {
		return
	}
	for _, agent := range plan.Agents {
		r.reportAgent(agent, results)
	}
}

// agentLinks is what happened to one agent's skill links.
type agentLinks struct {
	linked, newly, moved int
	inTheWay, notLinked  []string
}

func (r *run) countAgent(agent skills.Agent, results map[string]links.Result) agentLinks {
	var c agentLinks
	for _, s := range agent.Skills {
		switch s.Status {
		case skills.CommandMissing:
			c.notLinked = append(c.notLinked, fmt.Sprintf("%s (command %s not on the tool path)", s.Name, s.Command))
			continue
		case skills.Excluded:
			continue
		case skills.Link:
		}
		result := results[filepath.Clean(s.Path)]
		switch {
		case result.Err != nil:
			r.print(Fail, "skills", fmt.Sprintf("%s/%s: %v", agent.Name, s.Name, result.Err))
			r.fail("skill " + agent.Name + "/" + s.Name)
		case result.Action == links.InPlace:
			c.linked++
		case result.Action == links.InTheWay && !result.Replaced:
			r.report.InTheWay = append(r.report.InTheWay, result.Path)
			named := fmt.Sprintf("%s (%s)", s.Name, result.Found)
			if isReal(result.Found) {
				c.inTheWay = append([]string{named}, c.inTheWay...)
			} else {
				c.inTheWay = append(c.inTheWay, named)
			}
		case result.Action == links.SourceMissing:
		default:
			c.newly++
		}
		if result.Moved != "" {
			c.moved++
		}
	}
	return c
}

func (r *run) reportAgent(agent skills.Agent, results map[string]links.Result) {
	if agent.Blocked {
		r.print(Fail, "skills", fmt.Sprintf("%s: %s is a link to %s, not a folder; no skill linked", agent.Name, agent.Dir, agent.LinkTarget))
		r.fail("skills")
		return
	}
	c := r.countAgent(agent, results)
	text := fmt.Sprintf("%s: %d linked", agent.Name, c.linked)
	if c.newly > 0 {
		text += fmt.Sprintf(", %d %s", c.newly, would(r.opts.DryRun, "to link", "newly linked"))
	}
	if n := len(agent.Removals); n > 0 {
		text += fmt.Sprintf(", %d stale %s", n, would(r.opts.DryRun, "to remove", "removed"))
	}
	r.print(OK, "skills", text)
	if len(c.inTheWay) > 0 {
		r.print(Warn, "skills", agent.Name+": in the way, kept: "+names.List(c.inTheWay)+"; apply in a terminal asks to replace them")
	}
	if c.moved > 0 {
		r.print(Info, "skills", fmt.Sprintf("%s: %d in the way moved to %s", agent.Name, c.moved, skills.Display(agent.Dir+".pre-aqt-rig", r.env.Home)))
	}
	if len(c.notLinked) > 0 {
		r.print(Info, "skills", agent.Name+": not linked: "+names.List(c.notLinked))
	}
}

// isReal says whether what was found is a real file or folder, which a yes moves aside. Lists name
// those first, so a short list never hides one.
func isReal(found links.Found) bool {
	return found.Kind == links.RealFile || found.Kind == links.RealFolder
}

func count(n int, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return fmt.Sprintf("%d %s", n, many)
}

func describeCopy(change links.CopyChange, dryRun bool) (Level, string) {
	switch change {
	case links.CopyInStep:
		return OK, "a copy, in step with the repo"
	case links.FromRepo:
		return OK, would(dryRun, "changed in the repo, the copy would be updated", "changed in the repo, copy updated")
	case links.ToRepo:
		return OK, would(dryRun, "the copy changed here and would be written into the repo", "the copy changed here and was written into the repo; commit it there")
	case links.BothChanged:
		return Warn, "the copy and the repo both changed, kept both; make them match and the next apply keeps them in step"
	}
	return Fail, "unknown change"
}
