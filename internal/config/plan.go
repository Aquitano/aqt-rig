// Package config reads the config repository: rig.yaml, the profiles and modules rig.ts builds,
// and the machine's own machine.yaml.
package config

import (
	"cmp"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"unicode"

	"github.com/Aquitano/aqt-rig/internal/doc"
	"github.com/Aquitano/aqt-rig/internal/links"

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

// Profile is one profile of rig.ts: an OS and the calls its body made, in the order made.
type Profile struct {
	OS    OS
	At    Site
	Calls []Call
	// Skills are the folders its m.skills calls link the shared skills into.
	Skills []SkillAgent
	// skillCalls keep the options as written for plan and module update.
	skillCalls []rawSkills
}

// Profiles are the profiles rig.ts declares, and the one each OS uses by default.
type Profiles struct {
	Named   map[string]Profile
	Default map[OS]string
	// skillProblems are the problems of the m.skills calls alone.
	skillProblems Errors
	// Keep imports separate since rig.ts can read the same files as the config loader.
	files   []string
	imports map[string][]byte
	rigData []byte
	built   bool
}

// LoadProfiles reads the profiles and the defaults rig.ts built. A repo without rig.yaml has none.
func LoadProfiles(repo string) (Profiles, error) {
	var list Errors
	profiles := readProfiles(repo, tree{repo: repo}, &list)
	if len(list) > 0 {
		return Profiles{}, list.InRepo(repo)
	}
	return profiles, nil
}

type rawPlan struct {
	At       Site `json:"at"`
	Profiles map[string]struct {
		OS     OS          `json:"os"`
		At     Site        `json:"at"`
		Calls  []rawCall   `json:"calls"`
		Skills []rawSkills `json:"skills"`
	} `json:"profiles"`
}

type rawSkills struct {
	At      Site           `json:"at"`
	Dir     string         `json:"dir"`
	From    string         `json:"from"`
	Options map[string]any `json:"options"`
}

func readProfiles(repo string, files tree, list *Errors) Profiles {
	profiles := Profiles{Named: map[string]Profile{}, Default: map[OS]string{}}
	if !HasRig(repo) {
		return profiles
	}
	before := len(*list)
	_, data := readRig(repo, list)
	built := readPlan(repo, list, len(*list) > before)
	profiles.files, profiles.built = slices.Sorted(maps.Keys(built.Files)), built.Plan != nil
	profiles.rigData, profiles.imports = data, built.Files
	entry := filepath.Join(repo, EntryFile)
	p := problems{path: entry, list: list}
	var raw rawPlan
	var top mapping
	if built.Plan != nil {
		if err := json.Unmarshal(built.Plan, &raw); err != nil {
			*list = append(*list, &Error{Path: entry, Message: "did not build a plan: " + err.Error()})
		}
		top, _ = parseMapping(entry, built.Plan, list, "at", "profiles", "default", "skills")
	}
	setLine(top["default"], raw.At.Line())
	rigCall := problems{path: filepath.Join(repo, filepath.FromSlash(cmp.Or(raw.At.File(), EntryFile))), list: list}
	for _, name := range slices.Sorted(maps.Keys(raw.Profiles)) {
		rp := raw.Profiles[name]
		profile := Profile{OS: rp.OS, At: rp.At, skillCalls: rp.Skills}
		if !validOS(rp.OS) {
			p.at(rp.At.Line(), "profile %s: os: %s is none of linux, mac, windows%s", name, rp.OS, Suggest(string(rp.OS), osNames))
			profile.OS = ""
		}
		for _, rc := range rp.Calls {
			c, err := rc.call()
			site := cmp.Or(rc.At, rp.At)
			if err != nil {
				at(repo, list, site, "profile %s: %v", name, err)
				continue
			}
			profile.Calls = append(profile.Calls, c)
		}
		var problems Errors
		profile.Skills, problems = readSkills(files, lookup(lookup(top["profiles"], name), "skills"))
		for _, problem := range problems {
			if !slices.ContainsFunc(profiles.skillProblems, func(e *Error) bool { return *e == *problem }) {
				profiles.skillProblems = append(profiles.skillProblems, problem)
			}
		}
		profiles.Named[name] = profile
	}
	if top["skills"] != nil {
		problems{path: rigCall.path, list: &profiles.skillProblems}.at(raw.At.Line(), "skills: rig() takes no skills now; pass them to agents(m, { skills }) from the copy aqt-rig module add agents makes, or call m.skills(dir, from, { only, exclude, requires }) in each profile that links them")
	}
	readDefaults(rigCall.in("default"), top["default"], profiles)
	*list = append(*list, profiles.skillProblems...)
	return profiles
}

// at adds a problem on the line of the call site names, once, since every profile that calls a
// module makes the same calls again.
func at(repo string, list *Errors, site Site, format string, args ...any) {
	problem := &Error{Path: filepath.Join(repo, filepath.FromSlash(site.File())), Line: site.Line(), Message: fmt.Sprintf(format, args...)}
	if !slices.ContainsFunc(*list, func(e *Error) bool { return *e == *problem }) {
		*list = append(*list, problem)
	}
}

// setLine puts every node of a tree on one line, so a problem in a part of the plan is reported on
// the line of the call that took it.
func setLine(node *yaml.Node, line int) {
	if node == nil {
		return
	}
	node.Line = line
	for _, child := range node.Content {
		setLine(child, line)
	}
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

// Plan is what a profile asks of a machine: its calls in the order apply makes them.
type Plan struct {
	Profile string
	OS      OS
	Calls   []Call
	// Inputs are the files the plan was read from, and the scripts and unchanged() paths its steps
	// name, as slash paths relative to the repo.
	Inputs []string
	// Read is what the inputs held that the plan was read from, nil for one that was not there. The
	// disk may not hold it any more.
	Read    map[string][]byte
	Imports map[string][]byte
	repo    string
}

// Of lists the calls of one kind, in order.
func (p Plan) Of(kind CallKind) []Call {
	var calls []Call
	for _, c := range p.Calls {
		if c.Kind == kind {
			calls = append(calls, c)
		}
	}
	return calls
}

// SourceMissing says that the source of a link does not exist, with the close name validate
// would suggest.
func (p Plan) SourceMissing(source string) string {
	return tree{}.missing(p.repo, source)
}

// Load resolves a profile into the plan for a machine running os. An empty os takes the one
// the profile is for.
func Load(repo, profile string, os OS) (Plan, error) {
	profiles, err := LoadProfiles(repo)
	if err != nil {
		return Plan{}, err
	}
	spec, err := profiles.checked(repo, profile, os)
	if err != nil {
		return Plan{}, err
	}
	var list Errors
	plan := planOf(tree{repo: repo}, profile, spec, profiles, &list)
	if len(list) > 0 {
		return Plan{}, list.InRepo(repo)
	}
	return plan, nil
}

func (p Profiles) checked(repo, profile string, os OS) (Profile, error) {
	if !HasRig(repo) {
		return Profile{}, fmt.Errorf("%s has no %s, so it is no config repository", repo, rigFile)
	}
	path := EntryFile
	if profile == "" || len(p.Named) == 0 {
		return Profile{}, p.noDefault(os)
	}
	spec, ok := p.Named[profile]
	if !ok {
		names := slices.Sorted(maps.Keys(p.Named))
		return Profile{}, &Error{Path: path, Cause: ErrUnknownProfile, Message: fmt.Sprintf("unknown profile %s (available: %s)%s", profile, strings.Join(names, ", "), Suggest(profile, names))}
	}
	if os != "" && spec.OS != os {
		return Profile{}, &Error{Path: path, Message: fmt.Sprintf("profile %s is for %s, not %s", profile, spec.OS, os)}
	}
	var list Errors
	checkCalls(tree{repo: repo}, spec, &list)
	if len(list) > 0 {
		return Profile{}, list.InRepo(repo)
	}
	return spec, nil
}

// planOf is the plan of a profile, with the values the repo holds for the keys sync() wraps.
func planOf(files tree, name string, profile Profile, from Profiles, list *Errors) Plan {
	calls, shared, problems := withPreferences(files, profile.Calls)
	for _, problem := range problems {
		if !slices.ContainsFunc(*list, func(e *Error) bool { return *e == *problem }) {
			*list = append(*list, problem)
		}
	}
	read := map[string][]byte{rigFile: from.rigData}
	inputs := slices.Concat([]string{rigFile}, from.files)
	for _, preference := range shared {
		inputs = append(inputs, preference.name)
		read[preference.name] = preference.data
	}
	for _, c := range profile.Calls {
		for _, action := range []Action{c.Check, c.Run} {
			if (action.Kind == Script || action.Kind == Unchanged) && !slices.Contains(inputs, action.Arg) {
				inputs = append(inputs, action.Arg)
			}
		}
	}
	return Plan{Profile: name, OS: profile.OS, Calls: calls, Inputs: inputs, Read: read, Imports: from.imports, repo: files.repo}
}

// checkSources finds the files of the repo a profile's calls name that do not exist. Apply
// reports each where it meets it, so only validate and the build fail on them.
func checkSources(files tree, profile Profile, list *Errors) {
	repo := files.repo
	for _, c := range profile.Calls {
		type source struct{ label, path string }
		var sources []source
		switch c.Kind {
		case LinkCall:
			sources = append(sources, source{"", c.Source})
		case StepCall:
			for _, action := range []Action{c.Check, c.Run} {
				if action.Kind == Script || action.Kind == Unchanged {
					sources = append(sources, source{string(action.Kind) + "(): ", action.Arg})
				}
			}
		case FileCall, CleanCall:
		}
		for _, s := range sources {
			if inRepo(repo, s.path) && !files.exists(filepath.Join(repo, filepath.FromSlash(s.path))) {
				at(repo, list, c.At, "%s: %s%s", c.What(), s.label, files.missing(repo, s.path))
			}
		}
	}
}

// inRepo says whether a slash path of the repo stays in it, following links.
func inRepo(repo, path string) bool {
	rel, err := filepath.Rel(links.Canonical(repo), links.Canonical(filepath.Join(repo, filepath.FromSlash(path))))
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// checkCalls checks what spans two calls of a profile, and the paths each call names.
func checkCalls(files tree, profile Profile, list *Errors) {
	repo := files.repo
	seen := seenCalls{os: profile.OS, links: map[string]Call{}, parts: map[string][]Call{}, steps: map[string]Call{}, undos: map[undoKey]Call{}}
	for _, c := range profile.Calls {
		problem := func(format string, args ...any) { at(repo, list, c.At, c.What()+": "+format, args...) }
		if (c.Kind == LinkCall || c.Kind == FileCall) && !targetIsSafe(c, profile.OS, problem) {
			continue
		}
		seen.check(repo, c, problem)
	}
	for _, target := range slices.Sorted(maps.Keys(seen.parts)) {
		checkLeaves(repo, seen.parts[target], list)
	}
	checkNesting(repo, profile.OS, profile.Calls, list)
}

// targetIsSafe reports a target that would move the home folder aside, lead into the repo or
// take over a folder of aqt-rig's own files.
func targetIsSafe(c Call, os OS, problem func(format string, args ...any)) bool {
	switch {
	case holdsHome(c.Target):
		problem("is the home folder or a folder above it, which would move the home folder aside")
	case strings.Contains(c.Target, `\`):
		problem("holds a backslash, which Windows reads as a folder separator; write the path with /")
	case namesParent(c.Target):
		problem("names .. after a name, which a link to a folder there can lead into the repo; write the path without it")
	default:
		how, folder := touchesOwnFolder(c.Target, os)
		if how == "" {
			return true
		}
		problem("%s %s, where aqt-rig keeps its own files", how, folder)
	}
	return false
}

// ownFolders are the folders under the home folder that hold aqt-rig's own files: machine.yaml
// and the report token, and the state.
var ownFolders = []string{"~/.config/aqt-rig", "~/.local/state/aqt-rig"}

// touchesOwnFolder says how a target touches one of ownFolders: it is the folder, lies in it or
// holds it. how is empty when it does none of these.
func touchesOwnFolder(target string, os OS) (how, folder string) {
	written := targetKey(target, os)
	for _, folder := range ownFolders {
		switch own := targetKey(folder, os); {
		case written == own:
			return "is", folder
		case inside(written, own):
			return "lies in", folder
		case inside(own, written):
			return "holds", folder
		}
	}
	return "", ""
}

// targetKey is a target as a profile for os compares it: slashed and clean, and on macOS and
// Windows, whose file systems ignore case, with each letter folded as strings.EqualFold folds it.
func targetKey(target string, os OS) string {
	key := path.Clean(strings.ReplaceAll(target, `\`, "/"))
	if os == Mac || os == Windows {
		key = foldCase(key)
	}
	return key
}

func foldCase(s string) string {
	return strings.Map(func(r rune) rune {
		lowest := r
		for f := unicode.SimpleFold(r); f != r; f = unicode.SimpleFold(f) {
			lowest = min(lowest, f)
		}
		return lowest
	}, s)
}

// inside says whether the key of a target lies in the folder of another key.
func inside(key, folder string) bool {
	return strings.HasPrefix(key, folder+"/")
}

// seenCalls are the links, file parts and steps of a profile so far, by target key and by name,
// and the steps with an undo by that undo.
type seenCalls struct {
	os    OS
	links map[string]Call
	parts map[string][]Call
	steps map[string]Call
	undos map[undoKey]Call
}

// undoKey is a step's undo with its env as declared, which two steps of a profile never share.
type undoKey struct {
	undo Action
	env  string
}

// check reports what c clashes with among the calls before it, and remembers it.
func (s seenCalls) check(repo string, c Call, problem func(format string, args ...any)) {
	switch c.Kind {
	case LinkCall:
		s.checkLink(repo, c, problem)
	case FileCall:
		key := targetKey(c.Target, s.os)
		if earlier, ok := s.links[key]; ok {
			problem("is also a link at %s; make it a link or a file", earlier.At.Short())
		}
		earlier := s.parts[key]
		switch {
		case len(earlier) == 0:
		case earlier[0].Target != c.Target:
			problem("is %s at %s, which %s reads as the same file; write it one way", earlier[0].Target, earlier[0].At.Short(), s.os)
		case earlier[0].Format != c.Format:
			problem("is %s here and %s at %s; one file has one format", c.Format, earlier[0].Format, earlier[0].At.Short())
		}
		if format, ok := c.Format.Object(); ok {
			if err := doc.Check(format, c.Doc.Shape()); err != nil {
				problem("%v", err)
			}
		}
		s.parts[key] = append(s.parts[key], c)
	case StepCall:
		s.checkStep(repo, c, problem)
	case CleanCall:
	}
}

func (s seenCalls) checkLink(repo string, c Call, problem func(format string, args ...any)) {
	if !inRepo(repo, c.Source) {
		problem("%s is outside the repo", c.Source)
		return
	}
	key := targetKey(c.Target, s.os)
	if earlier, ok := s.links[key]; ok {
		problem("is also linked at %s; link a target once", earlier.At.Short())
	}
	if earlier, ok := s.parts[key]; ok {
		problem("is also a file at %s; make it a link or a file", earlier[0].At.Short())
	}
	s.links[key] = c
}

func (s seenCalls) checkStep(repo string, c Call, problem func(format string, args ...any)) {
	if earlier, ok := s.steps[c.Name]; ok {
		problem("is also declared at %s; give each step a name of its own", earlier.At.Short())
	}
	s.steps[c.Name] = c
	if c.Undo != nil {
		var env strings.Builder
		for _, name := range slices.Sorted(maps.Keys(c.Env)) {
			fmt.Fprintf(&env, "%q=%s;", name, c.Env[name].canonical())
		}
		key := undoKey{undo: *c.Undo, env: env.String()}
		if earlier, ok := s.undos[key]; ok {
			problem("has the same undo as step %s at %s, so removing one would undo what the other installed; give each its own undo", earlier.Name, earlier.At.Short())
		}
		s.undos[key] = c
	}
	for _, action := range []Action{c.Check, c.Run} {
		if action.File != nil {
			targetIsSafe(Call{Target: action.File.Target}, s.os, problem)
		}
		if (action.Kind == Script || action.Kind == Unchanged) && !inRepo(repo, action.Arg) {
			problem("%s(): %s is outside the repo", action.Kind, action.Arg)
		}
	}
	names := slices.SortedFunc(maps.Keys(c.Env), func(a, b string) int {
		return cmp.Or(strings.Compare(strings.ToUpper(a), strings.ToUpper(b)), strings.Compare(a, b))
	})
	for i, name := range names {
		if err := envName(name); err != nil {
			problem("env: %v", err)
		}
		if i > 0 && strings.EqualFold(name, names[i-1]) {
			problem("env: %s and %s differ only in case, which Windows reads as one variable", names[i-1], name)
		}
	}
}

// envName says whether a step may name a value of its environment so: a name the shell reads as a
// variable, and none of the ones aqt-rig sets for every step or for itself.
func envName(name string) error {
	valid := name != "" && (name[0] < '0' || name[0] > '9') && !strings.ContainsFunc(name, func(r rune) bool {
		return r != '_' && (r < 'a' || r > 'z') && (r < 'A' || r > 'Z') && (r < '0' || r > '9')
	})
	switch upper := strings.ToUpper(name); {
	case !valid:
		return fmt.Errorf("%q is no variable name: letters, digits and _, not starting with a digit", name)
	case upper == "HOME" || upper == "PATH" || upper == "DOTFILES" || strings.HasPrefix(upper, "AQT_RIG_"):
		return fmt.Errorf("%s is a variable aqt-rig sets itself; give the value another name", name)
	}
	return nil
}

// checkLeaves reports two parts of one file that hold on every machine and set one leaf to
// different values or modes, or a leaf where the other sets keys. Two calls from one line, as in a loop,
// are two parts. A part under m.when may differ from the others, and is checked against itself.
func checkLeaves(repo string, parts []Call, list *Errors) {
	type set struct {
		leaf Leaf
		call Call
	}
	// A text file is one leaf at no path, which compares under any format's rule.
	format, _ := parts[0].Format.Object()
	var unconditional []set
	for _, part := range parts {
		seen := &unconditional
		if len(part.When) > 0 {
			seen = &[]set{}
		}
		for _, leaf := range part.Doc.Leaves() {
			for _, earlier := range *seen {
				if !clashes(format, earlier.leaf, leaf) {
					continue
				}
				name := cmp.Or(leaf.Key(), "its content")
				earlierName := ""
				if !slices.Equal(earlier.leaf.Path, leaf.Path) {
					earlierName = cmp.Or(earlier.leaf.Key(), "its content") + " "
				}
				advice := "set it once, or inside m.when"
				if len(part.When) > 0 {
					advice = "set it once in this call"
				}
				set, earlierSet := leaf.Value, earlier.leaf.Value
				if leaf.Mode != earlier.leaf.Mode {
					set.Mode, earlierSet.Mode = leaf.Mode, earlier.leaf.Mode
				}
				at(repo, list, part.At, "%s: sets %s to %s, which %s sets %sto %s; %s", part.What(), name, set, earlier.call.At.Short(), earlierName, earlierSet, advice)
			}
			*seen = append(*seen, set{leaf, part})
		}
	}
}

// clashes says whether two parts that set these leaves disagree: one leaf set to two values, with
// two modes or with two lists of choices, or a leaf where the other sets keys inside it, by the format's rule for which
// paths name one leaf.
func clashes(format doc.Format, a, b Leaf) bool {
	if doc.SameLeaf(format, a.Path, b.Path) {
		return a.Mode != b.Mode || !slices.Equal(a.Value.Choices, b.Value.Choices) || a.Value.canonical() != b.Value.canonical() && !sameInFile(format, a.Value, b.Value)
	}
	return doc.Overlaps(format, a.Path, b.Path)
}

// sameInFile says whether two literals are one value as the format holds them: INI and gitconfig
// hold text, so false and "false" are. A value of the machine is compared as written.
func sameInFile(format doc.Format, a, b Value) bool {
	if a.Kind != Literal || b.Kind != Literal {
		return false
	}
	x, errA := doc.FromJSON(a.Raw)
	y, errB := doc.FromJSON(b.Raw)
	return errA == nil && errB == nil && doc.Equal(doc.InFormat(format, x), doc.InFormat(format, y))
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
func checkNesting(repo string, os OS, calls []Call, list *Errors) {
	var folders []Call
	for _, c := range calls {
		if c.Kind == LinkCall {
			folders = append(folders, c)
		}
	}
	// rest keeps the case the target is written in, since it names a file under the outer source.
	within := func(target string) (Call, string, bool) {
		for _, outer := range folders {
			if outerKey := targetKey(outer.Target, os); inside(targetKey(target, os), outerKey) {
				names := strings.Split(path.Clean(strings.ReplaceAll(target, `\`, "/")), "/")
				return outer, strings.Join(names[strings.Count(outerKey, "/")+1:], "/"), true
			}
		}
		return Call{}, "", false
	}
	for _, c := range calls {
		outer, rest, ok := within(c.Target)
		switch {
		case !ok:
		case c.Kind == LinkCall && targetKey(c.Source, os) != targetKey(path.Join(outer.Source, rest), os):
			at(repo, list, c.At, "%s: is inside %s, which %s links into the repo, so this link would be made in the repo; link the folder or the files in it, not both", c.What(), outer.Target, outer.At.Short())
		case c.Kind == FileCall:
			at(repo, list, c.At, "%s: is inside %s, which %s links into the repo, so this file would be written into the repo", c.What(), outer.Target, outer.At.Short())
		}
	}
}

func isFile(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular()
}

// noDefault is the error of a machine that needs the default profile for os when the repo has
// none, or has no profile at all.
func (p Profiles) noDefault(os OS) error {
	path := EntryFile
	if len(p.Named) == 0 {
		return &Error{Path: path, Message: "declares no profile; add one under profiles in " + EntryFile}
	}
	if len(p.For(os)) == 0 {
		return &Error{Path: path, Message: fmt.Sprintf("no profile is for %s; the profiles are:\n%s\nadd a profile for %s under profiles in %s", os, p.Describe(), os, EntryFile)}
	}
	return &Error{Path: path, Message: fmt.Sprintf("no profile is the default for %s; the profiles are:\n%s\nrun aqt-rig init --profile <name>, or add %s: <name> under default in %s", os, p.Describe(), os, EntryFile)}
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
