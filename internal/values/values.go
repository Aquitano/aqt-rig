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

// Machine is what this machine knows of the values a plan names. Its Known is what the plan's
// references resolve with.
type Machine struct {
	config.Known
	// Problems say, one line each, why values the templates use wait.
	Problems []string
	loaded   secrets.Values
	tools    secrets.Tools
	// local are the names .env.local has a line for, which are never asked for again.
	local      []string
	publicOnly []string
}

// Load runs Varlock once for the plan. Names the plan uses are left out of Varlock's environment,
// so a shell and the timer render the same.
func Load(ctx context.Context, tools secrets.Tools, plan config.Plan, facts map[config.Fact]string) (Machine, error) {
	used := Names(plan)
	loaded, err := load(ctx, tools, used)
	if err != nil {
		return Machine{}, err
	}
	local, err := localNames(filepath.Join(tools.Repo, Local))
	if err != nil {
		return Machine{}, err
	}
	m := Machine{Known: config.Known{Values: map[string]string{}, Raw: map[string]jsontext.Value{}, Facts: facts}, loaded: loaded, tools: tools, local: local}
	m.publicOnly = namesIn(plan, config.Call.OutsideContent)
	if loaded.Unread != nil {
		m.Problems = append(m.Problems, loaded.Unread.Error())
	}
	for _, name := range slices.Sorted(maps.Keys(loaded.Items)) {
		m.take(name, loaded.Items[name], used)
	}
	for _, name := range used {
		_, set := m.Values[name]
		if !set && !slices.Contains(m.Unavailable, name) && loaded.Unread != nil {
			m.Unavailable = append(m.Unavailable, name)
		}
	}
	return m, nil
}

// Unread is why Varlock gave no values, such as in a repo the user did not choose, or nil when it
// did or the plan reads none.
func (m Machine) Unread() error {
	return m.loaded.Unread
}

// load runs Varlock, unless .env.schema still says @currentEnv=$RIG_PROFILE. Varlock would then
// require RIG_PROFILE, and an answer saved to .env.local would have it layer .env.<profile> again on
// this machine alone, so every value waits until the line goes.
func load(ctx context.Context, tools secrets.Tools, used []string) (secrets.Values, error) {
	line, err := ProfileHeader(tools.Repo)
	if err != nil {
		return secrets.Values{}, err
	}
	if line > 0 {
		why := fmt.Errorf("%s:%d still says @currentEnv=$RIG_PROFILE, which aqt-rig no longer supports, so no value is read until that line goes; aqt-rig validate says where the values of .env.<profile> files go", secrets.Schema, line)
		return secrets.Values{Items: map[string]secrets.Value{}, Unread: why}, nil
	}
	return tools.Values(ctx, used)
}

var (
	// profileDecorator is a decorator line that says @currentEnv=$RIG_PROFILE, alone or after
	// other decorators.
	profileDecorator = regexp.MustCompile(`^#\s*(?:@.*\s)?@currentEnv\s*=\s*\$RIG_PROFILE\b`)
	headerEnd        = regexp.MustCompile(`^#\s*---+$`)
)

// ProfileHeader is the line of the header of .env.schema in repo, the comments before its # ---
// line or first item, whose decorators say @currentEnv=$RIG_PROFILE, or 0. Before 0.8.0 that line
// had Varlock read .env.<profile> for the profile aqt-rig gave it as RIG_PROFILE.
func ProfileHeader(repo string) (int, error) {
	data, err := stdos.ReadFile(filepath.Join(repo, secrets.Schema))
	if errors.Is(err, fs.ErrNotExist) {
		return 0, nil
	}
	if err != nil {
		return 0, fmt.Errorf("read %s: %w", secrets.Schema, err)
	}
	for i, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		switch {
		case profileDecorator.MatchString(line):
			return i + 1, nil
		case line != "" && (!strings.HasPrefix(line, "#") || headerEnd.MatchString(line)):
			return 0, nil
		}
	}
	return 0, nil
}

// Unguarded is this machine's .env.local when git does not ignore it, so that a commit could take
// it to the remote, or already did when git tracks it.
type Unguarded struct {
	File    string
	Tracked bool
}

// Problem says what to do about the file: add the rule that ignores it, and take a tracked one out
// of the index, which keeps the file on this machine.
func (u Unguarded) Problem() string {
	if u.Tracked {
		return u.File + " holds this machine's values and git tracks it, so the next commit takes them to the remote; run git rm --cached " + u.File + ", which keeps the file here, and add " + Local + " to .gitignore"
	}
	return u.File + " holds this machine's values and git does not ignore it, so a commit could take them to the remote; add " + Local + " to .gitignore"
}

// FindUnguarded finds .env.local when it is on disk and git does not ignore it. A tracked one is
// named as the index spells it, which on a filesystem that ignores case may differ. Outside a git
// checkout there is none.
func FindUnguarded(ctx context.Context, repo string) ([]Unguarded, error) {
	if !git.InWorkTree(ctx, repo) {
		return nil, nil
	}
	listed, err := git.Repo{Dir: repo}.Unignored(ctx, []string{Local})
	if err != nil {
		return nil, fmt.Errorf("ask git which values files it ignores: %w", err)
	}
	found := make([]Unguarded, len(listed))
	for i, l := range listed {
		found[i] = Unguarded{File: l.Path, Tracked: l.Tracked}
	}
	return found, nil
}

// LocalIgnored says whether git ignores .env.local, where apply keeps the values it asks for,
// whether or not the file exists yet. Outside a git checkout nothing would commit it.
func LocalIgnored(ctx context.Context, repo string) (bool, error) {
	if !git.InWorkTree(ctx, repo) {
		return true, nil
	}
	ignored, err := git.Repo{Dir: repo}.Ignores(ctx, Local)
	if err != nil {
		return false, fmt.Errorf("ask git whether it ignores %s: %w", Local, err)
	}
	return ignored, nil
}

// Names are the names of .env.schema the plan's calls use.
func Names(plan config.Plan) []string {
	return namesIn(plan, config.Call.Refs)
}

func namesIn(plan config.Plan, refs func(config.Call) []config.Ref) []string {
	var names []string
	for _, c := range plan.Calls {
		for _, ref := range refs(c) {
			if ref.Kind == config.RefEnv && !slices.Contains(names, ref.Name) {
				names = append(names, ref.Name)
			}
		}
	}
	return names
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
		m.Values[name] = item.Value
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
	case item.Sensitive && item.Unresolved():
		return name + " " + secrets.UnresolvedProblem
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

const namePattern = `[A-Za-z_][A-Za-z0-9_]*`

var valueName = regexp.MustCompile("^" + namePattern + "$")

func ValidName(name string) bool { return valueName.MatchString(name) }

// DeclareHint gives the same command for a missing name in apply and validate.
func DeclareHint(name string, publicOnly bool) string {
	if !ValidName(name) {
		return "check the name in rig.ts and declare it in " + secrets.Schema
	}
	if publicOnly {
		return "aqt-rig env add --public " + name + " if it may be shown, or use it only in a file's content"
	}
	return "aqt-rig env add " + name
}

// Hint says how to get the missing values a template waits for.
func (m Machine) Hint(missing []string) string {
	if m.loaded.Unread != nil && !m.loaded.NoSchema {
		return "see the values warning"
	}
	unresolved := slices.ContainsFunc(missing, func(name string) bool { return m.loaded.Items[name].Unresolved() })
	invalid := slices.ContainsFunc(missing, func(name string) bool {
		item := m.loaded.Items[name]
		return item.Invalid() && !item.Unresolved()
	})
	inLocal := slices.ContainsFunc(missing, func(name string) bool { return slices.Contains(m.local, name) })
	var undeclared []string
	for _, name := range missing {
		if _, declared := m.loaded.Items[name]; !declared {
			undeclared = append(undeclared, DeclareHint(name, slices.Contains(m.publicOnly, name)))
		}
	}
	switch {
	case len(undeclared) > 0:
		hint := strings.Join(undeclared, ". ")
		if m.loaded.NoSchema {
			hint += ". Then run aqt-rig apply in a terminal"
		}
		return hint
	case invalid:
		return "see the values warning, then fix them where aqt-rig validate names the file and line that set them"
	case unresolved:
		return "see the values warning"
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

// waitedFor are the names of the values and facts the calls of plan wait for. A call whose condition does not hold waits for nothing:
// a condition on an optional value left unset does not hold, so that value is never asked for.
func (m Machine) waitedFor(plan config.Plan) []string {
	var names []string
	for _, c := range plan.Calls {
		if decision, _, _ := m.Decide(c.When); decision == config.DoesNotHold {
			continue
		}
		read := append([]config.Value{c.Doc}, slices.Collect(maps.Values(c.Env))...)
		for _, condition := range c.When {
			read = append(read, config.Value{Kind: config.Reference, Ref: &condition.Ref})
		}
		// Each is resolved whole, since a fallback waits for nothing while the value before it is set.
		for _, value := range read {
			names = append(names, m.Resolve(value).Missing...)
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
var assignment = regexp.MustCompile(`^\s*(?:export\s+)?(` + namePattern + `)\s*=`)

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
	// Closed to others before it holds the answers, not after.
	if err := file.Chmod(0o600); err != nil {
		return errors.Join(err, file.Close())
	}
	_, err = file.WriteString(text.String())
	return errors.Join(err, file.Close())
}
