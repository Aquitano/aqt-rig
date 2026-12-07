package config

import (
	"fmt"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"go.yaml.in/yaml/v4"
)

const (
	// DefaultSkillSource is where the shared skills live when the skills block names no source.
	DefaultSkillSource = "common/agents/skills"
)

// Skills is the config's skills block: where the shared skills are, which agent gets which,
// and the command each skill needs.
type Skills struct {
	// Source is a slash path from the repo root.
	Source string
	// Agents are sorted by name.
	Agents   []SkillAgent
	Requires map[string]string

	file       string
	sourceLine int
}

// SkillAgent is one agent that gets the shared skills.
type SkillAgent struct {
	Name string
	// Dir is the agent's skills folder as written, under ~/.
	Dir string
	// Only and Exclude are glob patterns of skill names.
	Only, Exclude []string

	line int
}

// SkillFolder is the skills folder an agent reads, as written under ~/: the one aqt-rig knows for
// claude, codex and opencode, else ~/.<agent>/skills.
func SkillFolder(agent string) string {
	switch agent {
	case "codex":
		return "~/.agents/skills"
	case "opencode":
		return "~/.config/opencode/skills"
	}
	return "~/." + agent + "/skills"
}

// Path is the agent's skills folder in the home folder.
func (a SkillAgent) Path(home string) string { return ExpandHome(a.Dir, home) }

// Gets says whether the agent gets a skill: when only is empty or matches it, and exclude does not.
func (a SkillAgent) Gets(skill string) bool {
	return (len(a.Only) == 0 || matchesAny(skill, a.Only)) && !matchesAny(skill, a.Exclude)
}

func matchesAny(skill string, patterns []string) bool {
	return slices.ContainsFunc(patterns, func(pattern string) bool {
		ok, _ := path.Match(pattern, skill)
		return ok
	})
}

// LoadSkills reads the skills block. Unlike LoadProfiles it does not fail on a problem of a
// profile, so a run that holds back still links skills.
func LoadSkills(repo string) (Skills, error) {
	var ignored Errors
	profiles := readProfiles(repo, tree{repo: repo}, &ignored)
	var list Errors
	for _, e := range ignored {
		if !profiles.built || e.Path == filepath.Join(repo, rigFile) || slices.Contains(profiles.skillProblems, e) {
			list = append(list, e)
		}
	}
	if len(list) > 0 {
		return Skills{}, list.InRepo(repo)
	}
	return profiles.Skills, nil
}

// readSkills reads the skills block.
func readSkills(files tree, p problems, node *yaml.Node, rig Rig) (Skills, Errors) {
	repo := files.repo
	var list Errors
	p.list = &list
	skills := Skills{Source: rig.SkillSource, Requires: map[string]string{}, file: p.path, sourceLine: rig.skillSourceLine}
	m := p.mapping(node, "agents", "requires")
	for _, e := range p.in("agents").pairs(m["agents"]) {
		ap := p.in("agents").in(e.key)
		fields := ap.mapping(e.value, "dir", "only", "exclude")
		agent := SkillAgent{Name: e.key, Dir: SkillFolder(e.key), line: e.keyNode.Line}
		if dir, ok := ap.in("dir").text(fields["dir"]); ok {
			if cleaned := path.Clean(dir); !strings.HasPrefix(dir, "~/") || !strings.HasPrefix(cleaned, "~/") || strings.Contains(cleaned, "..") {
				ap.in("dir").add(fields["dir"], "%s is not in the home folder; write it as ~/...", dir)
			} else {
				agent.Dir = dir
			}
		}
		agent.Only = patterns(ap.in("only"), fields["only"])
		agent.Exclude = patterns(ap.in("exclude"), fields["exclude"])
		skills.Agents = append(skills.Agents, agent)
	}
	slices.SortFunc(skills.Agents, func(a, b SkillAgent) int { return strings.Compare(a.Name, b.Name) })
	overlappingAgents(p.in("agents"), skills.Agents)
	checkSource(repo, skills, rig, &list)
	known := files.skillNames(filepath.Join(repo, filepath.FromSlash(skills.Source)))
	for _, e := range p.in("requires").pairs(m["requires"]) {
		command, ok := p.in("requires").in(e.key).text(e.value)
		if !ok {
			continue
		}
		if !slices.Contains(known, e.key) {
			p.in("requires").add(e.keyNode, "%s is not a skill in %s%s", e.key, skills.Source, Suggest(e.key, known))
		}
		skills.Requires[e.key] = command
	}
	return skills, list
}

// patterns reads a list of glob patterns of skill names, and reports a malformed one.
func patterns(p problems, node *yaml.Node) []string {
	var list []string
	for _, item := range p.items(node) {
		if _, err := path.Match(item.text, ""); err != nil {
			p.add(item.node, "%s is not a glob pattern: %v", item.text, err)
			continue
		}
		list = append(list, item.text)
	}
	return list
}

// SkillNames lists the skills in a folder: the folders in it that hold a regular SKILL.md.
func SkillNames(dir string) []string {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var names []string
	for _, entry := range entries {
		if info, err := os.Stat(filepath.Join(dir, entry.Name(), "SKILL.md")); err == nil && info.Mode().IsRegular() {
			names = append(names, entry.Name())
		}
	}
	return names
}

// checkSkills reports what only the whole config shows: an agent folder that a profile also
// links, that lies in a folder a profile links, or that touches aqt-rig's own folders, as that
// profile's OS compares targets.
func checkSkills(skills Skills, plans map[string]Plan, list *Errors) {
	p := problems{path: skills.file, prefix: "skills: ", list: list}
	for _, agent := range skills.Agents {
		for _, name := range slices.Sorted(maps.Keys(plans)) {
			if problem := agentFolderProblem(agent, plans[name]); problem != "" {
				p.at(agent.line, "agents: %s: %s %s", agent.Name, agent.Dir, problem)
				break
			}
		}
	}
}

func agentFolderProblem(agent SkillAgent, plan Plan) string {
	if how, folder := touchesOwnFolder(agent.Dir, plan.OS); how != "" {
		return fmt.Sprintf("%s %s, where aqt-rig keeps its own files", how, folder)
	}
	dir := targetKey(agent.Dir, plan.OS)
	for _, link := range plan.Of(LinkCall) {
		switch target := targetKey(link.Target, plan.OS); {
		case dir == target:
			return fmt.Sprintf("is also linked by profile %s; drop one of them", plan.Profile)
		case inside(dir, target):
			return fmt.Sprintf("is inside %s, which profile %s links into the repo at %s, so its skills would be linked in the repo", link.Target, plan.Profile, link.At.Short())
		}
	}
	return ""
}

// checkSource reports a source that is not one of the sync.commit folders, where sync looks for
// skills, when agents link from it or rig.yaml sets it.
func checkSource(repo string, skills Skills, rig Rig, list *Errors) {
	if len(skills.Agents) == 0 && rig.skillSourceLine == 0 {
		return
	}
	isCommitFolder := slices.ContainsFunc(rig.Sync.Commit, func(c string) bool { return skills.Source == strings.TrimSuffix(path.Clean(c), "/") })
	if !isCommitFolder {
		at := problems{path: filepath.Join(repo, rigFile), prefix: "skills: ", list: list}
		at.at(rig.skillSourceLine, "source: %s is not one of the sync.commit folders (%s), where sync looks for skills", skills.Source, strings.Join(rig.Sync.Commit, ", "))
	}
}

// overlappingAgents reports two agents whose folders are the same or one inside the other, which
// would link and remove each other's skills.
func overlappingAgents(p problems, agents []SkillAgent) {
	for i, a := range agents {
		for _, b := range agents[i+1:] {
			if overlap(a.Dir, b.Dir) {
				p.at(b.line, "%s: %s overlaps %s of agent %s; give each agent a folder of its own", b.Name, b.Dir, a.Dir, a.Name)
			}
		}
	}
}

// overlap says whether two folders are the same or one holds the other, ignoring case as macOS
// and Windows do, so that the answer does not depend on the machine that checks.
func overlap(a, b string) bool {
	x, y := targetKey(a, Mac), targetKey(b, Mac)
	return x == y || inside(x, y) || inside(y, x)
}
