// Package config reads the config repository: profiles, folder config.yaml files,
// rig.yaml, and the machine's own machine.yaml.
package config

import (
	"fmt"
	"maps"
	"os"
	"path"
	"path/filepath"
	"regexp"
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

func validOS(os OS) bool {
	return os == Linux || os == Mac || os == Windows
}

var osNames = []string{string(Linux), string(Mac), string(Windows)}

// Profile is one entry of rig.yaml's profiles: an OS and the folders it includes, in order.
type Profile struct {
	OS      OS
	Include []string
	Vars    map[string]string
}

// Profiles are the profiles rig.yaml declares, and the one each OS uses by default.
type Profiles struct {
	Named   map[string]Profile
	Default map[OS]string
	// File is where the profiles are written: rig.ts in a TypeScript repo, else rig.yaml.
	File string
	// Skills is the skills block, the same for every profile.
	Skills Skills
	// modules are the modules rig.yaml or rig.lock.yaml declare inline, by name.
	modules map[string]moduleSource
	// skillProblems are the problems of the skills block alone.
	skillProblems Errors
	// leftover is a skill-profiles.json that is still there; it fails only the skills, not the
	// profiles.
	leftover Errors
}

// moduleSource is a module written inline: what config.yaml would hold, the folder its paths
// are relative to, and the file to name in a problem.
type moduleSource struct {
	node *yaml.Node
	dir  string
	file string
}

// LoadProfiles reads the profiles and the defaults in rig.yaml, or in rig.lock.yaml for a repo
// that writes them in TypeScript. A repo without rig.yaml has none.
func LoadProfiles(repo string) (Profiles, error) {
	var list Errors
	profiles := readProfiles(repo, &list)
	if len(list) > 0 {
		return Profiles{}, list
	}
	return profiles, nil
}

func readProfiles(repo string, list *Errors) Profiles {
	profiles := Profiles{
		Named: map[string]Profile{}, Default: map[OS]string{}, File: rigFile, modules: map[string]moduleSource{},
		Skills: Skills{Source: DefaultSkillSource, Requires: map[string]string{}},
	}
	path := filepath.Join(repo, rigFile)
	if !isFile(path) {
		return profiles
	}
	top, p := readMapping(path, list, rigKeys...)
	entry := filepath.Join(repo, EntryFile)
	format, _ := p.text(top["config"])
	if Format(format) == TypeScript {
		top = readLock(repo, list)
		p = problems{path: entry, list: list}
		entryText, _ := readIfExists(entry)
		for _, e := range p.pairs(top["profiles"]) {
			setLine(e.value, keyLine(entryText, e.key))
		}
		setLine(top["default"], keyLine(entryText, "default"))
		setLine(top["skills"], keyLine(entryText, "skills"))
	}
	for _, e := range p.in("modules").pairs(top["modules"]) {
		profiles.modules[e.key] = readModuleSource(repo, p, e)
	}
	for _, e := range p.in("profiles").pairs(top["profiles"]) {
		profiles.Named[e.key] = readProfile(repo, p.in("profile "+e.key), e.value, profiles.modules)
	}
	readDefaults(p.in("default"), top["default"], profiles)
	writtenIn := rigFile
	if Format(format) == TypeScript {
		writtenIn = EntryFile
	}
	profiles.File = writtenIn
	var ignored Errors
	profiles.Skills, profiles.skillProblems = readSkills(repo, p.in("skills"), top["skills"], readRig(repo, &ignored))
	*list = append(*list, profiles.skillProblems...)
	legacy(repo, writtenIn, &profiles.leftover)
	return profiles
}

// readModuleSource reads where a module's paths start. A module rig.ts declared is named
// file#export, and its problems are on the line of the file that exports it.
func readModuleSource(repo string, p problems, e pair) moduleSource {
	m := moduleSource{node: e.value, dir: repo, file: p.path}
	if dir, ok := p.in("modules").in(e.key).in("dir").text(lookupOrNil(e.value, "dir")); ok {
		m.dir = filepath.Join(repo, filepath.FromSlash(dir))
	}
	if file, export, ok := strings.Cut(e.key, "#"); ok {
		m.file = filepath.Join(repo, filepath.FromSlash(file))
		text, _ := readIfExists(m.file)
		setLine(e.value, exportLine(text, export))
	}
	return m
}

func lookupOrNil(node *yaml.Node, key string) *yaml.Node {
	if absent(node) {
		return nil
	}
	return lookup(node, key)
}

// setLine puts every node of a tree on one line, so a problem in a part of rig.lock.yaml is
// reported on the line of the TypeScript that declared it.
func setLine(node *yaml.Node, line int) {
	if node == nil {
		return
	}
	node.Line = line
	for _, child := range node.Content {
		setLine(child, line)
	}
}

// keyLine is the first line of text that writes key as an object key, or 0.
func keyLine(text, key string) int {
	return firstLine(text, regexp.MustCompile(`^\s*["']?`+regexp.QuoteMeta(key)+`["']?\s*:`))
}

// exportLine is the line of text that exports name, or 0.
func exportLine(text, name string) int {
	return firstLine(text, regexp.MustCompile(`^\s*export\s+(const|let|var)\s+`+regexp.QuoteMeta(name)+`\b`))
}

func firstLine(text string, pattern *regexp.Regexp) int {
	for i, line := range strings.Split(text, "\n") {
		if pattern.MatchString(line) {
			return i + 1
		}
	}
	return 0
}

// readProfile reads one profile. Its OS is empty when it is missing or none of the OSes.
func readProfile(repo string, p problems, node *yaml.Node, modules map[string]moduleSource) Profile {
	spec := p.mapping(node, "os", "include", "vars")
	var profile Profile
	if absent(spec["os"]) {
		p.add(node, "os is missing")
	} else if os, ok := p.in("os").text(spec["os"]); ok && validOS(OS(os)) {
		profile.OS = OS(os)
	} else if ok {
		p.in("os").add(spec["os"], "%s is none of linux, mac, windows%s", os, Suggest(os, osNames))
	}
	for _, folder := range p.in("include").items(spec["include"]) {
		dir := filepath.Join(repo, filepath.FromSlash(folder.text))
		_, isModule := modules[folder.text]
		switch {
		case isModule:
		case !isDir(dir):
			p.in("include").add(folder.node, "%s does not exist%s", folder.text, Suggest(folder.text, siblings(repo, folder.text)))
		case !isFile(filepath.Join(dir, configFile)):
			p.in("include").add(folder.node, "%s has no %s", folder.text, configFile)
		}
		profile.Include = append(profile.Include, folder.text)
	}
	profile.Vars = p.in("vars").stringMap(spec["vars"])
	return profile
}

func readDefaults(p problems, node *yaml.Node, profiles Profiles) {
	names := slices.Sorted(maps.Keys(profiles.Named))
	for _, entry := range p.pairs(node) {
		os := OS(entry.key)
		if !validOS(os) {
			p.add(entry.keyNode, "%s is not an OS (linux, mac, windows)%s", entry.key, Suggest(entry.key, osNames))
			continue
		}
		name, ok := p.in(entry.key).text(entry.value)
		if !ok {
			continue
		}
		profile, found := profiles.Named[name]
		switch {
		case !found:
			p.in(entry.key).add(entry.value, "no profile is called %s%s", name, Suggest(name, names))
		case profile.OS != "" && profile.OS != os:
			p.in(entry.key).add(entry.value, "profile %s is for %s", name, profile.OS)
		default:
			profiles.Default[os] = name
		}
	}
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

// Load resolves a profile into the plan for a machine running os. An empty os takes the one
// the profile is for.
func Load(repo, profile string, os OS) (Plan, error) {
	profiles, err := LoadProfiles(repo)
	if err != nil {
		return Plan{}, err
	}
	path := filepath.Join(repo, rigFile)
	if !HasRig(repo) {
		return Plan{}, fmt.Errorf("%s has no %s, so it is no config repository", repo, rigFile)
	}
	if profile == "" {
		return Plan{}, profiles.noDefault(repo, os)
	}
	spec, ok := profiles.Named[profile]
	if !ok {
		names := slices.Sorted(maps.Keys(profiles.Named))
		return Plan{}, &Error{Path: path, Cause: ErrUnknownProfile, Message: fmt.Sprintf("unknown profile %s (available: %s)%s", profile, strings.Join(names, ", "), Suggest(profile, names))}
	}
	if os == "" {
		os = spec.OS
	}
	if spec.OS != os {
		return Plan{}, &Error{Path: path, Message: fmt.Sprintf("profile %s is for %s, not %s", profile, spec.OS, os)}
	}
	var list Errors
	b := newBuilder(repo, &list, profile, spec)
	for _, folder := range spec.Include {
		b.add(profiles.part(repo, folder, &list))
	}
	b.checkNesting()
	if len(list) > 0 {
		return Plan{}, list
	}
	return b.plan, nil
}

type builder struct {
	repo string
	list *Errors
	plan Plan
	// declared is where each target of the plan is written, for a problem found once every
	// folder is merged.
	declared map[string]declared
}

type declared struct {
	problems problems
	line     int
}

func newBuilder(repo string, list *Errors, name string, profile Profile) *builder {
	b := &builder{repo: repo, list: list, plan: Plan{Profile: name, OS: profile.OS, Vars: profile.Vars}, declared: map[string]declared{}}
	b.input(filepath.Join(repo, rigFile))
	return b
}

func (b *builder) input(path string) {
	if rel, err := filepath.Rel(b.repo, path); err == nil {
		b.plan.Inputs = append(b.plan.Inputs, filepath.ToSlash(rel))
	}
}

// add merges a folder's config.yaml into the plan. A target a later folder declares again
// keeps its place with the later source.
func (b *builder) add(f folderConfig) {
	b.input(f.path)
	b.plan.Clean = append(b.plan.Clean, f.clean...)
	p := problems{path: f.path, prefix: f.prefix, list: b.list}
	for _, link := range f.links {
		if holdsHome(link.target) {
			b.once(p, link.line, "link: %s: is the home folder or a folder above it, and a link there would move the home folder aside", link.target)
			continue
		}
		if namesParent(link.target) {
			b.once(p, link.line, "link: %s: names .. after a name, which a link to a folder there can lead into the repo; write the path without it", link.target)
			continue
		}
		rel, err := b.fromRepo(link.path)
		if err != nil {
			problems{path: f.path, list: b.list}.at(link.line, "link: %s: %v", link.target, err)
			continue
		}
		b.plan.Links = upsert(b.plan.Links, Link{link.target, rel}, func(l Link) string { return l.Target })
		b.declared["link "+link.target] = declared{p.in("link"), link.line}
	}
	for _, t := range f.templates {
		if holdsHome(t.target) {
			b.once(p, t.line, "generate: %s: is the home folder or a folder above it, which a file cannot replace", t.target)
			continue
		}
		if namesParent(t.target) {
			b.once(p, t.line, "generate: %s: names .. after a name, which a link to a folder there can lead into the repo; write the path without it", t.target)
			continue
		}
		b.input(t.path)
		b.plan.Templates = upsert(b.plan.Templates, Template{t.target, t.path}, func(t Template) string { return t.Target })
		b.declared["generate "+t.target] = declared{p.in("generate"), t.line}
	}
	b.plan.Install = append(b.plan.Install, f.install...)
	b.plan.AfterLink = append(b.plan.AfterLink, f.afterLink...)
}

// once adds a problem unless the list holds it already, since every profile that includes a
// folder reads it again.
func (b *builder) once(p problems, line int, format string, args ...any) {
	problem := &Error{Path: p.path, Line: line, Message: p.prefix + fmt.Sprintf(format, args...)}
	if !slices.ContainsFunc(*b.list, func(e *Error) bool { return *e == *problem }) {
		*b.list = append(*b.list, problem)
	}
}

// namesParent says whether a target has a .. after a name other than ~. That name may be a link
// to a folder, and .. then leads to that folder's parent, which the plain path does not show.
func namesParent(target string) bool {
	afterName := false
	for _, name := range strings.FieldsFunc(target, func(r rune) bool { return r == '/' || r == '\\' }) {
		switch name {
		case "..":
			if afterName {
				return true
			}
		case "~", ".":
		default:
			afterName = true
		}
	}
	return false
}

// holdsHome says whether a target is the home folder or a folder above it: ~, ~/.., / or a
// drive's root.
func holdsHome(target string) bool {
	slash := strings.ReplaceAll(target, `\`, "/")
	if rest, ok := strings.CutPrefix(slash+"/", "~/"); ok {
		rest = path.Clean(rest)
		return rest == "." || strings.Trim(strings.ReplaceAll(rest, "..", ""), "/") == ""
	}
	clean := path.Clean(slash)
	return clean == "/" || len(clean) <= 3 && len(clean) >= 2 && clean[1] == ':'
}

// checkNesting reports a target inside the folder of a link target: the link makes that folder
// lead into the repo, so the target would write into the repo. A link inside it to the very
// file the outer link already reaches changes nothing and stays allowed.
func (b *builder) checkNesting() {
	fold := b.plan.OS == Mac || b.plan.OS == Windows
	key := func(target string) string {
		k := path.Clean(strings.ReplaceAll(target, `\`, "/"))
		if fold {
			k = strings.ToLower(k)
		}
		return k
	}
	// rest keeps the case the target is written in, since it names a file under the outer source.
	inside := func(target string) (Link, string, bool) {
		for _, outer := range b.plan.Links {
			if outerKey := key(outer.Target) + "/"; strings.HasPrefix(key(target), outerKey) {
				names := strings.Split(path.Clean(strings.ReplaceAll(target, `\`, "/")), "/")
				return outer, strings.Join(names[strings.Count(outerKey, "/"):], "/"), true
			}
		}
		return Link{}, "", false
	}
	for _, link := range b.plan.Links {
		if outer, rest, ok := inside(link.Target); ok && key(link.Source) != key(path.Join(outer.Source, rest)) {
			d := b.declared["link "+link.Target]
			b.once(d.problems, d.line, "%s: is inside %s, which links into the repo, so this link would be made in the repo; link the folder or the files in it, not both", link.Target, outer.Target)
		}
	}
	for _, t := range b.plan.Templates {
		if outer, _, ok := inside(t.Target); ok {
			d := b.declared["generate "+t.Target]
			b.once(d.problems, d.line, "%s: is inside %s, which links into the repo, so this file would be written into the repo", t.Target, outer.Target)
		}
	}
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

func isDir(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}

// noDefault is the error of a machine that needs the default profile for os when the repo has
// none, or has no profile at all.
func (p Profiles) noDefault(repo string, os OS) error {
	path := filepath.Join(repo, p.File)
	if len(p.Named) == 0 {
		return &Error{Path: path, Message: "declares no profile; add one under profiles in " + p.File}
	}
	if len(p.For(os)) == 0 {
		return &Error{Path: path, Message: fmt.Sprintf("no profile is for %s; the profiles are:\n%s\nadd a profile for %s under profiles in %s", os, p.Describe(), os, p.File)}
	}
	return &Error{Path: path, Message: fmt.Sprintf("no profile is the default for %s; the profiles are:\n%s\nrun aqt-rig init --profile <name>, or add %s: <name> under default in %s", os, p.Describe(), os, p.File)}
}

// Describe lists the profiles, one per line with the OS each is for.
func (p Profiles) Describe() string {
	names := slices.Sorted(maps.Keys(p.Named))
	width := 0
	for _, name := range names {
		width = max(width, len(name))
	}
	lines := make([]string, len(names))
	for i, name := range names {
		lines[i] = fmt.Sprintf("  %-*s  %s", width, name, p.Named[name].OS)
	}
	return strings.Join(lines, "\n")
}

// For lists the profiles for os.
func (p Profiles) For(os OS) []string {
	var names []string
	for _, name := range slices.Sorted(maps.Keys(p.Named)) {
		if p.Named[name].OS == os {
			names = append(names, name)
		}
	}
	return names
}
