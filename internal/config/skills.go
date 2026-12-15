package config

import (
	"errors"
	"fmt"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"go.yaml.in/yaml/v4"
)

// Skills are the folders a profile links the shared skills into, and where those skills are.
type Skills struct {
	// Source is the folder of the repo the m.skills calls of the profile take the skills from, as
	// a clean slash path, or empty when the profile makes no such call.
	Source string
	// Agents are in the order the profile declared them.
	Agents []SkillAgent
}

// SkillAgent is one folder that gets the shared skills, as an m.skills call of a profile declares
// it.
type SkillAgent struct {
	// Dir is the folder as written, under ~/.
	Dir string
	// From is the folder of the repo the skills come from, as a clean slash path.
	From string
	// Only and Exclude are glob patterns of skill names.
	Only, Exclude []string
	// Requires maps a skill to the command that must be on the tool path before the folder gets it.
	Requires map[string]string
	At       Site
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

// LoadSkills reads the m.skills calls of a profile. Unlike LoadProfiles it does not fail on a
// problem of a profile, so a run that holds back still links skills.
func LoadSkills(repo, profile string) (Skills, error) {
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
	named, ok := profiles.Named[profile]
	switch {
	case profile == "":
		return Skills{}, errors.New("no profile is chosen, so no skills are linked")
	case !ok:
		return Skills{}, fmt.Errorf("profile %s does not exist, so no skills are linked", profile)
	}
	settings := Skills{Agents: named.Skills}
	if len(named.Skills) > 0 {
		settings.Source = named.Skills[0].From
	}
	return settings, nil
}

// readSkills reads the m.skills calls of a profile from its node in the plan, and checks each
// call's source and the skill names it gives against the skills in that source.
func readSkills(files tree, node *yaml.Node, commit []string) ([]SkillAgent, Errors) {
	var list Errors
	if node == nil || node.Kind != yaml.SequenceNode {
		return nil, nil
	}
	sources := map[string]skillSource{}
	var agents []SkillAgent
	for _, call := range node.Content {
		var at Site
		if site := lookup(call, "at"); site != nil {
			at = Site(site.Value)
		}
		setLine(call, at.Line())
		file := problems{path: filepath.Join(files.repo, filepath.FromSlash(at.File())), list: &list}
		cp := file
		fields := cp.mapping(call, "at", "dir", "from", "options")
		dir, _ := cp.text(fields["dir"])
		from, hasFrom := cp.text(fields["from"])
		if hasFrom {
			from = path.Clean(from)
		}
		cp = cp.in("skills " + dir)
		if fields["from"] == nil {
			cp.add(call, "names no folder of the repo to take the skills from")
		}
		agent := SkillAgent{Dir: dir, From: from, Requires: map[string]string{}, At: at}
		if cleaned := path.Clean(dir); !strings.HasPrefix(cleaned, "~/") || strings.Contains(cleaned, "..") {
			cp.add(fields["dir"], "is not in the home folder; write it as ~/...")
		}
		source, seen := sources[from]
		if !seen && hasFrom {
			source = readSkillSource(files, from, commit)
			sources[from] = source
		}
		named := file.in("skills")
		if source.problem != "" {
			named.in("from").add(fields["from"], "%s %s", from, source.problem)
		}
		options := cp.mapping(fields["options"], "only", "exclude", "requires")
		agent.Only = source.names(named.in("only"), patterns(cp.in("only"), options["only"]))
		agent.Exclude = source.names(named.in("exclude"), patterns(cp.in("exclude"), options["exclude"]))
		for _, e := range cp.in("requires").pairs(options["requires"]) {
			command, ok := cp.in("requires").in(e.key).text(e.value)
			if !ok {
				continue
			}
			source.names(named.in("requires"), []item{{e.key, e.keyNode}})
			agent.Requires[e.key] = command
		}
		agents = append(agents, agent)
	}
	overlappingAgents(files.repo, agents, &list)
	oneSource(files.repo, agents, &list)
	return agents, list
}

// skillSource is the folder an m.skills call takes the skills from: the skills in it, or why it
// cannot be one.
type skillSource struct {
	from    string
	skills  []string
	problem string
}

// readSkillSource reads the skills in from, a folder of the repo, when it is inside the repo and
// one of the sync.commit folders, where sync looks for skills.
func readSkillSource(files tree, from string, commit []string) skillSource {
	switch {
	case !filepath.IsLocal(filepath.FromSlash(from)) || !inRepo(files.repo, from):
		return skillSource{from: from, problem: "is outside the repo"}
	case !slices.ContainsFunc(commit, func(c string) bool { return commitFolder(c) == from }):
		return skillSource{from: from, problem: fmt.Sprintf("is not one of the sync.commit folders (%s), where sync looks for skills", strings.Join(commit, ", "))}
	}
	return skillSource{from: from, skills: files.skillNames(filepath.Join(files.repo, filepath.FromSlash(from)))}
}

// names reports each name among items that is no skill of the source, leaving glob patterns
// alone, and returns the texts of items.
func (s skillSource) names(p problems, items []item) []string {
	var texts []string
	for _, it := range items {
		if s.from != "" && s.problem == "" && !strings.ContainsAny(it.text, "*?[") && !slices.Contains(s.skills, it.text) {
			p.add(it.node, "%s is not a skill in %s%s", it.text, s.from, Suggest(it.text, s.skills))
		}
		texts = append(texts, it.text)
	}
	return texts
}

// patterns reads a list of glob patterns of skill names, and reports a malformed one.
func patterns(p problems, node *yaml.Node) []item {
	var list []item
	for _, item := range p.items(node) {
		if _, err := path.Match(item.text, ""); err != nil {
			p.add(item.node, "%s is not a glob pattern: %v", item.text, err)
			continue
		}
		list = append(list, item)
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

// checkSkills reports what only the whole config shows: a skills folder of a profile that the
// profile also links, that lies in a folder it links, or that touches aqt-rig's own folders, as the
// profile's OS compares targets.
func checkSkills(repo string, profiles map[string]Profile, plans map[string]Plan, list *Errors) {
	for _, name := range slices.Sorted(maps.Keys(plans)) {
		for _, agent := range profiles[name].Skills {
			if problem := agentFolderProblem(agent, plans[name]); problem != "" {
				at(repo, list, agent.At, "skills %s %s", agent.Dir, problem)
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

// oneSource reports an m.skills call of a profile that takes its skills from another folder than
// the first call, since a machine records one source of skills, which the next apply cleans up.
func oneSource(repo string, agents []SkillAgent, list *Errors) {
	for _, b := range agents {
		if a := agents[0]; a.From != "" && b.From != "" && a.From != b.From {
			at(repo, list, b.At, "skills %s takes its skills from %s, and skills %s of the m.skills call at %s from %s; every m.skills call of a profile takes them from one folder", b.Dir, b.From, a.Dir, a.At.Short(), a.From)
		}
	}
}

// overlappingAgents reports two skills folders of a profile that are the same or one inside the
// other, which would link and remove each other's skills.
func overlappingAgents(repo string, agents []SkillAgent, list *Errors) {
	for i, a := range agents {
		for _, b := range agents[i+1:] {
			switch {
			case !overlap(a.Dir, b.Dir):
			case a.At == b.At:
				at(repo, list, b.At, "skills %s overlaps %s; when agents read one skills folder, set skills: false on all but one of them", b.Dir, a.Dir)
			default:
				at(repo, list, b.At, "skills %s overlaps %s of the m.skills call at %s; give each its own folder", b.Dir, a.Dir, a.At.Short())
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
