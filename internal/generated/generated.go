// Package generated renders templates into out/ in the repo, which the home folder links to,
// without losing what an app wrote into the file since the last render.
//
// Each file has three versions: the base (what the template rendered to last time, kept in the
// state), the live file, and the template rendered now. The base is always a rendering, never a
// merged file, because storing the merged file loses the app's edits on the next run.
package generated

import (
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/Aquitano/aqt-rig/internal/config"
	"github.com/Aquitano/aqt-rig/internal/links"
	"github.com/Aquitano/aqt-rig/internal/state"
	"github.com/Aquitano/aqt-rig/internal/template"
)

// OutDir is the folder in the repo that generated files render into.
const OutDir = "out"

// State is how a generated file compares to its base and its template.
type State int

const (
	// Created: there was no live file, so the rendering was written.
	Created State = iota
	// InStep: the live file already matches the rendering.
	InStep
	// Updated: the live file was the base and the template changed, so it was rewritten.
	Updated
	// AppEdited: an app changed the file and the template did not change. The file is kept.
	AppEdited
	// Merged: both changed a JSON file; it was merged key by key against the base.
	Merged
	// Waiting: both changed a file that is not JSON, or there is no base to tell who changed
	// it. The file is kept and a template update waits.
	Waiting
	// BrokenLive: the live JSON file does not parse. It is kept, and the run fails.
	BrokenLive
	// Overwritten: --overwrite named the file, so the rendering replaced it.
	Overwritten
	// NeedsValues: the template uses values this machine has not set. Nothing is rendered.
	NeedsValues
	// BrokenTemplate: the template has a syntax error, or a JSON template renders invalid JSON.
	BrokenTemplate
	// Unreadable: the live file or the base cannot be read. The file is kept, and the run fails.
	Unreadable
)

// File is one generated file of a plan.
type File struct {
	// Target is where the home folder links from, as the config writes it.
	Target string
	// Name is the file's name in out/, derived from Target.
	Name     string
	Template string
}

// OutputName names a file after where it links, so ~/.claude/settings.json renders to
// out/claude-settings.json.
func OutputName(target string) string {
	parts := strings.Split(path.Clean(strings.TrimPrefix(target, "~/")), "/")
	for i, part := range parts {
		parts[i] = strings.TrimLeft(part, ".")
	}
	return strings.Join(parts, "-")
}

// Files lists a plan's generated files.
func Files(plan config.Plan) []File {
	files := make([]File, 0, len(plan.Templates))
	for _, t := range plan.Templates {
		files = append(files, File{Target: t.Target, Name: OutputName(t.Target), Template: t.Path})
	}
	return files
}

// Outcome is what apply does, or would do, with one file.
type Outcome struct {
	File
	State State
	// Content is written to out/ when Write is set.
	Content string
	Write   bool
	// Base is remembered when SetBase is set. Secret says the template uses a secret value, or
	// a merge kept the app's values beside a base that did, so the file may still hold one.
	Base    string
	SetBase bool
	Secret  bool
	// Conflicts are the JSON keys both the app and the template changed; the app's value stays.
	Conflicts []string
	Missing   []string
	// Adopt is a real file an app put in place of the home folder's link. It is moved into out/
	// and treated as the live version.
	Adopt string
	Err   error
}

// Env is what planning reads.
type Env struct {
	Repo      string
	Home      string
	Store     state.Store
	Variables map[string]string
	// Secrets are names whose values are secret whatever they are called.
	Secrets []string
	// Unavailable are names with a value this machine cannot read; a template that uses one
	// waits for it even where it gives a default.
	Unavailable []string
	// Overwrite names the files to replace with the rendering, by Name.
	Overwrite map[string]bool
	// Recorded are the home folder paths of links apply made before.
	Recorded map[string]bool
}

// Plan decides what happens to each file. It writes nothing.
func Plan(env Env, files []File) []Outcome {
	outcomes := make([]Outcome, 0, len(files))
	for _, file := range files {
		outcomes = append(outcomes, plan(env, file))
	}
	return outcomes
}

func plan(env Env, file File) Outcome {
	text, err := template.ReadFile(file.Template)
	if err != nil {
		return Outcome{File: file, State: BrokenTemplate, Err: err}
	}
	rendered, missing, err := template.Render(text, env.Variables, env.Unavailable)
	switch {
	case err != nil:
		return Outcome{File: file, State: BrokenTemplate, Err: err}
	case len(missing) > 0:
		return Outcome{File: file, State: NeedsValues, Missing: missing}
	}
	path, adopt := livePath(env, file)
	live, hasLive, err := read(path)
	if err != nil {
		return Outcome{File: file, Adopt: adopt, State: Unreadable, Err: err}
	}
	base, hasBase, err := env.Store.Base(file.Name)
	if err != nil {
		return Outcome{File: file, Adopt: adopt, State: Unreadable, Err: err}
	}
	out := Decide(Input{
		JSON:      strings.HasSuffix(file.Target, ".json"),
		Rendered:  rendered,
		Live:      live,
		HasLive:   hasLive,
		Base:      base,
		HasBase:   hasBase,
		Overwrite: env.Overwrite[file.Name],
	})
	out.File, out.Adopt = file, adopt
	out.Secret = usesSecret(env, text) || out.State == Merged && env.Store.BaseHeldSecret(file.Name)
	return out
}

// livePath is the file in out/, unless an app replaced a link apply made in the home folder
// with a real file. Then that file is the live version, and also returned as the one to adopt.
func livePath(env Env, file File) (string, string) {
	home := config.ExpandHome(file.Target, env.Home)
	if info, err := os.Lstat(home); err == nil && !links.IsLink(info) && info.Mode().IsRegular() && env.Recorded[home] {
		return home, home
	}
	return filepath.Join(env.Repo, OutDir, file.Name), ""
}

func read(path string) (string, bool, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	return template.NormalizeNewlines(string(data)), true, nil
}

// Input is the three versions of one file.
type Input struct {
	JSON      bool
	Rendered  string
	Live      string
	HasLive   bool
	Base      string
	HasBase   bool
	Overwrite bool
}

var errRenderedJSON = errors.New("the template does not render valid JSON")

// Decide applies the rules for one file.
func Decide(in Input) Outcome {
	if in.JSON {
		if _, err := parseJSON(in.Rendered); err != nil {
			return Outcome{State: BrokenTemplate, Err: fmt.Errorf("%w: %w", errRenderedJSON, err)}
		}
		if _, err := parseJSON(in.Base); in.HasBase && err != nil {
			in.HasBase = false
		}
	}
	switch {
	case !in.HasLive:
		return in.write(Created)
	case in.Overwrite && in.same(in.Live, in.Rendered):
		return in.inStep()
	case in.Overwrite:
		return in.write(Overwritten)
	}
	if _, err := parseJSON(in.Live); in.JSON && err != nil {
		return Outcome{State: BrokenLive, Err: err}
	}
	return in.compare()
}

// compare decides between a live file, the base and the rendering, all of which parse.
func (in Input) compare() Outcome {
	switch {
	case in.same(in.Live, in.Rendered):
		return in.inStep()
	case in.HasBase && in.same(in.Live, in.Base):
		return in.write(Updated)
	case in.HasBase && in.same(in.Rendered, in.Base):
		return Outcome{State: AppEdited}
	case in.JSON && in.HasBase:
		return in.merge()
	}
	return Outcome{State: Waiting}
}

// same compares two versions: a JSON file by its values, so formatting is no change.
func (in Input) same(a, b string) bool {
	if !in.JSON {
		return a == b
	}
	va, errA := parseJSON(a)
	vb, errB := parseJSON(b)
	return errA == nil && errB == nil && equal(va, vb)
}

func (in Input) write(state State) Outcome {
	return Outcome{State: state, Content: in.Rendered, Write: true, Base: in.Rendered, SetBase: true}
}

func (in Input) inStep() Outcome {
	return Outcome{State: InStep, Base: in.Rendered, SetBase: true}
}

// merge is called only once all three versions are known to parse.
func (in Input) merge() Outcome {
	base, _ := parseJSON(in.Base)
	live, _ := parseJSON(in.Live)
	rendered, _ := parseJSON(in.Rendered)
	merged, conflicts := merge(base, live, rendered, "")
	outcome := Outcome{State: Merged, Base: in.Rendered, SetBase: true, Conflicts: conflicts}
	if !equal(merged, live) {
		outcome.Content, outcome.Write = merged.format(), true
	}
	return outcome
}

// Execute carries out the outcomes: it moves adopted files into out/, writes files and
// remembers bases. A failure is recorded on the outcome.
func Execute(repo string, store state.Store, outcomes []Outcome) []Outcome {
	done := make([]Outcome, 0, len(outcomes))
	for _, o := range outcomes {
		if o.Err == nil {
			o.Err = execute(filepath.Join(repo, OutDir, o.Name), store, o)
		}
		done = append(done, o)
	}
	return done
}

func execute(dest string, store state.Store, o Outcome) error {
	if o.Adopt != "" || o.Write {
		if err := os.MkdirAll(filepath.Dir(dest), 0o750); err != nil {
			return err
		}
	}
	if o.Adopt != "" {
		if err := os.Rename(o.Adopt, dest); err != nil {
			return fmt.Errorf("move %s into %s: %w", o.Adopt, OutDir, err)
		}
	}
	if o.Write {
		if err := state.WriteFile(dest, []byte(o.Content)); err != nil {
			return err
		}
	}
	if o.SetBase {
		return store.SetBase(o.Name, o.Base, o.Secret)
	}
	return nil
}

// MissingValues lists the values the files' templates need and the variables lack.
func MissingValues(files []File, variables map[string]string) []string {
	var names []string
	for _, file := range files {
		text, err := template.ReadFile(file.Template)
		if err != nil {
			continue
		}
		_, missing, err := template.Render(text, variables, nil)
		if err != nil {
			continue
		}
		for _, name := range missing {
			if !slices.Contains(names, name) {
				names = append(names, name)
			}
		}
	}
	return names
}
