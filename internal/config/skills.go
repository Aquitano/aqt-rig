package config

import (
	"errors"
	"fmt"
	"maps"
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
	// Only and Exclude are glob patterns of skill names, or of skill folders in a group.
	Only, Exclude []string
	// Requires maps a skill to the command that must be on the tool path before the folder gets it.
	Requires map[string]string
	At       Site
}

// SkillFolder is the skills folder an agent reads, as written under ~/: the one aqt-rig knows for
// claude, codex and opencode, else ~/.<agent>/skills.
func SkillFolder(agent string) string {
	switch agent {
	case "codex", "opencode":
		return "~/.agents/skills"
	}
	return "~/." + agent + "/skills"
}

// Path is the agent's skills folder in the home folder.
func (a SkillAgent) Path(home string) string { return ExpandHome(a.Dir, home) }

// Gets says whether the agent gets the skill in folder, a slash path from the source: when only
// is empty or matches it, and exclude does not. A pattern matches the skill's name, or its folder,
// so pstack/* names every skill of the group pstack.
func (a SkillAgent) Gets(folder string) bool {
	return (len(a.Only) == 0 || matchesAny(folder, a.Only)) && !matchesAny(folder, a.Exclude)
}

func matchesAny(folder string, patterns []string) bool {
	return slices.ContainsFunc(patterns, func(pattern string) bool {
		byName, _ := path.Match(pattern, path.Base(folder))
		byFolder, _ := path.Match(pattern, folder)
		return byName || byFolder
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

// readSkills reads the m.skills calls of a profile from its node in the plan, and reports what
// stops its skills from being linked: a call without a source, one whose source is the repo root
// or outside the repo, two calls with different sources, and folders that overlap.
func readSkills(files tree, node *yaml.Node) ([]SkillAgent, Errors) {
	var list Errors
	if node == nil || node.Kind != yaml.SequenceNode {
		return nil, nil
	}
	var agents []SkillAgent
	var first SkillAgent
	for _, call := range node.Content {
		var site Site
		if found := lookup(call, "at"); found != nil {
			site = Site(found.Value)
		}
		setLine(call, site.Line())
		file := problems{path: filepath.Join(files.repo, filepath.FromSlash(site.File())), list: &list}
		cp := file
		fields := cp.mapping(call, "at", "dir", "from", "options")
		dir, _ := cp.text(fields["dir"])
		from, hasFrom := cp.text(fields["from"])
		cp = cp.in("skills " + dir)
		agent := SkillAgent{Dir: dir, Requires: map[string]string{}, At: site}
		if cleaned := path.Clean(dir); !strings.HasPrefix(cleaned, "~/") || strings.Contains(cleaned, "..") {
			cp.add(fields["dir"], "is not in the home folder; write it as ~/...")
		}
		if !hasFrom {
			cp.add(call, "names no folder of the repo to take the skills from")
		} else {
			agent.From = path.Clean(from)
			if problem := sourceProblem(files.repo, agent.From); problem != "" {
				file.in("skills").in("from").add(fields["from"], "%s %s", agent.From, problem)
			}
		}
		options := cp.mapping(fields["options"], "only", "exclude", "requires")
		agent.Only = patterns(cp.in("only"), options["only"])
		agent.Exclude = patterns(cp.in("exclude"), options["exclude"])
		for _, e := range cp.in("requires").pairs(options["requires"]) {
			if command, ok := cp.in("requires").in(e.key).text(e.value); ok {
				agent.Requires[e.key] = command
			}
		}
		oneSource(files.repo, &first, agent, &list)
		agents = append(agents, agent)
	}
	overlappingAgents(files.repo, agents, &list)
	return agents, list
}

// sourceProblem says why the skills cannot come from the folder from of the repo: it is the repo
// root, whose skill folders no path of the repo is written under, or it is outside the repo.
func sourceProblem(repo, from string) string {
	switch {
	case from == ".":
		return "must be a folder inside the repo, not the repo root"
	case !filepath.IsLocal(filepath.FromSlash(from)) || !inRepo(repo, from):
		return "is outside the repo"
	}
	return ""
}

// oneSource reports a call that takes its skills from another folder than first, the first call
// of the profile that names one, since a machine records one source of skills, which the next
// apply cleans up.
func oneSource(repo string, first *SkillAgent, agent SkillAgent, list *Errors) {
	switch {
	case agent.From == "":
	case first.From == "":
		*first = agent
	case agent.From == first.From:
	case agent.At == first.At:
		at(repo, list, agent.At, "two agents() calls of this profile take skills from %s and %s; give each the same skills: { from }", first.From, agent.From)
	default:
		at(repo, list, agent.At, "skills %s takes its skills from %s, and skills %s of the m.skills call at %s from %s; every m.skills call of a profile takes them from one folder", agent.Dir, agent.From, first.Dir, first.At.Short(), first.From)
	}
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

// SkillFolders lists the skills in a folder of skills, as slash paths from it: a folder that
// holds a regular SKILL.md, directly in dir or in a group, a folder of dir that holds none. A
// skill's link is named after its last name, so the groups never reach the agents.
func SkillFolders(dir string) []string { return tree{}.skillFolders(dir) }

// SkillNamesClash finds two skill folders, as SkillFolders lists them, whose links would have
// the same name, ignoring case as macOS and Windows do.
func SkillNamesClash(folders []string) (a, b string, ok bool) {
	seen := map[string]string{}
	for _, folder := range folders {
		key := strings.ToLower(path.Base(folder))
		if first, found := seen[key]; found {
			return first, folder, true
		}
		seen[key] = folder
	}
	return "", "", false
}

// checkSkills reports what only the whole config shows: a skills folder of a profile that the
// profile also links, that lies in a folder it links, or that touches aqt-rig's own folders, as the
// profile's OS compares targets; and a source that is no folder of the repo, on which apply fails.
func checkSkills(files tree, profiles Profiles, plans map[string]Plan, list *Errors) {
	for _, name := range slices.Sorted(maps.Keys(plans)) {
		for _, agent := range profiles.Named[name].Skills {
			if problem := agentFolderProblem(agent, plans[name]); problem != "" {
				at(files.repo, list, agent.At, "skills %s %s", agent.Dir, problem)
			}
		}
	}
	for _, name := range slices.Sorted(maps.Keys(profiles.Named)) {
		for _, agent := range profiles.Named[name].Skills {
			if problem := sourceFolderProblem(files, agent.From); problem != "" {
				at(files.repo, list, agent.At, "skills: from: %s", problem)
			}
		}
	}
}

// sourceFolderProblem says why from, a source inside the repo, is no folder of skills: it is a file,
// or it does not exist, as a misspelt one or an empty folder git does not keep.
func sourceFolderProblem(files tree, from string) string {
	if from == "" || sourceProblem(files.repo, from) != "" {
		return ""
	}
	switch source := filepath.Join(files.repo, filepath.FromSlash(from)); {
	case files.isFile(source):
		return from + " is a file, not a folder of skills"
	case !files.isDir(source):
		if hint := Suggest(from, files.siblings(files.repo, from)); hint != "" {
			return from + " does not exist" + hint
		}
		return from + " does not exist; to keep a folder without skills, add " + from + "/.gitkeep"
	}
	return ""
}

// checkSkillNames reports two skills of a source whose links would have the same name, and a key
// of requires, or a name of only or exclude that is no pattern, that is no skill in the source of
// its call. A sync that commits a deleted skill makes such a name stale on every machine, so it
// is a problem for validate and the pre-push hook only, and no apply stops on it.
func checkSkillNames(files tree, profiles Profiles, list *Errors) {
	known := map[string][]string{}
	for _, name := range slices.Sorted(maps.Keys(profiles.Named)) {
		for _, agent := range profiles.Named[name].Skills {
			if agent.From == "" || sourceProblem(files.repo, agent.From) != "" || !files.isDir(filepath.Join(files.repo, filepath.FromSlash(agent.From))) {
				continue
			}
			folders, ok := known[agent.From]
			if !ok {
				folders = files.skillFolders(filepath.Join(files.repo, filepath.FromSlash(agent.From)))
				known[agent.From] = folders
				if a, b, clash := SkillNamesClash(folders); clash {
					at(files.repo, list, agent.At, "skills: %s and %s in %s would both be linked as %s; rename one", a, b, agent.From, path.Base(b))
				}
			}
			names := make([]string, len(folders))
			for i, folder := range folders {
				names[i] = path.Base(folder)
			}
			unknown := func(key, skill string, also []string) {
				if !slices.Contains(names, skill) && !slices.Contains(also, skill) {
					at(files.repo, list, agent.At, "skills: %s: %s is not a skill in %s%s", key, skill, agent.From, Suggest(skill, names))
				}
			}
			for _, patterns := range []struct {
				key   string
				names []string
			}{{"only", agent.Only}, {"exclude", agent.Exclude}} {
				for _, skill := range patterns.names {
					if !strings.ContainsAny(skill, "*?[") {
						unknown(patterns.key, skill, folders)
					}
				}
			}
			for _, skill := range slices.Sorted(maps.Keys(agent.Requires)) {
				unknown("requires", skill, nil)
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
