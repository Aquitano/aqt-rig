package apply

import (
	"cmp"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"github.com/Aquitano/aqt-rig/internal/config"
	"github.com/Aquitano/aqt-rig/internal/engine"
	"github.com/Aquitano/aqt-rig/internal/generated"
	"github.com/Aquitano/aqt-rig/internal/links"
	"github.com/Aquitano/aqt-rig/internal/names"
	"github.com/Aquitano/aqt-rig/internal/skills"
	"github.com/Aquitano/aqt-rig/internal/state"
)

// heldSkillRecords are the skill records the plan decides, and those that stay as they are (see
// skills.Plan.Hold). A folder that leads out of the home folder fails the run.
func (r *run) heldSkillRecords(plan skills.Plan) (decided, held []state.Link) {
	decided, held, out := plan.Hold(r.skillRecords, r.env.Home)
	for _, dir := range out {
		r.item(Item{Kind: KindSkillsFolder, Target: links.Display(dir, r.env.Home), Path: dir, Action: ActionFail, Reason: ReasonOutsideHome})
		r.print(Fail, "skills", links.Display(dir, r.env.Home)+": leads out of the home folder through a link, so aqt-rig changes nothing in it; make the link on its way lead into the home folder, or remove by hand the skill links aqt-rig made there and move back what they replaced")
		r.fail("skills")
	}
	return decided, held
}

// claimSkillLinks saves, before any is made, the records of the skill links made where nothing is
// and of those a yes puts in place of what is in the way, so a run cut off after it made one still
// knows it is its own. A link that replaces one aqt-rig recorded is left out, since that record
// names the source of the link still there until it is replaced, and so is one Execute refuses.
// When the records cannot be saved, none of those links is made, and each fails.
func (r *run) claimSkillLinks(asked, others []links.Entry) (claimed, rest []links.Entry) {
	if r.opts.DryRun {
		return asked, others
	}
	made := func(e links.Entry) bool { return e.Action == links.Create && links.Refused(e) == nil }
	claims := slices.Clone(asked)
	for i := range claims {
		if isReal(claims[i].Found) {
			claims[i].Backup = links.FreeBackup(claims[i].Backup)
		}
	}
	for _, e := range others {
		if made(e) {
			claims = append(claims, e)
		}
	}
	if len(claims) == 0 {
		return asked, others
	}
	if err := r.claimLinks(func(st *state.State) *[]state.Link { return &st.SkillLinks }, claims...); err != nil {
		for _, e := range claims {
			r.item(Item{Kind: KindSkill, Target: e.Target, Path: e.Path, Action: ActionFail, Reason: ReasonError})
			r.print(Fail, "skills", fmt.Sprintf("%s: nothing linked or replaced, the record of the link could not be saved: %v", e.Target, err))
			r.fail(e.Target)
		}
		return nil, slices.DeleteFunc(slices.Clone(others), made)
	}
	reached(engine.Claimed)
	return claims[:len(asked)], others
}

func (r *run) loadSkills() *skills.Plan {
	plan, err := skills.Load(r.env.Home, r.env.Repo, r.env.Profile, r.env.Getenv)
	if err != nil {
		r.gap(GapSkillsUnread)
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
func (r *run) planLinks(in links.Input) []links.Entry {
	in.Home, in.Repo = r.env.Home, r.env.Repo
	entries := links.Plan(in)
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
	results := links.Execute(entries, replace)
	for _, result := range results {
		if result.Cleanup != nil {
			r.print(Warn, "link", result.Target+": linked, but the old link moved aside is left behind: "+result.Cleanup.Error())
		}
	}
	return results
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
	keyed := false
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
			keyed = true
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
	if keyed {
		text += "Removing a JSON or TOML setting later leaves its current value in place. "
	}
	return text + plural(n, "Replace it? [y/N] ", "Replace them all? [y/N] ")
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
	r.item(linkItem(KindLink, result))
	if result.Action == links.InPlace {
		return
	}
	level, text := r.linkLine(result)
	if result.Action == links.InTheWay && !result.Replaced {
		r.report.InTheWay = append(r.report.InTheWay, result.Path)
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

// linkLine is what the output says about a link that is not in place.
func (r *run) linkLine(result links.Result) (Level, string) {
	level, text := describeLink(result, r.opts.DryRun)
	if result.Restore != "" {
		text += "; " + r.restored(result.Restore, result.Action == links.Forget, result.Restored, result.CopyGone)
	}
	if result.Moved != "" {
		text += "; it moved to " + links.Display(result.Moved, r.env.Home)
	}
	if result.Err != nil {
		level, text = Fail, failText(text, result.Err)
	}
	return level, text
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
	copyOf := links.Display(restore, r.env.Home)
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
		if result.Replaced && result.Err != nil {
			return Fail, result.Found.String() + " is in the way, kept, since the link cannot be made"
		}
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

// reportSkills prints what became of the skill links of each agent, and how many recorded ones
// each folder lost.
func (r *run) reportSkills(plan skills.Plan, results []links.Result) {
	wanted := map[string]links.Result{}
	unlinked := map[string]int{}
	var folders []string
	for _, result := range results {
		if result.Action != links.RemoveStale && result.Action != links.Forget && result.Action != links.MoveBack {
			wanted[result.Path] = result
			continue
		}
		agent := agentOf(plan, result.Path)
		if !r.reportReleasedSkill(agent, result) {
			continue
		}
		who := cmp.Or(agent, links.Display(filepath.Dir(result.Path), r.env.Home))
		if unlinked[who] == 0 && agent == "" {
			folders = append(folders, who)
		}
		unlinked[who]++
	}
	for _, agent := range plan.Agents {
		r.reportAgent(agent, wanted, unlinked[agent.Name])
	}
	for _, folder := range folders {
		r.print(OK, "skills", fmt.Sprintf("%s: %d %s", folder, unlinked[folder], would(r.opts.DryRun, "to unlink", "unlinked")))
	}
}

// reportReleasedSkill records what became of a recorded skill link the plan no longer wants, prints
// a line when more happened than its removal, and says whether it was, or would be, removed.
func (r *run) reportReleasedSkill(agent string, result links.Result) bool {
	r.skillChanged(agent, filepath.Base(result.Path), result)
	r.skillItem(agent, result)
	if result.Action != links.RemoveStale || result.Restore != "" || result.Err != nil {
		level, text := r.linkLine(result)
		if result.Failed() {
			level = Fail
			r.fail(result.Target)
		}
		r.print(level, "skills", result.Target+": "+text)
	}
	return result.Removed || r.opts.DryRun && result.Action == links.RemoveStale && result.Err == nil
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
			r.item(Item{Kind: KindSkill, Target: links.Display(s.Path, r.env.Home), Path: s.Path, Agent: agent.Name, Action: ActionSkip, Reason: ReasonCommandMissing})
			c.notLinked = append(c.notLinked, fmt.Sprintf("%s (command %s not on the tool path)", s.Name, s.Command))
			continue
		case skills.Excluded:
			continue
		case skills.Link:
		}
		result, found := results[filepath.Clean(s.Path)]
		if !found {
			continue
		}
		r.skillChanged(agent.Name, s.Name, result)
		r.skillItem(agent.Name, result)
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

func (r *run) reportAgent(agent skills.Agent, results map[string]links.Result, unlinked int) {
	if agent.Blocked {
		r.item(Item{Kind: KindSkillsFolder, Target: links.Display(agent.Dir, r.env.Home), Path: agent.Dir, Agent: agent.Name, Action: ActionFail, Reason: ReasonFolderIsLink})
		r.print(Fail, "skills", fmt.Sprintf("%s: %s is a link to %s, not a folder; no skill linked", agent.Name, agent.Dir, agent.LinkTarget))
		r.fail("skills")
		return
	}
	c := r.countAgent(agent, results)
	text := fmt.Sprintf("%s: %d linked", agent.Name, c.linked)
	if c.newly > 0 {
		text += fmt.Sprintf(", %d %s", c.newly, would(r.opts.DryRun, "to link", "newly linked"))
	}
	if unlinked > 0 {
		text += fmt.Sprintf(", %d %s", unlinked, would(r.opts.DryRun, "to unlink", "unlinked"))
	}
	r.print(OK, "skills", text)
	if len(c.inTheWay) > 0 {
		r.print(Warn, "skills", agent.Name+": in the way, kept: "+names.List(c.inTheWay)+"; apply in a terminal asks to replace them")
	}
	if c.moved > 0 {
		r.print(Info, "skills", fmt.Sprintf("%s: %d in the way moved to %s", agent.Name, c.moved, links.Display(agent.Dir+".pre-aqt-rig", r.env.Home)))
	}
	if len(c.notLinked) > 0 {
		r.print(Info, "skills", agent.Name+": not linked: "+names.List(c.notLinked))
	}
}

func (r *run) skillItem(agent string, result links.Result) {
	item := linkItem(KindSkill, result)
	item.Agent = agent
	r.item(item)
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
