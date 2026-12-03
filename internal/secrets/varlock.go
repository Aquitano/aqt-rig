package secrets

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/Aquitano/aqt-rig/internal/command"
)

// Value is what Varlock resolved for one name on this machine.
type Value struct {
	Value     string
	Set       bool
	Sensitive bool
	// Problem is Varlock's message when the value breaks its type or is required and unset.
	// It may quote the value, so only a public value's Problem may be shown.
	Problem string
}

// required is the message of the one error Varlock raises for a required value without one.
// Every other error is about a value that is there, or a rule that cannot be applied.
const required = "Value is required but is currently empty"

// Missing says whether the value is required and has none.
func (v Value) Missing() bool { return v.Problem == required }

// Invalid says whether Varlock has an error for the value other than that it is missing.
func (v Value) Invalid() bool { return v.Problem != "" && !v.Missing() }

// Values are what Varlock made of .env.schema, .env.local and the shared values on this machine.
type Values struct {
	// Items are the declared names, and the names .env.local adds.
	Items map[string]Value
	// Stored are the names secrets.sops.json holds, which need no key to read.
	Stored []string
	// NoSchema is a repo without .env.schema, where Varlock does not run.
	NoSchema bool
	// Unread says why Varlock gave no values at all; Items is then empty.
	Unread error
}

// ErrNoSchema is a schema Varlock could not load. Its own message is not shown, since it can
// quote what the schema's loader printed.
var ErrNoSchema = errors.New("varlock could not load " + Schema + "; aqt-rig secret check says more")

// noJSON is a Varlock that printed no JSON. It stopped before it read any value, as a mise shim
// without a version does, so the first line of its standard error quotes none and is shown.
// With JSON, standard error holds its report, which quotes values.
func noJSON(stderr string, runErr error) error {
	for line := range strings.Lines(stderr) {
		if line = strings.TrimSpace(line); line != "" {
			return fmt.Errorf("varlock could not load %s: %s", Schema, line)
		}
	}
	if runErr != nil {
		return fmt.Errorf("varlock could not load %s: %w", Schema, runErr)
	}
	return fmt.Errorf("varlock printed no schema for %s", Schema)
}

// Values runs Varlock once in the repo, which layers .env.local over the schema by itself.
// vars go to Varlock in its environment, which wins over both, and hide are left out of it.
// Without a schema, Varlock does not run and there are no values. Its error is a repo file that
// cannot be read; a Varlock that is missing or fails is Unread.
func (t Tools) Values(ctx context.Context, vars map[string]string, hide []string) (Values, error) {
	stored, err := Names(t.Repo)
	if err != nil {
		return Values{}, err
	}
	values := Values{Items: map[string]Value{}, Stored: stored}
	if _, err := os.Stat(filepath.Join(t.Repo, Schema)); errors.Is(err, fs.ErrNotExist) {
		values.NoSchema = true
		return values, nil
	} else if err != nil {
		return Values{}, err
	}
	t.hide, t.add = hide, vars
	// Never --agent, which redacts the values, and never Varlock's other output, which shows the
	// first characters of sensitive ones.
	out, stderr, runErr := t.run(ctx, nil, "varlock", "load", "--format", "json-full", "--skip-cache", "--include-internal")
	var doc struct {
		Config map[string]struct {
			Value       json.RawMessage `json:"value"`
			IsSensitive bool            `json:"isSensitive"`
		} `json:"config"`
		Errors struct {
			Root        []string          `json:"root"`
			ConfigItems map[string]string `json:"configItems"`
		} `json:"errors"`
	}
	// Varlock exits 1 while a value is invalid and still prints the JSON, so only the JSON says
	// whether it loaded.
	parsed := json.Unmarshal(out, &doc) == nil && doc.Config != nil
	switch {
	case errors.Is(runErr, command.ErrNotFound):
		values.Unread = runErr
		return values, nil
	case !parsed:
		values.Unread = noJSON(stderr, runErr)
		return values, nil
	case len(doc.Errors.Root) > 0:
		values.Unread = ErrNoSchema
		return values, nil
	}
	for name, item := range doc.Config {
		value := Value{Sensitive: item.IsSensitive, Problem: doc.Errors.ConfigItems[name]}
		if len(item.Value) > 0 {
			value.Value, value.Set = text(item.Value), true
		}
		values.Items[name] = value
	}
	return values, nil
}

// text is a JSON value as a template shows it: a string as it is, a number or boolean as written.
func text(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	return string(raw)
}

// Describe is the description .env.schema gives name, or nothing. Of `varlock explain` it reads
// only the Description line, since the rest shows the first characters of a sensitive value.
// Varlock exits 1 while the value is invalid, which is when it is asked for, so the exit code
// says nothing here.
func (t Tools) Describe(ctx context.Context, name string) string {
	out, _, _ := t.run(ctx, nil, "varlock", "explain", name)
	for line := range strings.Lines(string(bytes.TrimSpace(out))) {
		if description, ok := strings.CutPrefix(strings.TrimSpace(line), "Description:"); ok {
			return strings.TrimSpace(description)
		}
	}
	return ""
}
