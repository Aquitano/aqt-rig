// Package config reads the config repository: profiles, folder config.yaml files,
// rig.yaml, and the machine's own machine.yaml.
package config

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"go.yaml.in/yaml/v4"
)

// OS is the operating system a profile is written for.
type OS string

const (
	Linux   OS = "linux"
	Mac     OS = "mac"
	Windows OS = "windows"
)

// CurrentOS is the OS this binary runs on.
func CurrentOS() (OS, error) {
	switch runtime.GOOS {
	case "linux":
		return Linux, nil
	case "darwin":
		return Mac, nil
	case "windows":
		return Windows, nil
	}
	return "", fmt.Errorf("unsupported OS: %s", runtime.GOOS)
}

// DefaultProfile is the profile a machine without a remembered one uses.
func DefaultProfile(os OS) string {
	switch os {
	case Linux:
		return "lin"
	case Mac:
		return "mac"
	case Windows:
		return "win"
	}
	return ""
}

// Link asks for Target in the home folder to link to Source, a slash path relative to the repo.
type Link struct {
	Target string
	Source string
}

// Template renders Path (absolute) to the file the home folder's Target links to.
type Template struct {
	Target string
	Path   string
}

// Step is a shell command that runs in Dir when its check fails. An empty Check means
// `command -v Name`.
type Step struct {
	Name  string
	Run   string
	Check string
	Dir   string
}

// Plan is what a profile asks of a machine, with every folder it includes merged in order.
type Plan struct {
	Profile   string
	OS        OS
	Vars      map[string]string
	Links     []Link
	Templates []Template
	Clean     []string
	Install   []Step
	AfterLink []Step
	// Inputs are the files the plan was read from, as slash paths relative to the repo.
	Inputs []string
}

const configFile = "config.yaml"

// Profiles finds the profiles in a repo: the YAML files beside a folder's config.yaml.
func Profiles(repo string) (map[string]string, error) {
	matches, err := filepath.Glob(filepath.Join(repo, "*", "*.yaml"))
	if err != nil {
		return nil, err
	}
	slices.Sort(matches)
	found := map[string]string{}
	for _, path := range matches {
		if filepath.Base(path) == configFile || !isFile(filepath.Join(filepath.Dir(path), configFile)) {
			continue
		}
		name := strings.TrimSuffix(filepath.Base(path), ".yaml")
		if _, twice := found[name]; twice {
			return nil, &Error{path, fmt.Errorf("profile %s is defined twice", name)}
		}
		found[name] = path
	}
	return found, nil
}

// Load resolves a profile into the plan for a machine running os. An empty os takes the one
// the profile is for.
func Load(repo, profile string, os OS) (Plan, error) {
	profiles, err := Profiles(repo)
	if err != nil {
		return Plan{}, err
	}
	path, ok := profiles[profile]
	if !ok {
		names := make([]string, 0, len(profiles))
		for name := range profiles {
			names = append(names, name)
		}
		slices.Sort(names)
		return Plan{}, &Error{repo, fmt.Errorf("unknown profile %s (available: %s)", profile, strings.Join(names, ", "))}
	}
	spec, err := readMapping(path, "os", "include", "vars")
	if err != nil {
		return Plan{}, err
	}
	declared, err := decode[string](spec["os"])
	if err != nil {
		return Plan{}, &Error{path, err}
	}
	if os == "" {
		os = OS(declared)
	}
	if OS(declared) != os {
		return Plan{}, &Error{path, fmt.Errorf("profile %s is for %s, not %s", profile, declared, os)}
	}
	vars, err := StringMap(spec["vars"])
	if err != nil {
		return Plan{}, &Error{path, fmt.Errorf("vars: %w", err)}
	}
	includes, err := decode[[]string](spec["include"])
	if err != nil {
		return Plan{}, &Error{path, fmt.Errorf("include: %w", err)}
	}
	b := builder{repo: repo, plan: Plan{Profile: profile, OS: os, Vars: vars}}
	b.input(path)
	for _, folder := range includes {
		if err := b.include(filepath.Join(repo, filepath.FromSlash(folder))); err != nil {
			return Plan{}, err
		}
	}
	return b.plan, nil
}

type builder struct {
	repo string
	plan Plan
}

func (b *builder) input(path string) {
	if rel, err := filepath.Rel(b.repo, path); err == nil {
		b.plan.Inputs = append(b.plan.Inputs, filepath.ToSlash(rel))
	}
}

// include adds a folder's config.yaml. Its paths are relative to that folder, and a
// target a later folder declares again keeps its place with the later source.
func (b *builder) include(folder string) error {
	path := filepath.Join(folder, configFile)
	b.input(path)
	part, err := readMapping(path, "clean", "link", "generate", "install", "after-link")
	if err != nil {
		return err
	}
	clean, err := decode[[]string](part["clean"])
	if err != nil {
		return &Error{path, fmt.Errorf("clean: %w", err)}
	}
	b.plan.Clean = append(b.plan.Clean, clean...)

	links, err := pairs(part["link"])
	if err != nil {
		return &Error{path, fmt.Errorf("link: %w", err)}
	}
	for _, entry := range links {
		source, err := decode[string](entry.value)
		if err != nil {
			return &Error{path, fmt.Errorf("link %s: %w", entry.key, err)}
		}
		rel, err := b.fromRepo(filepath.Join(folder, filepath.FromSlash(source)))
		if err != nil {
			return &Error{path, fmt.Errorf("link %s: %w", entry.key, err)}
		}
		b.plan.Links = upsert(b.plan.Links, Link{entry.key, rel}, func(l Link) string { return l.Target })
	}

	templates, err := pairs(part["generate"])
	if err != nil {
		return &Error{path, fmt.Errorf("generate: %w", err)}
	}
	for _, entry := range templates {
		source, err := decode[string](entry.value)
		if err != nil {
			return &Error{path, fmt.Errorf("generate %s: %w", entry.key, err)}
		}
		file := filepath.Join(folder, filepath.FromSlash(source))
		b.input(file)
		b.plan.Templates = upsert(b.plan.Templates, Template{entry.key, file}, func(t Template) string { return t.Target })
	}

	install, err := readSteps(part["install"], folder)
	if err != nil {
		return &Error{path, err}
	}
	afterLink, err := readSteps(part["after-link"], folder)
	if err != nil {
		return &Error{path, err}
	}
	b.plan.Install = append(b.plan.Install, install...)
	b.plan.AfterLink = append(b.plan.AfterLink, afterLink...)
	return nil
}

var errStep = errors.New("a step needs name and run, and may have check")

func readSteps(node *yaml.Node, folder string) ([]Step, error) {
	if node == nil || node.Tag == "!!null" {
		return nil, nil
	}
	if node.Kind != yaml.SequenceNode {
		return nil, fmt.Errorf("line %d: expected a list of steps", node.Line)
	}
	steps := make([]Step, 0, len(node.Content))
	for _, itemNode := range node.Content {
		item, err := asMapping(itemNode)
		if err != nil {
			return nil, errStep
		}
		fields := map[string]string{}
		for key, value := range item {
			if key != "name" && key != "run" && key != "check" {
				return nil, errStep
			}
			text, err := decode[string](value)
			if err != nil {
				return nil, errStep
			}
			fields[key] = text
		}
		_, hasName := fields["name"]
		_, hasRun := fields["run"]
		if !hasName || !hasRun {
			return nil, errStep
		}
		steps = append(steps, Step{Name: fields["name"], Run: fields["run"], Check: fields["check"], Dir: folder})
	}
	return steps, nil
}

// fromRepo turns a path into a slash path relative to the repo, following links as
// Python's Path.resolve does.
func (b *builder) fromRepo(path string) (string, error) {
	root := resolve(b.repo)
	rel, err := filepath.Rel(root, resolve(path))
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("%s is outside the repo", path)
	}
	return filepath.ToSlash(rel), nil
}

// resolve follows links in the longest part of path that exists and keeps the rest as it is.
func resolve(path string) string {
	abs, err := filepath.Abs(path)
	if err != nil {
		return filepath.Clean(path)
	}
	rest := ""
	for dir := abs; ; dir = filepath.Dir(dir) {
		if resolved, err := filepath.EvalSymlinks(dir); err == nil {
			return filepath.Join(resolved, rest)
		}
		if filepath.Dir(dir) == dir {
			return abs
		}
		rest = filepath.Join(filepath.Base(dir), rest)
	}
}

func upsert[T any](list []T, item T, key func(T) string) []T {
	for i, existing := range list {
		if key(existing) == key(item) {
			list[i] = item
			return list
		}
	}
	return append(list, item)
}

func isFile(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular()
}
