// Package values gathers the values of this machine that rig.ts names: what Varlock resolves from
// .env.schema, .env.local and the sources the schema names, and the facts of the machine. It decides which
// values output must hide and which make a call wait, and asks for missing ones at a terminal.
package values

import (
	"context"
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	stdos "os"
	"os/user"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"

	"github.com/Aquitano/aqt-rig/internal/config"
	"github.com/Aquitano/aqt-rig/internal/git"
	"github.com/Aquitano/aqt-rig/internal/secrets"
)

const Local = secrets.Local

// Machine is what this machine knows of the values a plan names.
type Machine struct {
	Variables map[string]string
	Raw       map[string]jsontext.Value
	Facts     map[config.Fact]string
	// Sensitive are the names whose values output must never show.
	Sensitive []string
	// Unavailable are names whose value cannot be used here. A template that uses one waits,
	// even where it gives a default.
	Unavailable []string
	// Unset are the optional names the schema declares that have no value here.
	Unset []string
	// Problems say, one line each, why values the templates use wait.
	Problems []string
	loaded   secrets.Values
	// tools run Varlock for the profile the values were loaded for.
	tools secrets.Tools
	// local are the names .env.local has a line for, which are never asked for again.
	local []string
}

// Load runs Varlock once for the plan, with its profile as RIG_PROFILE. Names the plan uses are
// left out of Varlock's environment, so a shell and the timer render the same.
func Load(ctx context.Context, tools secrets.Tools, plan config.Plan, facts map[config.Fact]string) (Machine, error) {
	tools.Profile = plan.Profile
	used := Names(plan)
	loaded, err := tools.Values(ctx, used)
	if err != nil {
		return Machine{}, err
	}
	local, err := localNames(filepath.Join(tools.Repo, Local))
	if err != nil {
		return Machine{}, err
	}
	m := Machine{Variables: map[string]string{}, Raw: map[string]jsontext.Value{}, Facts: facts, loaded: loaded, tools: tools, local: local}
	if loaded.Unread != nil {
		m.Problems = append(m.Problems, loaded.Unread.Error())
	}
	for _, name := range slices.Sorted(maps.Keys(loaded.Items)) {
		m.take(name, loaded.Items[name], used)
	}
	for _, name := range used {
		_, set := m.Variables[name]
		if !set && !slices.Contains(m.Unavailable, name) && loaded.Unread != nil {
			m.Unavailable = append(m.Unavailable, name)
		}
	}
	return m, nil
}

// Unguarded is a file of this machine's own values that git does not ignore, so that a commit
// could take it to the remote, or already did when git tracks it.
type Unguarded struct {
	File    string
	Tracked bool
}

// Problem says what to do about the file: add the rule that ignores it, and take a tracked one out
// of the index, which keeps the file on this machine.
func (u Unguarded) Problem() string {
	rule := ".env.*.local"
	if strings.EqualFold(u.File, Local) {
		rule = Local
	}
	if u.Tracked {
		return u.File + " holds this machine's values and git tracks it, so the next commit takes them to the remote; run git rm --cached " + u.File + ", which keeps the file here, and add " + rule + " to .gitignore"
	}
	return u.File + " holds this machine's values and git does not ignore it, so a commit could take them to the remote; add " + rule + " to .gitignore"
}

// FindUnguarded finds the files of this machine's own values for profile, .env.local and
// .env.<profile>.local, that are on disk and that git does not ignore. Each is named as the disk
// spells it, since on a filesystem that ignores case git may track it under that spelling only.
// Outside a git checkout there are none.
func FindUnguarded(ctx context.Context, repo, profile string) ([]Unguarded, error) {
	if !git.InWorkTree(ctx, repo) {
		return nil, nil
	}
	files := []string{Local}
	if profile != "" {
		_, local := secrets.ProfileFiles(profile)
		files = append(files, local)
	}
	var present []string
	for _, file := range files {
		if spelled, ok := onDisk(repo, file); ok {
			present = append(present, spelled)
		}
	}
	r := git.Repo{Dir: repo}
	exposed, err := r.NotIgnored(ctx, present)
	if err != nil {
		return nil, err
	}
	found := make([]Unguarded, len(exposed))
	for i, file := range exposed {
		tracked, err := r.InIndex(ctx, file)
		if err != nil {
			return nil, err
		}
		found[i] = Unguarded{File: file, Tracked: tracked}
	}
	return found, nil
}

// onDisk is the name of the entry of repo that file opens, as the folder spells it.
func onDisk(repo, file string) (string, bool) {
	info, err := stdos.Lstat(filepath.Join(repo, file))
	if err != nil {
		return "", false
	}
	entries, err := stdos.ReadDir(repo)
	if err != nil {
		return file, true
	}
	for _, entry := range entries {
		if !strings.EqualFold(entry.Name(), file) {
			continue
		}
		if other, err := entry.Info(); err == nil && stdos.SameFile(info, other) {
			return entry.Name(), true
		}
	}
	return file, true
}

// Names are the names of .env.schema the plan's calls use, as vars or as secrets.
func Names(plan config.Plan) []string {
	var names []string
	for _, c := range plan.Calls {
		for _, ref := range c.Refs() {
			if (ref.Kind == config.RefVar || ref.Kind == config.RefSecret) && !slices.Contains(names, ref.Name) {
				names = append(names, ref.Name)
			}
		}
	}
	return names
}

// Known is what the plan's references resolve with.
func (m Machine) Known() config.Known {
	return config.Known{Values: m.Variables, Raw: m.Raw, Facts: m.Facts, Sensitive: m.Sensitive, Unavailable: m.Unavailable, Unset: m.Unset}
}

// Facts are the facts of this machine rig.ts reads as m.home, m.user and so on.
func Facts(home, user string, os config.OS) map[config.Fact]string {
	facts := map[config.Fact]string{config.FactHome: home, config.FactUser: user, config.FactArch: runtime.GOARCH}
	if hostname, err := stdos.Hostname(); err == nil {
		facts[config.FactHostname] = hostname
	}
	if os == config.Linux {
		facts[config.FactWSL] = "false"
		if version, err := stdos.ReadFile("/proc/version"); err == nil && strings.Contains(strings.ToLower(string(version)), "microsoft") {
			facts[config.FactWSL] = "true"
		}
	}
	return facts
}

// take adds one value Varlock resolved: as a variable when it is valid, else as unavailable,
// with a problem line when a template uses it.
func (m *Machine) take(name string, item secrets.Value, used []string) {
	if item.Sensitive {
		m.Sensitive = append(m.Sensitive, name)
	}
	switch {
	case item.Problem != "":
		m.Unavailable = append(m.Unavailable, name)
		if slices.Contains(used, name) {
			m.Problems = append(m.Problems, problem(name, item))
		}
	case item.Set:
		m.Variables[name] = item.Value
		if len(item.Raw) > 0 && item.Raw[0] != '"' {
			m.Raw[name] = item.Raw
		}
	default:
		m.Unset = append(m.Unset, name)
	}
}

func problem(name string, item secrets.Value) string {
	switch {
	case item.Missing():
		return name + " is required and has no value"
	case item.Sensitive:
		return name + " " + secrets.SensitiveProblem
	}
	return name + ": " + item.Problem
}

// Hidden are the values output must never show.
func (m Machine) Hidden() []string {
	var hidden []string
	for _, name := range m.Sensitive {
		if item := m.loaded.Items[name]; item.Value != "" {
			hidden = append(hidden, item.Value)
		}
	}
	return hidden
}

// Hint says how to get the missing values a template waits for.
func (m Machine) Hint(missing []string) string {
	invalid := slices.ContainsFunc(missing, func(name string) bool { return m.loaded.Items[name].Invalid() })
	inLocal := slices.ContainsFunc(missing, func(name string) bool { return slices.Contains(m.local, name) })
	undeclared := slices.ContainsFunc(missing, func(name string) bool {
		_, declared := m.loaded.Items[name]
		return !declared
	})
	switch {
	case m.loaded.NoSchema:
		return "declare them in " + secrets.Schema + ", then run aqt-rig apply in a terminal"
	case m.loaded.Unread != nil:
		return "see the values warning"
	case undeclared:
		return "declare them in " + secrets.Schema
	case invalid:
		return "see the values warning, then fix them where aqt-rig validate names the file and line that set them"
	case inLocal:
		return "see the values warning, then fix them in " + Local
	}
	return "run aqt-rig apply in a terminal or add them to " + Local
}

// Missing are the values to ask for: each required one without a value, and each one a call
// needs, .env.schema declares and has none of, unless .env.local has a line for it. An invalid
// value is never asked for. Without a schema that Varlock loaded, an answer would reach
// no call, so there are none.
func (m Machine) Missing(plan config.Plan) []string {
	if m.loaded.Unread != nil || m.loaded.NoSchema {
		return nil
	}
	var names []string
	add := func(name string) {
		item, declared := m.loaded.Items[name]
		if declared && !item.Set && !item.Invalid() && !slices.Contains(m.local, name) && !slices.Contains(names, name) {
			names = append(names, name)
		}
	}
	for _, name := range slices.Sorted(maps.Keys(m.loaded.Items)) {
		if m.loaded.Items[name].Missing() {
			add(name)
		}
	}
	for _, name := range m.waitedFor(plan) {
		add(name)
	}
	return names
}

// waitedFor are the names of the values the calls of plan wait for, leaving out a fact the
// machine lacks, which no answer gives. A call whose condition does not hold waits for nothing:
// a condition on an optional value left unset does not hold, so that value is never asked for.
func (m Machine) waitedFor(plan config.Plan) []string {
	known := m.Known()
	var names []string
	for _, c := range plan.Calls {
		if decision, _, _ := known.Decide(c.When); decision == config.DoesNotHold {
			continue
		}
		for _, ref := range c.Refs() {
			for _, name := range known.Resolve(config.Value{Kind: config.Reference, Ref: &ref}).Missing {
				if _, declared := m.loaded.Items[name]; declared || ref.Kind != config.RefFact {
					names = append(names, name)
				}
			}
		}
	}
	return names
}

// User is the login name, looked up as Python's getpass.getuser does.
func User(getenv func(string) string) string {
	for _, name := range []string{"LOGNAME", "USER", "LNAME", "USERNAME"} {
		if value := getenv(name); value != "" {
			return value
		}
	}
	current, err := user.Current()
	if err != nil {
		return ""
	}
	_, name, found := strings.Cut(current.Username, `\`)
	if !found {
		return current.Username
	}
	return name
}

// Prompter reads answers at a terminal. ReadSecret does not echo what is typed.
type Prompter interface {
	ReadLine(ctx context.Context, prompt string) (string, error)
	ReadSecret(ctx context.Context, prompt string) (string, error)
	Confirm(ctx context.Context, question string) (bool, error)
}

// ErrCancelled is an answer the person cancelled; nothing was saved.
var ErrCancelled = errors.New("cancelled, so nothing was saved")

// Ask asks for each value, showing its description from .env.schema, and appends the answers to
// .env.local. A value that is not declared counts as sensitive, as Varlock counts it. A cancelled
// question saves nothing.
func (m Machine) Ask(ctx context.Context, names []string, prompter Prompter, out io.Writer) error {
	answers := map[string]string{}
	for _, name := range names {
		item, declared := m.loaded.Items[name]
		if declared {
			if description := m.tools.Describe(ctx, name); description != "" {
				fmt.Fprintln(out, description)
			}
		}
		read := prompter.ReadLine
		if item.Sensitive || !declared {
			read = prompter.ReadSecret
		}
		answer, err := read(ctx, name+": ")
		if err != nil {
			return fmt.Errorf("%w: %w", ErrCancelled, err)
		}
		if strings.HasSuffix(answer, `\`) || strings.Contains(answer, `\'`) {
			return fmt.Errorf("%w: %s: %s cannot hold a value that ends in \\ or holds \\'", ErrCancelled, name, Local)
		}
		answers[name] = answer
	}
	return save(filepath.Join(m.tools.Repo, Local), names, answers)
}

// assignment is a line of an .env file that sets a name, as Varlock reads it.
var assignment = regexp.MustCompile(`^\s*(?:export\s+)?([A-Za-z_][A-Za-z0-9_]*)\s*=`)

// localNames are the names the file has a line for. A file that does not exist has none.
func localNames(path string) ([]string, error) {
	data, err := stdos.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var names []string
	for line := range strings.Lines(string(data)) {
		if match := assignment.FindStringSubmatch(line); match != nil {
			names = append(names, match[1])
		}
	}
	return names, nil
}

// save appends the answers in single quotes, where Varlock reads everything as written except
// \', so a Windows path or a $ stays as typed.
func save(path string, names []string, answers map[string]string) error {
	existing, err := stdos.ReadFile(path)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	var text strings.Builder
	if len(existing) > 0 && existing[len(existing)-1] != '\n' {
		text.WriteString("\n")
	}
	for _, name := range names {
		fmt.Fprintf(&text, "%s='%s'\n", name, strings.ReplaceAll(answers[name], `'`, `\'`))
	}
	file, err := stdos.OpenFile(path, stdos.O_CREATE|stdos.O_APPEND|stdos.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	if _, err := file.WriteString(text.String()); err != nil {
		return errors.Join(err, file.Close())
	}
	if err := file.Close(); err != nil {
		return err
	}
	return stdos.Chmod(path, 0o600)
}
