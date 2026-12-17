// Package skills decides which shared skill is linked into which agent's skills folder, one
// link per skill. Package links makes the links, and removes only those apply recorded.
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
		return Plan{}, nil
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
	// Command is the missing command, for CommandMissing.
	Command string
	Path    string
	// Source is the skill's folder, as a slash path from the repo root.
	Source string
}

type Agent struct {
	Name string
	Dir  string
	// Blocked is a skills folder that is itself a link, to LinkTarget; nothing is linked for
	// this agent.
	Blocked    bool
	LinkTarget string
	Skills     []Skill
}

type Plan struct {
	Agents []Agent
	// Folder is the canonical folder of shared skills, where a link aqt-rig did not record is
	// replaced when it points at the skill of its own name. A plan that holds back has none.
	Folder string
}

// Wants are the links the plan asks for, as package links takes them.
func (p Plan) Wants(home string) []links.Want {
	var wants []links.Want
	for _, agent := range p.Agents {
		for _, skill := range agent.Skills {
			if skill.Status == Link {
				backup := filepath.Join(agent.Dir+".pre-aqt-rig", skill.Name)
				wants = append(wants, links.Want{Target: links.Display(skill.Path, home), Path: skill.Path, Source: skill.Source, Backup: backup, From: agent.Dir, Skills: p.Folder})
			}
		}
	}
	return wants
}

// MakePlan decides, for each agent and each skill, whether it is linked and why not. It changes
// nothing.
func MakePlan(home, repo string, settings config.Skills, found func(command string) bool) (Plan, error) {
	source := links.Canonical(filepath.Join(repo, filepath.FromSlash(settings.Source)))
	if _, err := os.ReadDir(source); err != nil {
		return Plan{}, fmt.Errorf("skills: from: %s is no folder of the repo: %w", settings.Source, err)
	}
	folders := config.SkillFolders(source)
	if a, b, clash := config.SkillNamesClash(folders); clash {
		return Plan{}, fmt.Errorf("skills: %s and %s in %s would both be linked as %s; rename one", a, b, settings.Source, path.Base(b))
	}
	if err := sameRealFolder(home, settings.Agents); err != nil {
		return Plan{}, err
	}
	for _, agent := range settings.Agents {
		if !insideHome(home, agent.Path(home)) {
			return Plan{}, fmt.Errorf("skills: %s leads out of the home folder through a link", agent.Dir)
		}
	}
	plan := Plan{Folder: source}
	for _, agent := range settings.Agents {
		missing := map[string]string{}
		for skill, command := range agent.Requires {
			if !found(command) {
				missing[skill] = command
			}
		}
		plan.Agents = append(plan.Agents, planAgent(agent, agent.Path(home), settings.Source, folders, missing))
	}
	return plan, nil
}

// isSkill says whether folder holds a regular SKILL.md.
func isSkill(folder string) bool {
	info, err := os.Stat(filepath.Join(folder, "SKILL.md"))
	return err == nil && info.Mode().IsRegular()
}

func planAgent(settings config.SkillAgent, dir, source string, folders []string, missing map[string]string) Agent {
	agent := Agent{Name: settings.Dir, Dir: dir}
	if target, ok := links.Target(dir); ok {
		agent.Blocked, agent.LinkTarget = true, target
		return agent
	}
	for _, folder := range folders {
		skill := path.Base(folder)
		entry := Skill{Name: skill, Path: filepath.Join(dir, skill), Source: path.Join(source, folder)}
		switch command, gone := missing[skill]; {
		case !settings.Gets(folder):
			entry.Status = Excluded
		case gone:
			entry.Status, entry.Command = CommandMissing, command
		default:
			entry.Status = Link
		}
		agent.Skills = append(agent.Skills, entry)
	}
	return agent
}

// insideHome says whether the folder that holds dir, with the links in the part of it that exists
// followed, is inside the home folder, so no link on the way sends linking or cleanup elsewhere.
// dir itself being a link is the blocked case the plan reports.
func insideHome(home, dir string) bool {
	rel, err := filepath.Rel(links.Canonical(home), links.Canonical(filepath.Dir(dir)))
	return err == nil && (rel == "." || filepath.IsLocal(rel))
}

// Hold splits the records into those the plan decides and those that stay as they are: those in
// the folder of an agent whose folder is a link, until it is a folder again, and those in a folder
// that leads out of the home folder through a link, which it names, while their link still points
// where aqt-rig made it point or the copy of what it replaced is still there. Other records in such
// a folder are dropped, so the owner who removes those links by hand ends the hold.
func (p Plan) Hold(records []state.Link, home string) (decided, held []state.Link, out []string) {
	for _, record := range records {
		dir := filepath.Dir(record.Path)
		switch {
		case !insideHome(home, dir):
			if !links.StillMade(record.Path, record) && (record.MovedTo == "" || !links.Exists(record.MovedTo)) {
				continue
			}
			if !slices.Contains(out, dir) {
				out = append(out, dir)
			}
		case slices.ContainsFunc(p.Agents, func(a Agent) bool { return a.Blocked && links.SamePath(a.Dir, dir) }):
		default:
			decided = append(decided, record)
			continue
		}
		held = append(held, record)
	}
	return decided, held, out
}

// Held is the plan of a run that holds back: the skill links the last apply recorded, each
// in its folder and from its recorded source while that is a skill folder in repo, which such a
// run makes again and never removes. A folder that leads out of the home folder gets none.
func Held(records []state.Link, home, repo string) Plan {
	var plan Plan
	for _, record := range records {
		dir := filepath.Dir(record.Path)
		rel, err := filepath.Rel(links.Canonical(repo), record.Source)
		if err != nil || !filepath.IsLocal(rel) || !isSkill(record.Source) || !insideHome(home, dir) {
			continue
		}
		i := slices.IndexFunc(plan.Agents, func(a Agent) bool { return links.SamePath(a.Dir, dir) })
		if i < 0 {
			plan.Agents = append(plan.Agents, Agent{Name: links.Display(dir, home), Dir: dir})
			i = len(plan.Agents) - 1
			if target, ok := links.Target(dir); ok {
				plan.Agents[i].Blocked, plan.Agents[i].LinkTarget = true, target
			}
		}
		if !plan.Agents[i].Blocked {
			plan.Agents[i].Skills = append(plan.Agents[i].Skills, Skill{Name: filepath.Base(record.Path), Path: record.Path, Source: filepath.ToSlash(rel)})
		}
	}
	return plan
}

// Records are the skill links apply recorded. While the state still holds the layout of a release
// before 0.8, which recorded no single link, they include the links that release made: in each
// folder of the layout that is no link and does not lead out of home, every link that points at
// the skill of its own name in the recorded source.
func Records(st state.State, home string) []state.Link {
	records := slices.Clone(st.SkillLinks)
	if st.Skills == nil || st.Skills.Source == "" {
		return records
	}
	source := links.Canonical(st.Skills.Source)
	for _, dir := range st.Skills.Dirs {
		if _, isLink := links.Target(dir); isLink || !insideHome(home, dir) {
			continue
		}
		entries, _ := os.ReadDir(dir)
		for _, entry := range entries {
			link := state.Link{Path: filepath.Join(dir, entry.Name()), Source: filepath.Join(source, entry.Name())}
			target, isLink := links.Target(link.Path)
			recorded := slices.ContainsFunc(records, func(r state.Link) bool { return links.SamePath(r.Path, link.Path) })
			if isLink && links.SamePath(target, link.Source) && !recorded {
				records = append(records, link)
			}
		}
	}
	return records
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
