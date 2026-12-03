package config

import (
	"os"
	"path"
	"path/filepath"
	"strings"

	"go.yaml.in/yaml/v4"
)

// folderConfig is one folder's config.yaml.
type folderConfig struct {
	path      string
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

func readFolder(repo, folder string, list *Errors) folderConfig {
	dir := filepath.Join(repo, filepath.FromSlash(folder))
	file := filepath.Join(dir, configFile)
	part, p := readMapping(file, list, "clean", "link", "generate", "install", "after-link")
	return folderConfig{
		path:      file,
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
