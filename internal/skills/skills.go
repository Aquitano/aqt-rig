// Package skills links each shared skill into each agent's skills folder, one link per skill,
// and leaves the agents' own skills alone.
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
	// synced is the folder Claude's own skill sync writes into the shared folder.
	synced = "synced"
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
	// Link makes a link that is missing.
	Link Status = iota
	// Linked is a link already in place.
	Linked
	// Excluded is a skill the agent's profile leaves out.
	Excluded
	// CommandMissing is a skill whose required command is not on the tool path.
	CommandMissing
	// InTheWay is a real folder, or a link to somewhere else, where the link should go.
	// It is reported and never replaced.
	InTheWay
)

type Skill struct {
	Name   string
	Status Status
	// Command is the missing command for CommandMissing.
	Command string
	Path    string
	Source  string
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
	// FolderLink is the old layout, where the agent's whole skills folder linked to the shared
	// one. Apply turns it into a real folder.
	FolderLink bool
	// Blocked is a skills folder that links somewhere else; nothing is linked for this agent.
	Blocked  bool
	Skills   []Skill
	Removals []Removal
}

// Synced moves the folder Claude's skill sync wrote into the shared folder to Claude's own.
type Synced struct {
	From    string
	To      string
	Blocked bool
}

type Plan struct {
	Agents []Agent
	Synced *Synced
}

// Plan decides, for each agent and each skill, whether it is linked and why not. It changes nothing.
func MakePlan(home, repo string, profiles Profiles, found func(command string) bool) (Plan, error) {
	source := links.Canonical(filepath.Join(repo, filepath.FromSlash(Source)))
	names, err := skillNames(source)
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
	if from := filepath.Join(source, synced); links.Exists(from) && profiles.Exclude["claude"] != nil {
		to := filepath.Join(agentDir(home, "claude"), synced)
		plan.Synced = &Synced{From: from, To: to, Blocked: links.Exists(to)}
	}
	return plan, nil
}

func agentDir(home, agent string) string {
	return filepath.Join(home, "."+agent, "skills")
}

func skillNames(source string) ([]string, error) {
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
		if !links.SamePath(links.Canonical(target), source) {
			agent.Blocked = true
			return agent
		}
		agent.FolderLink = true
	}
	selected := map[string]bool{}
	for _, skill := range skills {
		if _, gone := missing[skill]; !gone && !excluded(skill, exclude) {
			selected[skill] = true
		}
	}
	if !agent.FolderLink {
		agent.Removals = removals(dir, source, selected, managed)
	}
	for _, skill := range skills {
		entry := Skill{Name: skill, Path: filepath.Join(dir, skill), Source: filepath.Join(source, skill)}
		removed := slices.ContainsFunc(agent.Removals, func(r Removal) bool { return r.Path == entry.Path })
		switch command, gone := missing[skill]; {
		case gone:
			entry.Status, entry.Command = CommandMissing, command
		case !selected[skill]:
			entry.Status = Excluded
		case agent.FolderLink || removed || !links.Exists(entry.Path):
			entry.Status = Link
		default:
			var dead bool
			entry.Status, dead = existing(entry)
			if dead {
				agent.Removals = append(agent.Removals, Removal{Path: entry.Path, Dangling: true})
			}
		}
		agent.Skills = append(agent.Skills, entry)
	}
	return agent
}

// existing judges what is already at a skill's path. A dead link is removed and replaced.
func existing(skill Skill) (Status, bool) {
	target, isLink := links.Target(skill.Path)
	_, statErr := os.Stat(skill.Path)
	switch {
	case isLink && statErr != nil:
		return Link, true
	case isLink && links.SamePath(links.Canonical(target), skill.Source):
		return Linked, false
	}
	return InTheWay, false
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
		if !isLink {
			continue
		}
		into := filepath.Dir(target)
		_, statErr := os.Stat(entryPath)
		dangling := statErr != nil && slices.ContainsFunc(managed, func(m string) bool { return links.SamePath(into, m) })
		stale := links.SamePath(into, source) && !selected[entry.Name()]
		if stale || dangling {
			found = append(found, Removal{Path: entryPath, Dangling: dangling})
		}
	}
	return found
}

// Execute carries out a plan and returns what failed. A blocked agent or skill is left alone.
func Execute(plan Plan) []error {
	var errs []error
	fail := func(err error, format string, args ...any) {
		if err != nil {
			errs = append(errs, fmt.Errorf(format+": %w", append(args, err)...))
		}
	}
	for _, agent := range plan.Agents {
		if agent.Blocked {
			continue
		}
		if agent.FolderLink {
			fail(os.Remove(agent.Dir), "remove the folder link %s", agent.Dir)
		}
		fail(os.MkdirAll(agent.Dir, 0o750), "create %s", agent.Dir)
	}
	if s := plan.Synced; s != nil && !s.Blocked {
		fail(os.Rename(s.From, s.To), "move %s to %s", s.From, s.To)
	}
	for _, agent := range plan.Agents {
		for _, r := range agent.Removals {
			fail(os.Remove(r.Path), "remove %s", r.Path)
		}
		for _, skill := range agent.Skills {
			if skill.Status == Link {
				fail(links.Make(skill.Path, skill.Source), "link %s", skill.Path)
			}
		}
	}
	return errs
}
