// Package rigtest writes a config repo for tests: rig.ts and a rig.ts module per folder from Go
// data, and what running them would give, without running rig.ts.
package rigtest

import (
	"bytes"
	"cmp"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/Aquitano/aqt-rig/internal/config"
)

// Config is what rig.ts declares.
type Config struct {
	Profiles map[string]Profile
	Default  map[config.OS]string
	// Skills makes every profile call m.skills for each agent, after its modules, by the agent's name.
	Skills  *Skills
	Modules []Module
}

// Profile calls the modules it uses by their Dir, each after the modules that one uses, and
// each once.
type Profile struct {
	OS  config.OS
	Use []string
}

// Module is written to Dir/rig.ts as a function named after the last folder of Dir. Use names
// other modules by their Dir, which a profile calls before this one. The module makes its calls
// in the order of its fields: the steps of Install, the links, the clean, the steps of AfterLink,
// and the files.
type Module struct {
	Dir     string
	Use     []string
	Install []Step
	// Link maps targets in the home folder to sources relative to Dir, each under LinkWhen when
	// it is set.
	Link     Paths
	LinkWhen *Cond
	// LinkSync marks each link with sync: true.
	LinkSync  bool
	Clean     []string
	AfterLink []Step
	Files     []File
}

// Paths are targets in the home folder and their sources, in the order written.
type Paths [][2]string

// Step runs Run, a command for sh, when Check, another, fails. A step without a Check always
// runs, unless Unchanged names the repo file its check is unchanged() of. Undo, when set, is the
// step's undo. Env holds literals and Refs.
type Step struct {
	Name       string
	Run        string
	Check      string
	Unchanged  string
	Undo       string
	StrictUndo bool
	Env        map[string]any
	When       *Cond
}

// File is m.json when JSON is set, or the call Format names with JSON as its data, else m.text
// with the Text parts joined: strings, and Refs. A map of JSON is written with its keys sorted.
type File struct {
	Target string
	Format string
	JSON   any
	Text   []any
	When   *Cond
}

// Ref is a value of the machine: env.NAME or m.fact, as Env and Fact make them.
type Ref struct {
	kind, name string
	or         any
}

func Env(name string) Ref  { return Ref{kind: "env", name: name} }
func Fact(name string) Ref { return Ref{kind: "fact", name: name} }

// Setting is a value of a file that local() or enforce() wraps, as Local and Enforce make it.
type Setting struct {
	mode    string
	value   any
	choices []string
}

func Local(value any) Setting   { return Setting{mode: "local", value: value} }
func Enforce(value any) Setting { return Setting{mode: "enforce", value: value} }

// Sync is a value that sync() wraps: a boolean, or a string and the strings it may be.
func Sync(value any, choices ...string) Setting {
	return Setting{mode: "sync", value: value, choices: choices}
}

// Or is env.NAME.or(fallback).
func (r Ref) Or(fallback any) Ref {
	r.or = fallback
	return r
}

// Cond is m.when(env.Env.is(Is), ...), or m.when(On.is(Is), ...) for any other value of the
// machine, such as Fact("home"), when Env is empty.
type Cond struct {
	Env string
	On  Ref
	Is  any
}

// ref is what the condition compares, as rig.ts writes it and as the plan holds it.
func (c Cond) ref() Ref {
	if c.Env != "" {
		return Env(c.Env)
	}
	return c.On
}

// Skills are the m.skills calls of every profile, each taking the skills from From, by default
// common/agents/skills.
type Skills struct {
	From     string            `json:"from,omitempty"`
	Agents   map[string]Agent  `json:"agents,omitempty"`
	Requires map[string]string `json:"requires,omitempty"`
}

// Agent gets the skills in Dir, by default the folder config.SkillFolder gives for its name.
type Agent struct {
	Dir     string
	Only    []string
	Exclude []string
}

// Write writes rig.ts and the modules into repo, makes this process read what a build of them
// gives until the test ends, and keeps .rig/ out of git.
func Write(tb testing.TB, repo string, c Config) {
	tb.Helper()
	files, built, err := Files(c)
	if err != nil {
		tb.Fatal(err)
	}
	for name, data := range files {
		write(tb, repo, name, data)
	}
	tb.Cleanup(config.UsePlan(repo, built))
	ignore, err := os.ReadFile(filepath.Join(repo, ".gitignore"))
	if err != nil && !os.IsNotExist(err) {
		tb.Fatal(err)
	}
	if !slices.Contains(strings.Fields(string(ignore)), ".rig/") {
		write(tb, repo, ".gitignore", append(ignore, ".rig/\n"...))
	}
}

func write(tb testing.TB, repo, name string, data []byte) {
	tb.Helper()
	file := filepath.Join(repo, filepath.FromSlash(name))
	if err := os.MkdirAll(filepath.Dir(file), 0o750); err != nil {
		tb.Fatal(err)
	}
	if err := os.WriteFile(file, data, 0o600); err != nil {
		tb.Fatal(err)
	}
}

// Read is what files of repo hold, nil for one that is not there, as a build that loaded them has it.
func Read(tb testing.TB, repo string, files ...string) map[string][]byte {
	tb.Helper()
	read := map[string][]byte{}
	for _, file := range files {
		data, err := os.ReadFile(filepath.Join(repo, filepath.FromSlash(file)))
		if err != nil && !os.IsNotExist(err) {
			tb.Fatal(err)
		}
		read[file] = data
	}
	return read
}

// Files are the TypeScript files of c by slash path, and what a build of them gives.
func Files(c Config) (map[string][]byte, config.Built, error) {
	b, err := newBuilder(c)
	if err != nil {
		return nil, config.Built{}, err
	}
	files := map[string][]byte{config.EntryFile: b.entry.Bytes()}
	for _, m := range c.Modules {
		files[file(m.Dir)] = b.modules[m.Dir].Bytes()
	}
	plan, err := json.Marshal(b.result)
	if err != nil {
		return nil, config.Built{}, err
	}
	return files, config.Built{Plan: plan, Files: files}, nil
}

func file(dir string) string { return dir + "/" + config.EntryFile }

var notIdentifier = regexp.MustCompile(`[^A-Za-z0-9_$]`)

func export(dir string) string {
	id := notIdentifier.ReplaceAllString(path.Base(dir), "_")
	if id == "" || id[0] >= '0' && id[0] <= '9' {
		id = "_" + id
	}
	return id
}

// text is TypeScript source that counts its lines, so a call knows the site the engine records.
type text struct {
	bytes.Buffer
	name string
	line int
}

func (t *text) add(format string, args ...any) {
	fmt.Fprintf(t, format+"\n", args...)
	t.line++
}

// site is where a call on the line just added stands: its opening paren, as the engine names it.
func (t *text) site(source string, call string) string {
	return fmt.Sprintf("%s:%d:%d", t.name, t.line, strings.Index(source, call+"(")+len(call)+1)
}

type builder struct {
	entry   *text
	modules map[string]*text
	// calls are a module's calls as the plan holds them, each with its site and the m.when site
	// around it, if any.
	calls  map[string][]moduleCall
	result ordered
}

type moduleCall struct {
	at, when string
	call     ordered
}

func newBuilder(c Config) (*builder, error) {
	b := &builder{modules: map[string]*text{}, calls: map[string][]moduleCall{}}
	modules := map[string]Module{}
	for _, m := range c.Modules {
		modules[m.Dir] = m
	}
	for _, m := range c.Modules {
		for _, used := range m.Use {
			if _, ok := modules[used]; !ok {
				return nil, fmt.Errorf("module %s uses %s, which is no module", m.Dir, used)
			}
		}
		b.module(m)
	}
	b.entry = &text{name: config.EntryFile}
	b.entry.add(`import { profile, rig } from "aqt-rig";`)
	for i, m := range c.Modules {
		b.entry.add("import { %s as m%d } from %q;", export(m.Dir), i, "./"+file(m.Dir))
	}
	b.entry.add("")
	b.entry.add("export default rig({")
	at := b.entry.site("export default rig({", "rig")
	b.entry.add("  profiles: {")
	var profiles ordered
	for _, name := range slices.Sorted(maps.Keys(c.Profiles)) {
		p := c.Profiles[name]
		order, err := flatten(modules, p.Use, map[string]bool{})
		if err != nil {
			return nil, fmt.Errorf("profile %s: %w", name, err)
		}
		source := fmt.Sprintf("    %s: profile(%s, (m) => {", propertyKey(name), js(p.OS))
		b.entry.add("%s", source)
		at := b.entry.site(source, "profile")
		calls := []any{}
		for _, m := range order {
			index := slices.IndexFunc(c.Modules, func(other Module) bool { return other.Dir == m.Dir })
			source := fmt.Sprintf("      m%d(m);", index)
			b.entry.add("%s", source)
			via := b.entry.site(source, fmt.Sprintf("m%d", index))
			for _, mc := range b.calls[m.Dir] {
				sites := []string{via}
				if mc.when != "" {
					sites = []string{mc.when, via}
				}
				id := mc.call[0].value
				if id == cleanID {
					id = cleanID + strconv.Itoa(len(calls))
				}
				calls = append(calls, slices.Concat(ordered{{"id", id}, {"at", mc.at}, {"via", sites}}, mc.call[1:]))
			}
		}
		profile := ordered{{"os", p.OS}, {"at", at}, {"calls", calls}}
		if c.Skills != nil {
			profile = append(profile, pair{"skills", b.skills(*c.Skills)})
		}
		b.entry.add("    }),")
		profiles = append(profiles, pair{name, profile})
	}
	b.entry.add("  },")
	def := map[config.OS]string{}
	if c.Default != nil {
		def = c.Default
		b.entry.add("  default: %s,", js(c.Default))
	}
	b.result = ordered{{"at", at}, {"profiles", profiles}, {"default", def}}
	b.entry.add("});")
	return b, nil
}

// skills adds the m.skills calls of a profile to its body and returns them as the plan holds them.
func (b *builder) skills(s Skills) []any {
	calls := []any{}
	for _, name := range slices.Sorted(maps.Keys(s.Agents)) {
		agent := s.Agents[name]
		dir := cmp.Or(agent.Dir, config.SkillFolder(name))
		options := ordered{}
		if len(agent.Only) > 0 {
			options = append(options, pair{"only", agent.Only})
		}
		if len(agent.Exclude) > 0 {
			options = append(options, pair{"exclude", agent.Exclude})
		}
		if len(s.Requires) > 0 {
			options = append(options, pair{"requires", s.Requires})
		}
		from := cmp.Or(s.From, "common/agents/skills")
		source := fmt.Sprintf("      m.skills(%s, %s, %s);", js(dir), js(from), js(options))
		b.entry.add("%s", source)
		calls = append(calls, ordered{{"at", b.entry.site(source, "m.skills")}, {"dir", dir}, {"from", from}, {"options", options}})
	}
	return calls
}

func (b *builder) module(m Module) {
	t := &text{name: file(m.Dir)}
	b.modules[m.Dir] = t
	t.add(`import { enforce, env, fmt, local, shell, sync, unchanged, type Machine } from "aqt-rig";`)
	t.add("")
	t.add("export function %s(m: Machine) {", export(m.Dir))
	var calls []moduleCall
	add := func(when *Cond, call string, args string, plan ordered) {
		indent := "  "
		at := moduleCall{call: plan}
		if when != nil {
			source := fmt.Sprintf("  m.when(%s.is(%s), () => {", when.ref().source(), js(when.Is))
			t.add("%s", source)
			at.when = t.site(source, "m.when")
			at.call = append(at.call, pair{"when", []any{ordered{{"is", []any{when.ref().encode(), when.Is}}}}})
			indent = "    "
		}
		source := indent + call + "(" + args + ");"
		t.add("%s", source)
		at.at = t.site(source, call)
		if when != nil {
			t.add("  });")
		}
		calls = append(calls, at)
	}
	step := func(s Step) {
		check := s.Check
		if check == "" {
			check = "false"
		}
		command := func(text string) ordered {
			return ordered{{"shell", text}}
		}
		checkSource, checkPlan := "shell`"+commandText(check)+"`", command(check)
		if s.Unchanged != "" {
			checkSource, checkPlan = "unchanged("+js(s.Unchanged)+")", ordered{{"unchanged", s.Unchanged}}
		}
		plan := ordered{{"id", "step:" + s.Name}, {"kind", "step"}, {"name", s.Name}}
		env := ""
		if len(s.Env) > 0 {
			var envPlan ordered
			var envSource []string
			for _, name := range slices.Sorted(maps.Keys(s.Env)) {
				envPlan = append(envPlan, pair{name, encode(s.Env[name])})
				envSource = append(envSource, name+": "+source(s.Env[name]))
			}
			plan = append(plan, pair{"env", envPlan})
			env = "env: { " + strings.Join(envSource, ", ") + " }, "
		}
		plan = append(plan, pair{"check", checkPlan}, pair{"run", command(s.Run)})
		undo := ""
		if s.Undo != "" {
			undo = fmt.Sprintf(", undo: shell`%s`", commandText(s.Undo))
			plan = append(plan, pair{"undo", command(s.Undo)})
			if s.StrictUndo {
				undo += ", strictUndo: true"
				plan = append(plan, pair{"strictUndo", true})
			}
		}
		args := fmt.Sprintf("%s, { %scheck: %s, run: shell`%s`%s }", js(s.Name), env, checkSource, commandText(s.Run), undo)
		add(s.When, "m.step", args, plan)
	}
	for _, s := range m.Install {
		step(s)
	}
	for _, link := range m.Link {
		args, plan := linkCall(m, link)
		add(m.LinkWhen, "m.link", args, plan)
	}
	if m.Clean != nil {
		folders := make([]string, len(m.Clean))
		for i, folder := range m.Clean {
			folders[i] = js(folder)
		}
		// The id counts the calls the profile made before; the profile fills it in.
		add(nil, "m.clean", strings.Join(folders, ", "), ordered{{"id", cleanID}, {"kind", "clean"}, {"folders", m.Clean}})
	}
	for _, s := range m.AfterLink {
		step(s)
	}
	for _, f := range m.Files {
		call, args, plan := fileCall(f)
		add(f.When, call, args, plan)
	}
	t.add("}")
	b.calls[m.Dir] = calls
}

// fileCall is the call that writes a file, its arguments, and what the plan records of it.
func fileCall(f File) (string, string, ordered) {
	format, doc, ts := "text", textDoc(f.Text), textSource(f.Text)
	if f.JSON != nil {
		format, doc, ts = cmp.Or(f.Format, "json"), encode(f.JSON), source(f.JSON)
	}
	args, plan := js(f.Target)+", "+ts, ordered{{"id", "file:" + f.Target}, {"kind", "file"}, {"format", format}, {"target", f.Target}, {"doc", doc}}
	return "m." + format, args, plan
}

// linkCall is the arguments of m.link for a link of a module, and what the plan records of it.
func linkCall(m Module, link [2]string) (string, ordered) {
	source := path.Join(m.Dir, link[1])
	args, plan := js(link[0])+", "+js(source), ordered{{"id", "link:" + link[0]}, {"kind", "link"}, {"target", link[0]}, {"source", source}}
	if m.LinkSync {
		args, plan = args+", { sync: true }", append(plan, pair{"sync", true})
	}
	return args, plan
}

// cleanID stands for the id of a clean call until the profile knows how many calls came first.
const cleanID = "clean:"

// flatten is the modules dirs use, depth first, each after the modules it uses and only once.
func flatten(modules map[string]Module, dirs []string, done map[string]bool) ([]Module, error) {
	var order []Module
	for _, dir := range dirs {
		m, ok := modules[dir]
		if !ok {
			return nil, fmt.Errorf("uses %s, which is no module", dir)
		}
		if done[dir] {
			continue
		}
		done[dir] = true
		used, err := flatten(modules, m.Use, done)
		if err != nil {
			return nil, err
		}
		order = append(append(order, used...), m)
	}
	return order, nil
}

// propertyKey is name as the key of an object literal. A literal __proto__ key sets the
// prototype instead of a property, so that one name is computed.
func propertyKey(name string) string {
	if name == "__proto__" {
		return "[" + js(name) + "]"
	}
	return js(name)
}

// templateText is text inside a template literal that cooks back to text, on one line.
func templateText(text string) string {
	return strings.NewReplacer(`\`, `\\`, "`", "\\`", "${", `\${`, "\n", `\n`, "\r", `\r`).Replace(text)
}

// commandText is text inside a shell template literal, which keeps its text as written, so what
// the text cannot hold as written goes in as a string, and it stays on one line.
func commandText(text string) string {
	return strings.NewReplacer(`\`, `${"\\"}`, "`", "${\"`\"}", "${", `${"$"}{`, "\n", `${"\n"}`, "\r", `${"\r"}`).Replace(text)
}

// source is a JSON value as TypeScript, with each Ref as rig.ts names it.
func source(value any) string {
	switch v := value.(type) {
	case Ref:
		return v.source()
	case Setting:
		if len(v.choices) > 0 {
			return v.mode + "(" + source(v.value) + ", " + js(v.choices) + ")"
		}
		return v.mode + "(" + source(v.value) + ")"
	case []any:
		items := make([]string, len(v))
		for i, item := range v {
			items[i] = source(item)
		}
		return "[" + strings.Join(items, ", ") + "]"
	case map[string]any:
		members := make([]string, 0, len(v))
		for _, key := range slices.Sorted(maps.Keys(v)) {
			members = append(members, propertyKey(key)+": "+source(v[key]))
		}
		return "{ " + strings.Join(members, ", ") + " }"
	}
	return js(value)
}

func (r Ref) source() string {
	switch {
	case r.kind == "env" && r.or != nil:
		return "env." + r.name + ".or(" + source(r.or) + ")"
	case r.kind == "env":
		return "env." + r.name
	}
	return "m." + r.name
}

// encode is a JSON value as the plan holds it.
func encode(value any) any {
	switch v := value.(type) {
	case Ref:
		return v.encode()
	case Setting:
		if v.mode == "sync" {
			return ordered{{"$rig", ordered{{"mode", v.mode}, {"value", v.value}, {"choices", append([]string{}, v.choices...)}}}}
		}
		return ordered{{"$rig", ordered{{"mode", v.mode}, {"value", encode(v.value)}}}}
	case []any:
		items := make([]any, len(v))
		for i, item := range v {
			items[i] = encode(item)
		}
		return items
	case map[string]any:
		var members ordered
		for _, key := range slices.Sorted(maps.Keys(v)) {
			members = append(members, pair{key, encode(v[key])})
		}
		return members
	}
	return value
}

func (r Ref) encode() ordered {
	if r.or != nil {
		return ordered{{"$rig", ordered{{"env", r.name}, {"or", encode(r.or)}}}}
	}
	return ordered{{"$rig", ordered{{r.kind, r.name}}}}
}

func textSource(parts []any) string {
	if len(parts) == 1 {
		return source(parts[0])
	}
	var out strings.Builder
	out.WriteString("fmt`")
	for _, part := range parts {
		if ref, ok := part.(Ref); ok {
			out.WriteString("${" + ref.source() + "}")
		} else {
			out.WriteString(templateText(part.(string)))
		}
	}
	return out.String() + "`"
}

// textDoc is what fmt makes of the parts, with adjacent text joined.
func textDoc(parts []any) any {
	if len(parts) == 1 {
		return encode(parts[0])
	}
	encoded := []any{}
	var text strings.Builder
	flush := func() {
		if text.Len() > 0 {
			encoded = append(encoded, text.String())
			text.Reset()
		}
	}
	for _, part := range parts {
		if s, ok := part.(string); ok {
			text.WriteString(s)
			continue
		}
		flush()
		encoded = append(encoded, encode(part))
	}
	flush()
	return ordered{{"$rig", ordered{{"fmt", encoded}}}}
}

// ordered is a JSON object that keeps the order of its keys, as the helper writes them.
type ordered []pair

type pair struct {
	key   string
	value any
}

func (o ordered) MarshalJSON() ([]byte, error) {
	var out bytes.Buffer
	out.WriteByte('{')
	for i, p := range o {
		if i > 0 {
			out.WriteByte(',')
		}
		value, err := marshal(p.value)
		if err != nil {
			return nil, err
		}
		out.WriteString(js(p.key) + ":")
		out.Write(value)
	}
	out.WriteByte('}')
	return out.Bytes(), nil
}

func marshal(value any) ([]byte, error) {
	var out bytes.Buffer
	enc := json.NewEncoder(&out)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(value); err != nil {
		return nil, err
	}
	return bytes.TrimSuffix(out.Bytes(), []byte("\n")), nil
}

func js(value any) string {
	out, err := marshal(value)
	if err != nil {
		panic(err)
	}
	return string(out)
}
