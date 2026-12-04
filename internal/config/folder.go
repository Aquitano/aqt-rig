package config

import (
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"go.yaml.in/yaml/v4"

	"github.com/Aquitano/aqt-rig/internal/template"
)

// folderConfig is one folder's config.yaml.
type folderConfig struct {
	path      string
	dir       string
	prefix    string
	clean     []string
	links     []entry
	templates []entry
	install   []Step
	afterLink []Step
}

// entry is a target in the home folder and the file it comes from: as config.yaml writes it,
// as an absolute path, and the line that names it.
type entry struct {
	target  string
	written string
	path    string
	line    int
}

// part reads what a profile includes: a module declared inline, else a folder's config.yaml.
func (profiles Profiles) part(repo, name string, list *Errors) folderConfig {
	if m, ok := profiles.modules[name]; ok {
		p := problems{path: m.file, prefix: "module " + name + ": ", list: list}
		return readPart(p.mapping(m.node, moduleKeys...), p, m.file, m.dir)
	}
	return readFolder(repo, name, list)
}

func readFolder(repo, folder string, list *Errors) folderConfig {
	dir := filepath.Join(repo, filepath.FromSlash(folder))
	file := filepath.Join(dir, configFile)
	part, p := readMapping(file, list, "clean", "link", "generate", "install", "after-link")
	return readPart(part, p, file, dir)
}

func readPart(part mapping, p problems, file, dir string) folderConfig {
	return folderConfig{
		path:      file,
		dir:       dir,
		prefix:    p.prefix,
		clean:     p.in("clean").texts(part["clean"]),
		links:     readEntries(p.in("link"), part["link"], dir),
		templates: readEntries(p.in("generate"), part["generate"], dir),
		install:   readSteps(p.in("install"), part["install"], dir),
		afterLink: readSteps(p.in("after-link"), part["after-link"], dir),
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
func siblings(base, written string) []string {
	parent := path.Dir(strings.TrimSuffix(written, "/"))
	entries, err := os.ReadDir(filepath.Join(base, filepath.FromSlash(parent)))
	if err != nil {
		return nil
	}
	names := make([]string, 0, len(entries))
	for _, e := range entries {
		names = append(names, path.Join(parent, e.Name()))
	}
	return names
}

// Check reads rig.yaml, every profile, and once each the config.yaml of every folder a profile
// includes. It returns the plan of each profile whose OS is known, and every problem it found,
// link sources and templates that do not exist and templates that do not parse included.
func Check(repo string) (map[string]Plan, Errors) {
	var list Errors
	rig := readRig(repo, &list)
	profiles := readProfiles(repo, &list)
	lockProblem := slices.ContainsFunc(list, func(e *Error) bool { return e.Path == filepath.Join(repo, filepath.FromSlash(rig.LockPath())) })
	switch {
	case !HasRig(repo):
		list = append(list, &Error{Path: filepath.Join(repo, rigFile), Message: "does not exist, and every config repository has one at its root"})
	case len(profiles.Named) == 0 && !lockProblem:
		list = append(list, &Error{Path: filepath.Join(repo, profiles.File), Message: "declares no profile; add one under profiles in " + profiles.File})
	}
	folders := map[string]folderConfig{}
	plans := map[string]Plan{}
	for _, name := range slices.Sorted(maps.Keys(profiles.Named)) {
		profile := profiles.Named[name]
		b := newBuilder(repo, &list, name, profile)
		for _, folder := range profile.Include {
			f, read := folders[folder]
			if !read {
				_, isModule := profiles.modules[folder]
				if !isModule && !isFile(filepath.Join(repo, filepath.FromSlash(folder), configFile)) {
					continue
				}
				f = profiles.part(repo, folder, &list)
				checkSources(f, &list)
				folders[folder] = f
			}
			b.add(f)
		}
		b.checkNesting()
		if profile.OS != "" {
			plans[name] = b.plan
		}
	}
	checkSkills(profiles.Skills, plans, &list)
	list = append(list, profiles.leftover...)
	checkMachinesFile(repo, profiles, !lockProblem, &list)
	if rig.Config == TypeScript {
		checkLockPlace(repo, rig, &list)
	}
	checkExtensionsFolder(repo, rig, &list)
	if rig.lockLine > 0 {
		list = append(list, &Error{Path: filepath.Join(repo, rigFile), Line: rig.lockLine, Message: "lock: says where " + LockFile + " lives, and a repo without config: ts has none; remove it"})
	}
	if rig.Hooks.PrePush && (rig.Config != TypeScript || rig.Lock != LockCommitted) {
		list = append(list, &Error{Path: filepath.Join(repo, rigFile), Line: rig.prePushLine, Message: "hooks: pre-push: checks a committed " + LockFile + ", so it needs config: ts and lock: committed"})
	}
	return plans, list
}

func checkSources(f folderConfig, list *Errors) {
	p := problems{path: f.path, prefix: f.prefix, list: list}
	dir := f.dir
	for _, link := range f.links {
		if _, err := os.Stat(link.path); err != nil {
			p.at(link.line, "link: %s: %s does not exist%s", link.target, link.written, Suggest(link.written, siblings(dir, link.written)))
		}
	}
	for _, t := range f.templates {
		if !isFile(t.path) {
			p.at(t.line, "generate: %s: %s does not exist%s", t.target, t.written, Suggest(t.written, siblings(dir, t.written)))
			continue
		}
		if text, err := template.ReadFile(t.path); err == nil {
			if _, _, err := template.Render(text, nil, nil); err != nil {
				*list = append(*list, &Error{Path: t.path, Message: err.Error()})
			}
		}
	}
}
