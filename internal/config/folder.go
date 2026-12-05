package config

import (
	"maps"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"go.yaml.in/yaml/v4"

	"github.com/Aquitano/aqt-rig/internal/template"
)

// part is one module of a plan.
type part struct {
	path      string
	dir       string
	prefix    string
	clean     []string
	links     []entry
	templates []entry
	install   []Step
	afterLink []Step
}

// entry is a target in the home folder and the file it comes from: as the module writes it, as an
// absolute path, and the line that names it.
type entry struct {
	target  string
	written string
	path    string
	line    int
}

// part reads a module of the lock file.
func (profiles Profiles) part(name string, list *Errors) part {
	m := profiles.modules[name]
	p := problems{path: m.file, prefix: "module " + name + ": ", list: list}
	fields := p.mapping(m.node, moduleKeys...)
	return part{
		path:      m.file,
		dir:       m.dir,
		prefix:    p.prefix,
		clean:     p.in("clean").texts(fields["clean"]),
		links:     readEntries(p.in("link"), fields["link"], m.dir),
		templates: readEntries(p.in("generate"), fields["generate"], m.dir),
		install:   readSteps(p.in("install"), fields["install"], m.dir),
		afterLink: readSteps(p.in("after-link"), fields["after-link"], m.dir),
	}
}

func readEntries(p problems, node *yaml.Node, dir string) []entry {
	var entries []entry
	for _, e := range p.pairs(node) {
		if absent(e.value) {
			p.in(e.key).add(e.keyNode, "expected a path")
			continue
		}
		if source, ok := p.in(e.key).text(e.value); ok {
			entries = append(entries, entry{e.key, source, filepath.Join(dir, filepath.FromSlash(source)), e.value.Line})
		}
	}
	return entries
}

func readSteps(p problems, node *yaml.Node, dir string) []Step {
	if absent(node) {
		return nil
	}
	if node.Kind != yaml.SequenceNode {
		p.add(node, "expected a list of steps")
		return nil
	}
	var steps []Step
	for _, item := range node.Content {
		if item.Kind != yaml.MappingNode {
			p.add(item, "expected a step with name and run")
			continue
		}
		fields := p.mapping(item, "name", "run", "check")
		for _, required := range []string{"name", "run"} {
			if absent(fields[required]) {
				p.add(item, "%s is missing", required)
			}
		}
		name, hasName := p.in("name").text(fields["name"])
		run, hasRun := p.in("run").text(fields["run"])
		check, _ := p.in("check").text(fields["check"])
		if hasName && hasRun {
			steps = append(steps, Step{Name: name, Run: run, Check: check, Dir: dir})
		}
	}
	return steps
}

type item struct {
	text string
	node *yaml.Node
}

// items reads a list of single values with their nodes.
func (p problems) items(node *yaml.Node) []item {
	if absent(node) {
		return nil
	}
	if node.Kind != yaml.SequenceNode {
		p.add(node, "expected a list")
		return nil
	}
	items := make([]item, 0, len(node.Content))
	for _, child := range node.Content {
		if text, ok := p.text(child); ok {
			items = append(items, item{text, child})
		}
	}
	return items
}

func (p problems) texts(node *yaml.Node) []string {
	var texts []string
	for _, item := range p.items(node) {
		texts = append(texts, item.text)
	}
	return texts
}

// siblings lists what is in the folder that holds the slash path written relative to base,
// written the same way, so a misspelt name can be matched against them.
func (t tree) siblings(base, written string) []string {
	parent := path.Dir(strings.TrimSuffix(written, "/"))
	names := t.names(filepath.Join(base, filepath.FromSlash(parent)))
	for i, name := range names {
		names[i] = path.Join(parent, name)
	}
	return names
}

// SuggestFile returns Suggest's "did you mean" for a file that does not exist, among the names in
// its folder.
func SuggestFile(file string) string {
	name := filepath.Base(file)
	return Suggest(name, tree{}.siblings(filepath.Dir(file), name))
}

// Check reads rig.yaml, every profile, and once each every module a profile includes. It returns
// the plan of each profile whose OS is known, and every problem it found, link sources and
// templates that do not exist and templates that do not parse included.
func Check(repo string) (map[string]Plan, Errors) {
	return check(tree{repo: repo})
}

// CheckCommit is Check for a folder that holds only the build's inputs of a commit, as the
// pre-push hook writes it, with files everything the commit holds. It finds link sources,
// templates and skills in that listing, following links as a clone would, and so leaves out the
// syntax of templates and the files the folder does not hold: machines.yaml, a rig.lock.yaml at
// the root and skill-profiles.json.
func CheckCommit(dir string, files []CommitFile) Errors {
	_, list := check(listedTree(dir, files))
	return list
}

func check(files tree) (map[string]Plan, Errors) {
	repo := files.repo
	var list Errors
	profiles := readProfiles(repo, files, &list)
	lockProblem := slices.ContainsFunc(list, func(e *Error) bool { return e.Path == filepath.Join(repo, filepath.FromSlash(LockFile)) })
	switch {
	case !HasRig(repo):
		list = append(list, &Error{Path: filepath.Join(repo, rigFile), Message: "does not exist, and every config repository has one at its root"})
	case len(profiles.Named) == 0 && !lockProblem:
		list = append(list, &Error{Path: filepath.Join(repo, EntryFile), Message: "declares no profile; add one under profiles in " + EntryFile})
	}
	modules := map[string]part{}
	plans := map[string]Plan{}
	for _, name := range slices.Sorted(maps.Keys(profiles.Named)) {
		profile := profiles.Named[name]
		b := newBuilder(repo, &list, name, profile)
		for _, module := range profile.Include {
			m, read := modules[module]
			if !read {
				m = profiles.part(module, &list)
				files.checkSources(m, &list)
				modules[module] = m
			}
			b.add(m)
		}
		b.checkNesting()
		if profile.OS != "" {
			plans[name] = b.plan
		}
	}
	checkSkills(profiles.Skills, plans, &list)
	list = append(list, profiles.leftover...)
	checkMachinesFile(repo, profiles, !lockProblem, &list)
	checkRootLock(repo, &list)
	return plans, list.InRepo(repo)
}

func (t tree) checkSources(f part, list *Errors) {
	p := problems{path: f.path, prefix: f.prefix, list: list}
	dir := f.dir
	for _, link := range f.links {
		if !t.exists(link.path) {
			p.at(link.line, "link: %s: %s does not exist%s", link.target, link.written, Suggest(link.written, t.siblings(dir, link.written)))
		}
	}
	for _, entry := range f.templates {
		if !t.isFile(entry.path) {
			p.at(entry.line, "generate: %s: %s does not exist%s", entry.target, entry.written, Suggest(entry.written, t.siblings(dir, entry.written)))
			continue
		}
		if text, ok := t.template(entry.path); ok {
			if _, _, err := template.Render(text, nil, nil); err != nil {
				*list = append(*list, &Error{Path: entry.path, Message: err.Error()})
			}
		}
	}
}
