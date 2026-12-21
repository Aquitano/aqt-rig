package secrets

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/Aquitano/aqt-rig/internal/command"
)

// Value is what Varlock resolved for one name on this machine.
type Value struct {
	Value string
	// Raw is the value as Varlock's JSON holds it, so a number stays a number.
	Raw       json.RawMessage
	Set       bool
	Sensitive bool
	// Problem is Varlock's message when the value breaks its type or is required and unset.
	// It may quote the value, so only a public value's Problem may be shown.
	Problem string
}

// required is the message of the one error Varlock raises for a required value without one.
// Every other error is about a value that is there, or a rule that cannot be applied.
const required = "Value is required but is currently empty"

// SensitiveProblem stands in for Varlock's message about a value that is not public.
const SensitiveProblem = "breaks its rule in " + Schema + "; the value is sensitive, so Varlock's message is not shown"

// UnresolvedProblem stands in for Varlock's message about a value that is not public and that its
// source did not give.
const UnresolvedProblem = "got no value from the source " + Schema + " names, such as a password manager that is locked" + seeWhy

var (
	// unresolved is Varlock's problem for a function, such as exec() or a plugin's, that failed.
	unresolved = regexp.MustCompile(`^(?:\w+\(\): |error resolving value: )`)
	// misused is Varlock's problem for a function called in a way that fails on every machine: a
	// reference to a name the schema does not have, the wrong number or kind of arguments, an
	// argument that has to be written out or is out of range, or forEnv(), since aqt-rig sets no
	// current environment. An unknown function is not one,
	// since a plugin's function is unknown only where the plugin did not load.
	misused = regexp.MustCompile(`^(?:` + strings.Join([]string{
		`\w+\(\): expects (?:exactly|at least|at most) \d+ `,
		`\w+\(\): Resolver (?:does not support|expects only) key-value args`,
		`After switching to key-value function args`,
		`\w+\(\): (?:\w+\(\) )?[\w ]*(?:must be|expects) a (?:single )?static `,
		`(?:forEnv|ref|regex|randomNum|randomHex|randomString)\(\): `,
		`generateOtp\(\): (?:digits|period|algorithm|encoding) `,
		`cache\(\): cannot cache `,
	}, "|") + `)`)
)

// Misused says whether .env.schema calls a function in a way that fails on every machine.
func (v Value) Misused() bool { return misused.MatchString(v.Problem) }

// Unresolved says whether the value's source gave none here, so there is no line to correct.
func (v Value) Unresolved() bool { return unresolved.MatchString(v.Problem) && !v.Misused() }

// Missing says whether the value is required and has none.
func (v Value) Missing() bool { return v.Problem == required }

// Invalid says whether Varlock has an error for the value other than that it is missing.
func (v Value) Invalid() bool { return v.Problem != "" && !v.Missing() }

// Values are what Varlock made of .env.schema and .env.local on this machine.
type Values struct {
	// Items are the declared names, and the names .env.local adds.
	Items map[string]Value
	// NoSchema is a repo without .env.schema, where Varlock does not run.
	NoSchema bool
	// Unread says why Varlock gave no values at all; Items is then empty.
	Unread error
}

// UnreadFileError is a repo file Varlock could not read, such as a .env.local that does not parse.
// Only the file is named, since Varlock's message can quote characters of a value.
type UnreadFileError struct{ File string }

func (e UnreadFileError) Error() string {
	return "varlock could not read " + e.File + seeWhy
}

// seeWhy is for the owner alone: an agent that runs varlock load puts parts of secrets in its transcript.
const seeWhy = "; the owner can see why with varlock load in the repo, which prints parts of secret values"

// rootError is why Varlock loaded nothing: the first root message that starts with a file Varlock
// reads and a colon names that file, and any other says the schema did not load. Its own message
// is not shown, since it can quote what the schema's loader printed.
func rootError(messages []string) error {
	for _, message := range messages {
		for _, file := range []string{Schema, Local} {
			if strings.HasPrefix(message, file+":") {
				return UnreadFileError{File: file}
			}
		}
	}
	return errors.New("varlock could not load " + Schema + seeWhy)
}

// ErrNoMiseVersion is a mise shim for varlock that has no version for the repo's folder.
var ErrNoMiseVersion = errors.New("mise has no version of varlock for this folder")

// ErrNotChosen is why Varlock does not run in a repo the user did not choose: .env.schema can
// name programs for it to start, such as exec().
var ErrNotChosen = errors.New("varlock did not run, since aqt-rig only found this repo in the current folder, and its .env.schema can start programs")

// OrPin is the advice for a mise shim without a version: the download init offers, when there is
// one, and pinning a version with mise, where says how.
func OrPin(hint, where string) string {
	if hint == "" {
		return "pin a version " + where
	}
	return hint + ", or pin a version " + where
}

// miseShim is the whole line a mise shim prints when it has no version of varlock for the folder.
const miseShim = "mise ERROR No version is set for shim: varlock"

// shimRefused says whether the first line Varlock wrote to standard error is a mise shim's that
// has no version of varlock for the folder.
func shimRefused(stderr string) bool {
	for line := range strings.Lines(stderr) {
		if line = strings.TrimSpace(line); line != "" {
			return line == miseShim
		}
	}
	return false
}

// noJSON is a Varlock that printed no JSON. Its standard error may quote values, so it says why
// only when Varlock never ran: the program did not start, or a mise shim refused to start it.
func noJSON(stderr string, runErr error, hint string) error {
	var exit *exec.ExitError
	if runErr != nil && !errors.As(runErr, &exit) {
		return fmt.Errorf("varlock could not load %s: %w", Schema, runErr)
	}
	if shimRefused(stderr) {
		return fmt.Errorf("varlock could not load %s: %w; %s", Schema, ErrNoMiseVersion, OrPin(hint, "in a mise file the profile links"))
	}
	status := "it printed no JSON"
	if runErr != nil {
		status = runErr.Error()
	}
	return fmt.Errorf("varlock could not load %s (%s)%s", Schema, status, seeWhy)
}

// Values runs Varlock once in the repo, which layers .env.local over the schema by itself.
// hide are left out of Varlock's environment. Without a schema, Varlock does not run and there
// are no values. It fails only when it cannot tell whether the schema is there; a Varlock that is
// missing or fails is Unread.
func (t Tools) Values(ctx context.Context, hide []string) (Values, error) {
	values := Values{Items: map[string]Value{}}
	if _, err := os.Stat(filepath.Join(t.Repo, Schema)); errors.Is(err, fs.ErrNotExist) {
		values.NoSchema = true
		return values, nil
	} else if err != nil {
		return Values{}, err
	}
	t.hide = hide
	// Never --agent, which redacts the values, and never Varlock's other output, which shows the
	// first characters of sensitive ones.
	out, stderr, runErr := t.varlock(ctx, "load", "--format", "json-full", "--skip-cache")
	var doc struct {
		Config map[string]struct {
			Value       json.RawMessage `json:"value"`
			IsSensitive bool            `json:"isSensitive"`
			IsInternal  bool            `json:"isInternal"`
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
	case errors.Is(runErr, command.ErrNotFound), errors.Is(runErr, ErrNotChosen):
		values.Unread = runErr
		return values, nil
	case !parsed:
		values.Unread = noJSON(stderr, runErr, t.InstallHint(Varlock))
		return values, nil
	case len(doc.Errors.Root) > 0:
		values.Unread = rootError(doc.Errors.Root)
		return values, nil
	}
	for name, item := range doc.Config {
		if item.IsInternal || command.ServiceToken(name) {
			continue
		}
		value := Value{Sensitive: item.IsSensitive, Problem: doc.Errors.ConfigItems[name]}
		if len(item.Value) > 0 {
			value.Value, value.Raw, value.Set = text(item.Value), item.Value, true
		}
		values.Items[name] = value
	}
	return values, nil
}

// text is a JSON value as a rendering shows it: a string as it is, a number or boolean as written.
func text(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	return string(raw)
}

// Codegen has Varlock write the TypeScript types the schema in dir, a slash path of the repo, asks
// for with @generateTsTypes. Its output can quote the schema, so the error says only that it failed.
func (t Tools) Codegen(ctx context.Context, dir string) error {
	_, stderr, err := t.varlock(ctx, "codegen", "--path", dir)
	if err == nil || errors.Is(err, command.ErrNotFound) {
		return err
	}
	if shimRefused(stderr) {
		return fmt.Errorf("varlock codegen did not run: %w; %s", ErrNoMiseVersion, OrPin(t.InstallHint(Varlock), "in a mise file the profile links"))
	}
	return fmt.Errorf("varlock codegen failed for %s (%w); run varlock codegen in the repo to see why", Schema, err)
}

// Describe is the description .env.schema gives name, or nothing. Of `varlock explain` it reads
// only the Description line, since the rest shows the first characters of a sensitive value.
// Varlock exits 1 while the value is invalid, which is when it is asked for, so the exit code
// says nothing here.
func (t Tools) Describe(ctx context.Context, name string) string {
	out, _, _ := t.varlock(ctx, "explain", name)
	for line := range strings.Lines(string(bytes.TrimSpace(out))) {
		if description, ok := strings.CutPrefix(strings.TrimSpace(line), "Description:"); ok {
			return strings.TrimSpace(description)
		}
	}
	return ""
}
