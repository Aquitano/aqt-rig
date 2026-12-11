package apply

import (
	"cmp"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"github.com/Aquitano/aqt-rig/internal/config"
	"github.com/Aquitano/aqt-rig/internal/generated"
	"github.com/Aquitano/aqt-rig/internal/links"
	"github.com/Aquitano/aqt-rig/internal/names"
	"github.com/Aquitano/aqt-rig/internal/skills"
	"github.com/Aquitano/aqt-rig/internal/state"
)

// skillPlan decides which skill goes to which agent and removes the links of skills an agent
// no longer gets. It is nil when the plan cannot be read.
func (r *run) skillPlan() *skills.Plan {
	plan := r.loadSkills()
	if plan != nil && !r.opts.DryRun {
		retired, retireErrs := skills.Retire(r.skillsInHome(), *plan, r.env.Home, r.env.Repo)
		pruned, pruneErrs := skills.Prune(*plan)
		for _, err := range slices.Concat(retireErrs, pruneErrs) {
			r.print(Fail, "skills", err.Error())
			r.fail("skills")
		}
		for _, path := range slices.Concat(retired, pruned) {
			r.changes.Skills = append(r.changes.Skills, state.SkillChange{Action: state.SkillUnlinked, Agent: agentOf(*plan, path), Skill: filepath.Base(path), Path: path})
		}
		r.retired = retired
		layout := plan.Layout(r.env.Repo)
		r.layout = &layout
	}
	return plan
}

// skillsInHome is the recorded skill layout without the agent folders outside the home folder,
// which were recorded for another home and are forgotten without looking at them.
func (r *run) skillsInHome() *state.SkillLayout {
	if r.before.Skills == nil {
		return nil
	}
	layout := *r.before.Skills
	layout.Dirs = slices.DeleteFunc(slices.Clone(layout.Dirs), func(dir string) bool {
		if links.InHome(dir, r.env.Home) {
			return false
		}
		r.print(Info, "skills", dir+": recorded outside this home folder, so aqt-rig forgets it and changes nothing there")
		return true
	})
	return &layout
}

// heldSkillPlan is the skill plan of a run that holds back. The checkout's skills folders, their
// selection and their source may be a draft, so it links only the skills the last apply gave each
// folder it recorded, from the source it recorded, and removes no link and records no layout.
func (r *run) heldSkillPlan() *skills.Plan {
	plan := r.loadSkills()
	if plan == nil {
		return nil
	}
	source := plan.Layout(r.env.Repo).Source
	recorded := r.before.Skills
	if recorded == nil || !links.SamePath(links.Canonical(recorded.Source), source) {
		recorded = &state.SkillLayout{}
	}
	plan.Agents = slices.DeleteFunc(plan.Agents, func(agent skills.Agent) bool {
		return !slices.ContainsFunc(recorded.Dirs, func(dir string) bool { return links.SamePath(dir, agent.Dir) })
	})
	for i := range plan.Agents {
		plan.Agents[i].Removals = nil
		limitHeldAgent(plan.Agents[i], recorded.Selected, source)
	}
	return plan
}

// limitHeldAgent restricts agent to the skills the last apply selected, or when the state predates
// Selected, to the links already in place from source so the run links nothing new and still counts
// what is linked.
func limitHeldAgent(agent skills.Agent, recorded map[string][]string, source string) {
	if recorded == nil {
		for i, skill := range agent.Skills {
			target, isLink := links.Target(skill.Path)
			if isLink && links.SamePath(target, filepath.Join(source, skill.Name)) {
				agent.Skills[i].Status = skills.Link
			} else {
				agent.Skills[i].Status = skills.Excluded
			}
		}
		return
	}
	var selected []string
	for dir, names := range recorded {
		if links.SamePath(dir, agent.Dir) {
			selected = names
		}
	}
	for i, skill := range agent.Skills {
		switch {
		case !slices.Contains(selected, skill.Name):
			agent.Skills[i].Status = skills.Excluded
		case skill.Status == skills.Excluded && skill.Command != "":
			agent.Skills[i].Status = skills.CommandMissing
		case skill.Status == skills.Excluded:
			agent.Skills[i].Status = skills.Link
		}
	}
}

func (r *run) loadSkills() *skills.Plan {
	plan, err := skills.Load(r.env.Home, r.env.Repo, r.env.Profile, r.env.Getenv)
	if err != nil {
		r.print(Fail, "skills", err.Error())
		r.fail("skills")
		return nil
	}
	return &plan
}

// agentOf names the agent whose skills folder holds path, or none.
func agentOf(plan skills.Plan, path string) string {
	for _, agent := range plan.Agents {
		if links.SamePath(agent.Dir, filepath.Dir(path)) {
			return agent.Name
		}
	}
	return ""
}

// planLinks plans links, and the removal of recorded links the profile no longer asks for.
func (r *run) planLinks(wants []links.Want, recorded []state.Link) []links.Entry {
	entries := links.Plan(links.Input{Home: r.env.Home, Repo: r.env.Repo, Want: wants, Recorded: recorded})
	for i, e := range entries {
		restore, released := r.afterRelease[e.Path]
		if !released || e.Action != links.InTheWay && e.Action != links.Create {
			continue
		}
		found, err := restore.Inspect(r.env.Home)
		if err != nil {
			r.unsettled[e.Path] = true
			continue
		}
		entries[i].Found, entries[i].Action = found, links.InTheWay
		if found.Kind == links.Nothing {
			entries[i].Action = links.Create
		}
	}
	return entries
}

// skillWants are the skill links as they stand before the calls run, for the one question
// about what is in the way. Which skill an agent gets is decided again after the calls.
func (r *run) skillWants() []links.Want {
	plan, err := skills.Load(r.env.Home, r.env.Repo, r.env.Profile, r.env.Getenv)
	if err != nil {
		return nil
	}
	return plan.Wants(r.env.Home)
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
func (r *run) replaceInTheWay(inTheWay []links.Entry, values []generated.Question) bool {
	if len(inTheWay)+len(values) == 0 || r.opts.DryRun {
		return false
	}
	if r.opts.ReplaceInTheWay {
		return true
	}
	if r.opts.Unattended || r.env.Prompter == nil {
		return false
	}
	replace, err := r.env.Prompter.Confirm(r.ctx, question(inTheWay, values))
	if err != nil {
		r.print(Warn, "links", "no answer, nothing in the way replaced: "+err.Error())
	}
	return replace && err == nil
}

// question is the one question: everything in the way, every real file and folder a yes moves,
// and every value a yes replaces, by its key and never its value.
func question(inTheWay []links.Entry, values []generated.Question) string {
	var moved, others, kept []string
	for _, e := range inTheWay {
		if isReal(e.Found) {
			moved = append(moved, fmt.Sprintf("%s (%s)", e.Target, e.Found))
		} else {
			others = append(others, fmt.Sprintf("%s (%s)", e.Target, e.Found))
		}
	}
	for _, q := range values {
		if len(q.Path) == 0 {
			kept = append(kept, q.Target+" (its content)")
		} else {
			kept = append(kept, fmt.Sprintf("%s %s", q.Target, q.Path))
		}
	}
	n := len(inTheWay) + len(values)
	one, many := "path is", "paths are"
	switch {
	case len(inTheWay) == 0:
		one, many = "value is", "values are"
	case len(values) > 0:
		many = "paths and values are"
	}
	text := fmt.Sprintf("%s in the way: %s. ", count(n, one, many), names.List(slices.Concat(moved, kept, others)))
	if len(moved) > 0 {
		// Every real file and folder a yes moves is named, however many there are.
		text += fmt.Sprintf("Replacing moves %s aside to a .pre-aqt-rig path: %s. ", count(len(moved), "real file or folder", "real files and folders"), strings.Join(moved, ", "))
	}
	if len(kept) > 0 {
		text += "Replacing keeps the old " + plural(len(kept), "value and gives it back when its line is removed: ", "values and gives each back when its line is removed: ") + strings.Join(kept, ", ") + ". "
	}
	return text + plural(n, "Replace it? [y/N] ", "Replace them all? [y/N] ")
}

// skillLinks are the results of the skill links among results, by path.
func skillLinks(results []links.Result, plan *skills.Plan) map[string]links.Result {
	isSkill := map[string]bool{}
	if plan != nil {
		for _, want := range plan.Wants("") {
			isSkill[filepath.Clean(want.Path)] = true
		}
	}
	found := map[string]links.Result{}
	for _, result := range results {
		if isSkill[result.Path] {
			found[result.Path] = result
		}
	}
	return found
}

// reportLink prints what became of one link, and counts the links in place, those the run made
// included.
func (r *run) reportLink(result links.Result) {
	change, changed := result.Change()
	if changed {
		r.changes.Links = append(r.changes.Links, change)
	}
	if result.Action == links.InPlace || changed && change.Action == state.LinkMade && !r.opts.DryRun {
		r.inPlace++
	}
	if result.Action == links.InPlace {
		return
	}
	level, text := describeLink(result, r.opts.DryRun)
	if result.Restore != "" {
		text += "; " + r.restored(result.Restore, result.Action == links.Forget, result.Restored, result.CopyGone)
	}
	if result.Action == links.InTheWay && !result.Replaced {
		r.report.InTheWay = append(r.report.InTheWay, result.Path)
	}
	if result.Moved != "" {
		text += "; it moved to " + skills.Display(result.Moved, r.env.Home)
	}
	if result.Err != nil {
		level, text = Fail, failText(text, result.Err)
	}
	if result.Action == links.SourceMissing {
		text = r.plan.SourceMissing(r.sourceOf(result))
	}
	if result.Failed() {
		level = Fail
		r.fail(result.Target)
	}
	r.print(level, "link", result.Target+": "+text)
}

// failText is the line for an error that has its own words, or text with the error after it.
func failText(text string, err error) string {
	var onTheWay *links.LinkOnTheWayError
	var exposed config.ExposedError
	switch {
	case errors.As(err, &exposed):
		return exposed.Error()
	case errors.Is(err, links.ErrInRepo):
		return links.ErrInRepo.Error()
	case errors.As(err, &onTheWay):
		return onTheWay.Error()
	case errors.Is(err, links.ErrNetworkFolder):
		return links.ErrNetworkFolder.Error()
	}
	return fmt.Sprintf("%s: %v", text, err)
}

// restored says what became of the real file or folder a removed link or file had replaced. stays
// says its target holds the owner's, so a dry run does not say it would move back, nor of a copy
// outside the home folder, which never moves back.
func (r *run) restored(restore string, stays, restored, gone bool) string {
	copyOf := skills.Display(restore, r.env.Home)
	switch {
	case r.opts.DryRun && !stays && links.InHome(restore, r.env.Home):
		return "what it replaced would move back from " + copyOf
	case restored:
		return "what it replaced moved back from " + copyOf
	case gone:
		return "what it replaced was moved to " + copyOf + ", which is gone, so nothing came back"
	}
	return "what it replaced stays at " + copyOf
}

// sourceOf is the source of the link as rig.ts wrote it.
func (r *run) sourceOf(result links.Result) string {
	for _, c := range r.plan.Of(config.LinkCall) {
		if c.Target == result.Target {
			return c.Source
		}
	}
	return result.Target
}

// reportLinkCount prints how many links are in place.
func (r *run) reportLinkCount() {
	r.print(OK, "links", fmt.Sprintf("%d in place", r.inPlace))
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
	case links.MoveBack:
		return OK, "no longer in the profile, and nothing is at its path"
	case links.Forget:
		return Info, "no longer in the profile, and what is at its path is not the link aqt-rig put there, so it stays and aqt-rig forgets it"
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
	r.reportUnlinked(*plan)
}

func (r *run) reportUnlinked(plan skills.Plan) {
	var order []string
	counts := map[string]int{}
	for _, path := range r.retired {
		who := cmp.Or(agentOf(plan, path), skills.Display(filepath.Dir(path), r.env.Home))
		if counts[who] == 0 {
			order = append(order, who)
		}
		counts[who]++
	}
	for _, who := range order {
		r.print(OK, "skills", fmt.Sprintf("%s: %d unlinked", who, counts[who]))
	}
}

// agentLinks is what happened to one agent's skill links.
type agentLinks struct {
	linked, newly, moved int
	inTheWay, notLinked  []string
}

func (r *run) skillChanged(agent, skill string, result links.Result) {
	change, ok := result.Change()
	if !ok {
		return
	}
	action := state.SkillLinked
	if change.Action == state.LinkRemoved {
		action = state.SkillUnlinked
	}
	r.changes.Skills = append(r.changes.Skills, state.SkillChange{Action: action, Agent: agent, Skill: skill, Path: change.Path, MovedTo: change.MovedTo})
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
		result, found := results[filepath.Clean(s.Path)]
		if found {
			r.skillChanged(agent.Name, s.Name, result)
		}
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

func plural(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}

func count(n int, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return fmt.Sprintf("%d %s", n, many)
}
