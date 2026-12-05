// Package rigtest writes a config repo for tests: rig.ts and a rig.ts module per folder from Go
// data, and the lock file aqt-rig build would write from them, without running rig.ts.
package rigtest

import (
	"bytes"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/Aquitano/aqt-rig/internal/config"
)

// Config is what rig.ts declares.
type Config struct {
	Profiles map[string]Profile
	Default  map[config.OS]string
	Skills   *Skills
	Modules  []Module
}

// Profile uses modules by their Dir. Vars hold what JSON holds: text, numbers, booleans, null.
type Profile struct {
	OS   config.OS
	Use  []string
	Vars map[string]any
}

// Module is written to Dir/rig.ts as an export named after the last folder of Dir. Use names
// other modules by their Dir.
type Module struct {
	Dir       string
	Use       []string
	Install   []Step
	Link      Paths
	Generate  Paths
	Clean     []string
	AfterLink []Step
}

// Paths are targets in the home folder and their sources, in the order written.
type Paths [][2]string

type Step struct {
	Name  string `json:"name"`
	Run   string `json:"run"`
	Check string `json:"check,omitempty"`
}

type Skills struct {
	Agents   map[string]Agent  `json:"agents,omitempty"`
	Requires map[string]string `json:"requires,omitempty"`
}

type Agent struct {
	Dir     string   `json:"dir,omitempty"`
	Exclude []string `json:"exclude,omitempty"`
}

// Write writes rig.ts, the modules and .rig/rig.lock.yaml into repo, and keeps .rig/ out of git.
func Write(tb testing.TB, repo string, c Config) {
	tb.Helper()
	files, lock, err := Files(c)
	if err != nil {
		tb.Fatal(err)
	}
	for name, data := range files {
		write(tb, repo, name, data)
	}
	write(tb, repo, config.LockFile, lock)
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

// Files are the TypeScript files of c by slash path, and the lock file aqt-rig build writes
// from them.
func Files(c Config) (map[string][]byte, []byte, error) {
	files := map[string][]byte{config.EntryFile: entry(c)}
	for _, m := range c.Modules {
		files[file(m.Dir)] = moduleFile(m)
	}
	evaluated, err := Evaluated(c)
	if err != nil {
		return nil, nil, err
	}
	lock, err := config.RenderLock(files, evaluated)
	return files, lock, err
}

func file(dir string) string { return dir + "/" + config.EntryFile }

// name is the module's name in the lock file.
func name(dir string) string { return file(dir) + "#" + export(dir) }

var notIdentifier = regexp.MustCompile(`[^A-Za-z0-9_$]`)

func export(dir string) string {
	id := notIdentifier.ReplaceAllString(path.Base(dir), "_")
	if id == "" || id[0] >= '0' && id[0] <= '9' {
		id = "_" + id
	}
	return id
}

// imports writes one import per module of dirs, as m0, m1 and so on in the order of all, from a
// file in the folder from.
func imports(out *bytes.Buffer, from string, dirs []string) map[string]string {
	alias := map[string]string{}
	for i, dir := range dirs {
		alias[dir] = fmt.Sprintf("m%d", i)
		rel, _ := filepath.Rel(filepath.FromSlash(from), filepath.FromSlash(file(dir)))
		rel = filepath.ToSlash(rel)
		if !strings.HasPrefix(rel, ".") {
			rel = "./" + rel
		}
		fmt.Fprintf(out, "import { %s as %s } from %q;\n", export(dir), alias[dir], rel)
	}
	return alias
}

func uses(alias map[string]string, dirs []string) string {
	names := make([]string, len(dirs))
	for i, dir := range dirs {
		names[i] = alias[dir]
	}
	return "[" + strings.Join(names, ", ") + "]"
}

func entry(c Config) []byte {
	var out bytes.Buffer
	out.WriteString("import { rig } from \"./$rig.ts\";\n")
	dirs := make([]string, len(c.Modules))
	for i, m := range c.Modules {
		dirs[i] = m.Dir
	}
	alias := imports(&out, ".", dirs)
	out.WriteString("\nexport default rig({\n  profiles: {\n")
	for _, profileName := range slices.Sorted(maps.Keys(c.Profiles)) {
		p := c.Profiles[profileName]
		fmt.Fprintf(&out, "    %s: { os: %s, use: %s", propertyKey(profileName), js(p.OS), uses(alias, p.Use))
		if p.Vars != nil {
			fmt.Fprintf(&out, ", vars: %s", js(p.Vars))
		}
		out.WriteString(" },\n")
	}
	out.WriteString("  },\n")
	if c.Default != nil {
		fmt.Fprintf(&out, "  default: %s,\n", js(c.Default))
	}
	if c.Skills != nil {
		fmt.Fprintf(&out, "  skills: %s,\n", js(c.Skills))
	}
	out.WriteString("});\n")
	return out.Bytes()
}

// propertyKey is name as the key of an object literal. A literal __proto__ key sets the
// prototype instead of a property, so that one name is computed.
func propertyKey(name string) string {
	if name == "__proto__" {
		return "[" + js(name) + "]"
	}
	return js(name)
}

func moduleFile(m Module) []byte {
	var out bytes.Buffer
	out.WriteString("import { module } from \"./$rig.ts\";\n")
	alias := imports(&out, m.Dir, m.Use)
	fmt.Fprintf(&out, "\nexport const %s = module(import.meta, {\n", export(m.Dir))
	if m.Use != nil {
		fmt.Fprintf(&out, "  use: %s,\n", uses(alias, m.Use))
	}
	for _, field := range spec(m) {
		fmt.Fprintf(&out, "  %s: %s,\n", field.key, field.value)
	}
	out.WriteString("});\n")
	return out.Bytes()
}

type field struct{ key, value string }

// spec is what a module declares besides use, in the order written, with the keys rig.ts writes.
func spec(m Module) []field {
	var fields []field
	add := func(key string, value any, present bool) {
		if present {
			fields = append(fields, field{key, js(value)})
		}
	}
	add("install", m.Install, m.Install != nil)
	add("link", m.Link, m.Link != nil)
	add("generate", m.Generate, m.Generate != nil)
	add("clean", m.Clean, m.Clean != nil)
	add("afterLink", m.AfterLink, m.AfterLink != nil)
	return fields
}

// MarshalJSON writes the paths as an object, in the order written.
func (p Paths) MarshalJSON() ([]byte, error) {
	var out bytes.Buffer
	out.WriteByte('{')
	for i, pair := range p {
		if i > 0 {
			out.WriteByte(',')
		}
		fmt.Fprintf(&out, "%s:%s", js(pair[0]), js(pair[1]))
	}
	out.WriteByte('}')
	return out.Bytes(), nil
}

func js(value any) string {
	var out bytes.Buffer
	enc := json.NewEncoder(&out)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(value); err != nil {
		panic(err)
	}
	return strings.TrimSuffix(out.String(), "\n")
}

// Evaluated is the JSON rig.ts evaluates to: each profile with the modules it uses flattened
// depth first, each once and after the modules it uses, and only the modules a profile reaches.
func Evaluated(c Config) ([]byte, error) {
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
	}
	profiles := map[string]any{}
	reached := map[string]any{}
	for profileName, p := range c.Profiles {
		order, err := flatten(modules, p.Use, map[string]bool{})
		if err != nil {
			return nil, fmt.Errorf("profile %s: %w", profileName, err)
		}
		include := []string{}
		for _, m := range order {
			include = append(include, name(m.Dir))
			reached[name(m.Dir)] = locked(m)
		}
		profile := map[string]any{"os": p.OS, "include": include}
		if p.Vars != nil {
			profile["vars"] = p.Vars
		}
		profiles[profileName] = profile
	}
	result := map[string]any{"profiles": profiles, "modules": reached}
	if c.Default != nil {
		result["default"] = c.Default
	}
	if c.Skills != nil {
		result["skills"] = c.Skills
	}
	return []byte(js(result)), nil
}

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

// locked is a module as the lock file holds it, with the folder it is in.
func locked(m Module) map[string]json.RawMessage {
	body := map[string]json.RawMessage{"dir": json.RawMessage(js(m.Dir))}
	for _, f := range spec(m) {
		key := f.key
		if key == "afterLink" {
			key = "after-link"
		}
		body[key] = json.RawMessage(f.value)
	}
	return body
}
