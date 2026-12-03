// Package values gathers what this machine's templates render with: the built-ins os and user,
// what Varlock resolves from .env.schema, .env.local and the shared values, and the profile's
// vars. It decides which values output must hide and which make a template wait, and asks for
// missing ones at a terminal.
package values

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"os/user"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/Aquitano/aqt-rig/internal/config"
	"github.com/Aquitano/aqt-rig/internal/generated"
	"github.com/Aquitano/aqt-rig/internal/secrets"
)

// Local is the gitignored file with this machine's own values, which Varlock reads by itself.
const Local = ".env.local"

// Machine is what this machine's templates render with.
type Machine struct {
	Variables map[string]string
	// Sensitive are the names whose values output must never show.
	Sensitive []string
	// Unavailable are names whose value cannot be used here. A template that uses one waits,
	// even where it gives a default.
	Unavailable []string
	// Problems say, one line each, why values the templates use wait.
	Problems []string
	loaded   secrets.Values
	profile  map[string]string
	// local are the names .env.local has a line for, which are never asked for again.
	local []string
}

// Load runs Varlock once for the plan. The profile's vars go to Varlock in its environment, so
// they win over .env.local, and names the templates use are left out of it, so a shell and the
// timer render the same.
func Load(ctx context.Context, tools secrets.Tools, plan config.Plan, user string) (Machine, error) {
	used := generated.Names(generated.Files(plan))
	loaded, err := tools.Values(ctx, plan.Vars, used)
	if err != nil {
		return Machine{}, err
	}
	local, err := localNames(filepath.Join(tools.Repo, Local))
	if err != nil {
		return Machine{}, err
	}
	m := Machine{Variables: map[string]string{"os": string(plan.OS), "user": user}, loaded: loaded, profile: plan.Vars, local: local}
	if loaded.Unread != nil {
		m.Problems = append(m.Problems, loaded.Unread.Error())
	}
	for _, name := range slices.Sorted(maps.Keys(loaded.Items)) {
		m.take(name, loaded.Items[name], used)
	}
	// A var the schema does not declare reaches templates as it is; Varlock saw the others.
	for name, value := range plan.Vars {
		if loaded.Items[name].Problem == "" {
			m.Variables[name] = value
		}
	}
	for _, name := range used {
		_, set := m.Variables[name]
		if !set && !slices.Contains(m.Unavailable, name) && (loaded.Unread != nil || slices.Contains(loaded.Stored, name)) {
			m.Unavailable = append(m.Unavailable, name)
		}
	}
	return m, nil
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
		// The hint on the waiting file says how to get a shared value this machine cannot read.
		if slices.Contains(used, name) && (item.Invalid() || !slices.Contains(m.loaded.Stored, name)) {
			m.Problems = append(m.Problems, problem(name, item))
		}
	case item.Set:
		m.Variables[name] = item.Value
	}
}

func problem(name string, item secrets.Value) string {
	switch {
	case item.Missing():
		return name + " is required and has no value"
	case item.Sensitive:
		return name + " breaks its rule in " + secrets.Schema + "; the value is sensitive, so Varlock's message is not shown"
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
	stored := slices.ContainsFunc(missing, func(name string) bool { return slices.Contains(m.loaded.Stored, name) })
	inLocal := slices.ContainsFunc(missing, func(name string) bool {
		return m.loaded.Items[name].Invalid() || slices.Contains(m.local, name)
	})
	switch {
	case m.loaded.NoSchema:
		return "declare them in " + secrets.Schema + ", then run aqt-rig apply in a terminal"
	case m.loaded.Unread != nil:
		return "see the values warning"
	case stored:
		return "this machine has no value from " + secrets.File + "; on a machine that can decrypt it, run aqt-rig secret allow with the key aqt-rig secret key prints here"
	case inLocal:
		return "see the values warning, then fix them in " + Local
	}
	return "run aqt-rig apply in a terminal or add them to " + Local
}

// Missing are the values to ask for: each required one without a value, and each one a template
// needs and has none of, unless secrets.sops.json holds it, the profile's vars set it, or
// .env.local has a line for it. An invalid value is never asked for. Without a schema that
// Varlock loaded, an answer would reach no template, so there are none.
func (m Machine) Missing(files []generated.File) []string {
	if m.loaded.Unread != nil || m.loaded.NoSchema {
		return nil
	}
	var names []string
	add := func(name string) {
		item := m.loaded.Items[name]
		_, inProfile := m.profile[name]
		if !inProfile && !item.Set && !item.Invalid() && !slices.Contains(m.loaded.Stored, name) &&
			!slices.Contains(m.local, name) && !slices.Contains(names, name) {
			names = append(names, name)
		}
	}
	for _, name := range slices.Sorted(maps.Keys(m.loaded.Items)) {
		if m.loaded.Items[name].Missing() {
			add(name)
		}
	}
	for _, name := range generated.MissingValues(files, m.Variables) {
		add(name)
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
func (m Machine) Ask(ctx context.Context, tools secrets.Tools, names []string, prompter Prompter, out io.Writer) error {
	answers := map[string]string{}
	for _, name := range names {
		item, declared := m.loaded.Items[name]
		if declared {
			if description := tools.Describe(ctx, name); description != "" {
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
	return save(filepath.Join(tools.Repo, Local), names, answers)
}

// assignment is a line of an .env file that sets a name, as Varlock reads it.
var assignment = regexp.MustCompile(`^\s*(?:export\s+)?([A-Za-z_][A-Za-z0-9_]*)\s*=`)

// localNames are the names the file has a line for. A file that does not exist has none.
func localNames(path string) ([]string, error) {
	data, err := os.ReadFile(path)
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
	existing, err := os.ReadFile(path)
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
	file, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	if _, err := file.WriteString(text.String()); err != nil {
		return errors.Join(err, file.Close())
	}
	if err := file.Close(); err != nil {
		return err
	}
	return os.Chmod(path, 0o600)
}
