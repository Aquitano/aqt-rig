// Package skills decides which shared skill is linked into which agent's skills folder, one
// link per skill, and leaves the agents' own skills alone. Package links makes the links.
package skills

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"slices"

	"github.com/Aquitano/aqt-rig/internal/command"
	"github.com/Aquitano/aqt-rig/internal/links"
)

const (
	// Source is where the shared skills live in the repo.
	Source = "common/agents/skills"
	// ProfilesFile says which skills each agent leaves out and which need a command.
	ProfilesFile = "common/agents/skill-profiles.json"
)

// Profiles is skill-profiles.json: per agent the skill name patterns it leaves out, and the
// command a skill needs on the tool path.
type Profiles struct {
	Exclude  map[string][]string
	Requires map[string]string
}

// Load plans the skill links that skill-profiles.json asks for, with the commands skills need
// looked up on the tool path. A repo without the file has nothing to link.
func Load(home, repo string, getenv func(string) string) (Plan, error) {
	profiles, err := loadProfiles(repo)
	if errors.Is(err, os.ErrNotExist) {
		return Plan{}, nil
	}
	if err != nil {
		return Plan{}, err
	}
	path := command.ToolPath(home, getenv)
	return MakePlan(home, repo, profiles, func(program string) bool {
		_, found := command.Find(program, path, getenv)
		return found
	})
}

// loadProfiles reads skill-profiles.json. Every top-level key except requires is an agent.
func loadProfiles(repo string) (Profiles, error) {
	file := filepath.Join(repo, filepath.FromSlash(ProfilesFile))
	data, err := os.ReadFile(file)
	if err != nil {
		return Profiles{}, err
	}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(data, &raw); err != nil {
		return Profiles{}, fmt.Errorf("%s: %w", file, err)
	}
	profiles := Profiles{Exclude: map[string][]string{}, Requires: map[string]string{}}
	for key, value := range raw {
		if key == "requires" {
			err = json.Unmarshal(value, &profiles.Requires)
		} else {
			var agent struct {
				Exclude []string `json:"exclude"`
			}
			err = json.Unmarshal(value, &agent)
			profiles.Exclude[key] = agent.Exclude
		}
		if err != nil {
			return Profiles{}, fmt.Errorf("%s: %s: %w", file, key, err)
		}
	}
	return profiles, nil
}

// Status is what happens to one skill for one agent.
type Status int

const (
	// Link asks package links for a link from the agent's folder to the skill.
	Link Status = iota
	// Excluded is a skill the agent's profile leaves out.
	Excluded
	// CommandMissing is a skill whose required command is not on the tool path.
	CommandMissing
)

type Skill struct {
	Name   string
	Status Status
	// Command is the missing command for CommandMissing.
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
	Agents []Agent
}

// Wants are the links the plan asks for, as package links takes them.
func (p Plan) Wants(home string) []links.Want {
	var wants []links.Want
	for _, agent := range p.Agents {
		for _, skill := range agent.Skills {
			if skill.Status == Link {
				backup := filepath.Join(agent.Dir+".pre-aqt-rig", skill.Name)
				wants = append(wants, links.Want{Target: Display(skill.Path, home), Path: skill.Path, Source: path.Join(Source, skill.Name), Backup: backup})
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

// Plan decides, for each agent and each skill, whether it is linked and why not. It changes nothing.
func MakePlan(home, repo string, profiles Profiles, found func(command string) bool) (Plan, error) {
	source := links.Canonical(filepath.Join(repo, filepath.FromSlash(Source)))
	names, err := Names(source)
	if err != nil {
		return Plan{}, err
	}
	agents := make([]string, 0, len(profiles.Exclude))
	for agent := range profiles.Exclude {
		agents = append(agents, agent)
	}
	slices.Sort(agents)
	managed := []string{source}
	for _, agent := range agents {
		managed = append(managed, links.Canonical(agentDir(home, agent)))
	}
	missing := map[string]string{}
	for skill, command := range profiles.Requires {
		if !found(command) {
			missing[skill] = command
		}
	}
	var plan Plan
	for _, name := range agents {
		plan.Agents = append(plan.Agents, planAgent(name, agentDir(home, name), source, names, profiles.Exclude[name], missing, managed))
	}
	return plan, nil
}

func agentDir(home, agent string) string {
	return filepath.Join(home, "."+agent, "skills")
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

func planAgent(name, dir, source string, skills, exclude []string, missing map[string]string, managed []string) Agent {
	agent := Agent{Name: name, Dir: dir}
	if target, ok := links.Target(dir); ok {
		agent.Blocked, agent.LinkTarget = true, target
		return agent
	}
	selected := map[string]bool{}
	for _, skill := range skills {
		if _, gone := missing[skill]; !gone && !excluded(skill, exclude) {
			selected[skill] = true
		}
	}
	agent.Removals = removals(dir, source, selected, managed)
	for _, skill := range skills {
		entry := Skill{Name: skill, Path: filepath.Join(dir, skill)}
		switch command, gone := missing[skill]; {
		case gone:
			entry.Status, entry.Command = CommandMissing, command
		case !selected[skill]:
			entry.Status = Excluded
		default:
			entry.Status = Link
		}
		agent.Skills = append(agent.Skills, entry)
	}
	return agent
}

func excluded(skill string, patterns []string) bool {
	for _, pattern := range patterns {
		if ok, _ := path.Match(pattern, skill); ok {
			return true
		}
	}
	return false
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
		if !isLink || selected[entry.Name()] {
			continue
		}
		into := filepath.Dir(target)
		_, statErr := os.Stat(entryPath)
		dangling := statErr != nil && slices.ContainsFunc(managed, func(m string) bool { return links.SamePath(into, m) })
		stale := links.SamePath(into, source)
		if stale || dangling {
			found = append(found, Removal{Path: entryPath, Dangling: dangling})
		}
	}
	return found
}

// Prune removes the links of skills an agent no longer gets and returns what failed. Package
// links makes the links the plan wants.
func Prune(plan Plan) []error {
	var errs []error
	for _, agent := range plan.Agents {
		for _, r := range agent.Removals {
			if err := os.Remove(r.Path); err != nil {
				errs = append(errs, fmt.Errorf("remove %s: %w", r.Path, err))
			}
		}
	}
	return errs
}
