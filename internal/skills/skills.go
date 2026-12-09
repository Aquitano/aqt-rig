// Package skills decides which shared skill is linked into which agent's skills folder, one
// link per skill, and leaves the agents' own skills alone. Package links makes the links.
package skills

import (
	"fmt"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/Aquitano/aqt-rig/internal/command"
	"github.com/Aquitano/aqt-rig/internal/config"
	"github.com/Aquitano/aqt-rig/internal/links"
	"github.com/Aquitano/aqt-rig/internal/state"
)

// Load plans the skill links the m.skills calls of a profile ask for, with the commands skills
// need looked up on the tool path. Without such calls nothing is linked.
func Load(home, repo, profile string, getenv func(string) string) (Plan, error) {
	settings, err := config.LoadSkills(repo, profile)
	if err != nil {
		return Plan{}, err
	}
	if len(settings.Agents) == 0 {
		return Plan{Source: settings.Source}, nil
	}
	path := command.ToolPath(home, getenv)
	return MakePlan(home, repo, settings, func(program string) bool {
		_, found := command.Find(program, path, getenv)
		return found
	})
}

// Status is what happens to one skill for one agent.
type Status int

const (
	// Link asks package links for a link from the agent's folder to the skill.
	Link Status = iota
	// Excluded is a skill the agent's only or exclude leaves out.
	Excluded
	// CommandMissing is a skill whose required command is not on the tool path.
	CommandMissing
)

type Skill struct {
	Name   string
	Status Status
	// Command is the missing command, for CommandMissing and for an Excluded skill whose command is
	// missing too, which a held run that the last apply selected it for must not link.
	Command string
	Path    string
}

// Removal is a link in an agent's folder that is stale (to a skill the agent no longer gets)
// or dangling (to a folder that is gone).
type Removal struct {
	Path     string
	Dangling bool
}

type Agent struct {
	Name string
	Dir  string
	// Blocked is a skills folder that is itself a link, to LinkTarget; nothing is linked for
	// this agent.
	Blocked    bool
	LinkTarget string
	Skills     []Skill
	Removals   []Removal
}

type Plan struct {
	// Source is where the shared skills live, as a slash path from the repo root.
	Source string
	Agents []Agent
}

// Wants are the links the plan asks for, as package links takes them.
func (p Plan) Wants(home string) []links.Want {
	var wants []links.Want
	for _, agent := range p.Agents {
		for _, skill := range agent.Skills {
			if skill.Status == Link {
				backup := filepath.Join(agent.Dir+".pre-aqt-rig", skill.Name)
				wants = append(wants, links.Want{Target: Display(skill.Path, home), Path: skill.Path, Source: path.Join(p.Source, skill.Name), Backup: backup, From: agent.Dir})
			}
		}
	}
	return wants
}

// Display is a path as people read it: ~/.claude/skills/alpha.
func Display(p, home string) string {
	if rel, err := filepath.Rel(home, p); err == nil && filepath.IsLocal(rel) {
		return "~/" + filepath.ToSlash(rel)
	}
	return p
}

// MakePlan decides, for each agent and each skill, whether it is linked and why not. It changes
// nothing.
func MakePlan(home, repo string, settings config.Skills, found func(command string) bool) (Plan, error) {
	source := links.Canonical(filepath.Join(repo, filepath.FromSlash(settings.Source)))
	names, err := Names(source)
	if err != nil {
		return Plan{}, err
	}
	if err := sameRealFolder(home, settings.Agents); err != nil {
		return Plan{}, err
	}
	managed := []string{source}
	for _, agent := range settings.Agents {
		if !insideHome(home, agent.Path(home)) {
			return Plan{}, fmt.Errorf("skills: %s leads out of the home folder through a link", agent.Dir)
		}
		managed = append(managed, links.Canonical(agent.Path(home)))
	}
	plan := Plan{Source: settings.Source}
	for _, agent := range settings.Agents {
		missing := map[string]string{}
		for skill, command := range agent.Requires {
			if !found(command) {
				missing[skill] = command
			}
		}
		plan.Agents = append(plan.Agents, planAgent(agent, agent.Path(home), source, names, missing, managed))
	}
	return plan, nil
}

// Names lists the skills in a skills folder: the folders in it that hold a regular SKILL.md.
func Names(source string) ([]string, error) {
	entries, err := os.ReadDir(source)
	if err != nil {
		return nil, err
	}
	var names []string
	for _, entry := range entries {
		if info, err := os.Stat(filepath.Join(source, entry.Name(), "SKILL.md")); err == nil && info.Mode().IsRegular() {
			names = append(names, entry.Name())
		}
	}
	return names, nil
}

func planAgent(settings config.SkillAgent, dir, source string, skills []string, missing map[string]string, managed []string) Agent {
	agent := Agent{Name: settings.Dir, Dir: dir}
	if target, ok := links.Target(dir); ok {
		agent.Blocked, agent.LinkTarget = true, target
		return agent
	}
	selected := map[string]bool{}
	for _, skill := range skills {
		if _, gone := missing[skill]; !gone && settings.Gets(skill) {
			selected[skill] = true
		}
	}
	agent.Removals = removals(dir, source, selected, managed)
	for _, skill := range skills {
		entry := Skill{Name: skill, Path: filepath.Join(dir, skill)}
		switch command, gone := missing[skill]; {
		case !settings.Gets(skill):
			entry.Status, entry.Command = Excluded, command
		case gone:
			entry.Status, entry.Command = CommandMissing, command
		default:
			entry.Status = Link
		}
		agent.Skills = append(agent.Skills, entry)
	}
	return agent
}

func removals(dir, source string, selected map[string]bool, managed []string) []Removal {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var found []Removal
	for _, entry := range entries {
		entryPath := filepath.Join(dir, entry.Name())
		target, isLink := links.Target(entryPath)
		// A link aqt-rig makes is named after the skill folder it points to; any other link,
		// such as ~/bin/quick-review to a skill, is the owner's.
		if !isLink || selected[entry.Name()] || filepath.Base(target) != entry.Name() {
			continue
		}
		into := filepath.Dir(target)
		_, statErr := os.Stat(entryPath)
		dangling := links.Missing(statErr) && slices.ContainsFunc(managed, func(m string) bool { return links.SamePath(into, m) })
		stale := links.SamePath(into, source)
		if stale || dangling {
			found = append(found, Removal{Path: entryPath, Dangling: dangling})
		}
	}
	return found
}

// Prune removes the links of skills an agent no longer gets and returns those it removed and
// what failed. Package links makes the links the plan wants.
func Prune(plan Plan) (removed []string, errs []error) {
	for _, agent := range plan.Agents {
		for _, r := range agent.Removals {
			if err := os.Remove(r.Path); err != nil {
				errs = append(errs, fmt.Errorf("remove %s: %w", r.Path, err))
			} else {
				removed = append(removed, r.Path)
			}
		}
	}
	return removed, errs
}

// insideHome says whether the folder that holds dir, with the links in the part of it that exists
// followed, is inside the home folder, so no link on the way sends linking or cleanup elsewhere.
// dir itself being a link is the blocked case the plan reports.
func insideHome(home, dir string) bool {
	rel, err := filepath.Rel(links.Canonical(home), links.Canonical(filepath.Dir(dir)))
	return err == nil && (rel == "." || filepath.IsLocal(rel))
}

// Layout is where the plan links skills from and into.
// Layout is where the plan links skills from and into. An agent whose folder is blocked gets no
// link, so it is not part of it.
func (p Plan) Layout(repo string) state.SkillLayout {
	layout := state.SkillLayout{Source: links.Canonical(filepath.Join(repo, filepath.FromSlash(p.Source))), Selected: map[string][]string{}}
	for _, agent := range p.Agents {
		if agent.Blocked {
			continue
		}
		layout.Dirs = append(layout.Dirs, agent.Dir)
		for _, skill := range agent.Skills {
			if skill.Status != Excluded {
				layout.Selected[agent.Dir] = append(layout.Selected[agent.Dir], skill.Name)
			}
		}
	}
	return layout
}

// Retire removes the skill links an earlier layout made that this plan no longer wants: in a
// folder that is no agent's any more, every link shaped like aqt-rig's into the old or the new
// source, and in an agent's folder, those into an old source. Nothing else in such a folder is
// touched. Without an earlier layout nothing is removed. It returns the links it removed and what
// failed.
func Retire(before *state.SkillLayout, plan Plan, home, repo string) (removed []string, errs []error) {
	if before == nil {
		return nil, nil
	}
	now := plan.Layout(repo)
	// An older version may have recorded the source spelled through a junction.
	oldSource := links.Canonical(before.Source)
	var sources []string
	if !links.SamePath(oldSource, now.Source) {
		sources = append(sources, oldSource)
	}
	for _, dir := range before.Dirs {
		from := sources
		if !slices.ContainsFunc(plan.Agents, func(a Agent) bool { return links.SamePath(a.Dir, dir) }) {
			from = []string{oldSource, now.Source}
		}
		if len(from) == 0 {
			continue
		}
		if !safeToClean(home, dir) {
			errs = append(errs, fmt.Errorf("skills: %s held aqt-rig's skill links and is not cleaned: it or the folder above it is a link, or it leads out of the home folder", dir))
			continue
		}
		gone, failed := removeShaped(dir, from)
		removed, errs = append(removed, gone...), append(errs, failed...)
	}
	return removed, errs
}

// safeToClean says whether old skill links may be removed from a folder: it is inside the home
// folder, and neither it nor the folder above it is a link.
func safeToClean(home, dir string) bool {
	_, dirIsLink := links.Target(dir)
	_, parentIsLink := links.Target(filepath.Dir(dir))
	return !dirIsLink && !parentIsLink && insideHome(home, dir)
}

// removeShaped removes the links in dir that are named after the skill folder they point to in
// one of sources.
func removeShaped(dir string, sources []string) (removed []string, errs []error) {
	if len(sources) == 0 {
		return nil, nil
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, nil
	}
	for _, entry := range entries {
		path := filepath.Join(dir, entry.Name())
		target, isLink := links.Target(path)
		if !isLink || filepath.Base(target) != entry.Name() {
			continue
		}
		if slices.ContainsFunc(sources, func(s string) bool { return links.SamePath(filepath.Dir(target), s) }) {
			if err := os.Remove(path); err != nil {
				errs = append(errs, fmt.Errorf("remove %s: %w", path, err))
			} else {
				removed = append(removed, path)
			}
		}
	}
	return removed, errs
}

// sameRealFolder fails when two agents' folders are the same folder, or one inside the other,
// once the links on their way are followed, which validate cannot see.
func sameRealFolder(home string, agents []config.SkillAgent) error {
	for i, a := range agents {
		for _, b := range agents[i+1:] {
			x, y := links.Canonical(a.Path(home)), links.Canonical(b.Path(home))
			if links.SamePath(x, y) || inside(x, y) || inside(y, x) {
				return fmt.Errorf("skills: %s and %s link into the same folder %s through a link; give each its own folder", a.Dir, b.Dir, x)
			}
		}
	}
	return nil
}

// inside compares each name the way links.SamePath does, which ignores case where the file
// system does.
func inside(parent, child string) bool {
	// A root ends in the separator, which would leave an empty last name that nothing matches.
	separator := string(filepath.Separator)
	names := func(path string) []string {
		return strings.Split(strings.TrimSuffix(filepath.Clean(path), separator), separator)
	}
	p, c := names(parent), names(child)
	if len(c) <= len(p) {
		return false
	}
	for i := range p {
		if !links.SamePath(p[i], c[i]) {
			return false
		}
	}
	return true
}
