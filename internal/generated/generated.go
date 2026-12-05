// Package generated renders templates into files in the home folder without losing what an app
// wrote into a file since the last render.
//
// Each file has three versions: the base (what the template rendered to last time, kept in the
// state), the live file, and the template rendered now. The base is always a rendering, never a
// merged file, because storing the merged file loses the app's edits on the next run.
package generated

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path"
	"slices"
	"strings"

	"github.com/Aquitano/aqt-rig/internal/config"
	"github.com/Aquitano/aqt-rig/internal/links"
	"github.com/Aquitano/aqt-rig/internal/state"
	"github.com/Aquitano/aqt-rig/internal/template"
)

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
	// InTheWay: a link to somewhere else or a folder is at the target. It is kept until someone
	// at a terminal agrees to replace it.
	InTheWay
)

// File is one generated file of a plan.
type File struct {
	// Target is the file in the home folder, as the config writes it.
	Target string
	// Name names the file's stored base, derived from Target.
	Name     string
	Template string
}

// OutputName names a file after its target, so the base of ~/.claude/settings.json is stored
// as claude-settings.json.
func OutputName(target string) string {
	parts := strings.Split(path.Clean(strings.TrimPrefix(target, "~/")), "/")
	for i, part := range parts {
		parts[i] = strings.TrimLeft(part, ".")
	}
	return strings.Join(parts, "-")
}

// Files lists a plan's generated files. Targets that would share an output name, such as
// ~/.a/b and ~/a-b, each get a name of their own, since the name keys the stored base and
// --overwrite.
func Files(plan config.Plan) []File {
	files := make([]File, 0, len(plan.Templates))
	for _, t := range plan.Templates {
		files = append(files, File{Target: t.Target, Name: OutputName(t.Target), Template: t.Path})
	}
	// Again until no name is shared, since a suffixed name may be another target's plain name,
	// with the round in the hash, since two targets may share a suffix.
	for round := 0; ; round++ {
		shared := map[string]int{}
		for _, file := range files {
			shared[file.Name]++
		}
		if len(shared) == len(files) {
			return files
		}
		for i, file := range files {
			if shared[file.Name] > 1 {
				sum := sha256.Sum256(fmt.Appendf(nil, "%d:%s", round, file.Target))
				files[i].Name += "-" + hex.EncodeToString(sum[:4])
			}
		}
	}
}

// Outcome is what apply does, or would do, with one file.
type Outcome struct {
	File
	State State
	// Content is written to the target when Write is set. Written says Execute wrote it, which
	// Err does not tell: remembering the base can fail after the write.
	Content string
	Write   bool
	Written bool
	// Base is remembered when SetBase is set. Secret says the template uses a secret value, or
	// a merge kept the app's values beside a base that did, so the file may still hold one.
	Base    string
	SetBase bool
	Secret  bool
	// Conflicts are the JSON keys both the app and the template changed; the app's value stays.
	Conflicts []string
	Missing   []string
	// Changes says whether the write changes the content at the target, as opposed to making
	// a link a real file with the content it points to.
	Changes bool
	// IfReplaced is, for a link to a file that is in the way, what a yes to replacing it does.
	IfReplaced *Outcome
	// Found is what was at the target: a link that the file replaces, or what is in the way.
	Found links.Found
	// Moved is where a folder that was in the way went.
	Moved string
	Err   error
}

// Env is what planning reads.
type Env struct {
	Repo      string
	Home      string
	Store     state.Store
	Variables map[string]string
	// Secrets are the names whose values are sensitive.
	Secrets []string
	// Unavailable are names with a value this machine cannot read; a template that uses one
	// waits for it even where it gives a default.
	Unavailable []string
	// Overwrite names the files to replace with the rendering, by Name.
	Overwrite map[string]bool
	// Recorded are the home folder paths of links apply made before.
	Recorded map[string]bool
	// Replace are the targets where someone agreed to replace what is in the way, with what
	// they saw there. Anything else found there later stays in the way.
	Replace map[string]links.Found
}

// inTheWay says whether what is at a target stays until someone agrees to replace it.
func inTheWay(found links.Found) bool {
	switch found.Kind {
	case links.OtherLink, links.RealFolder:
		return true
	case links.Nothing, links.Replaceable, links.RealFile:
	}
	return false
}

// InTheWayOf lists the targets where something is in the way of a file, with what it is.
func InTheWayOf(env Env, files []File) []links.Entry {
	var found []links.Entry
	for _, file := range files {
		path := config.ExpandHome(file.Target, env.Home)
		if f := links.Inspect(path, env.Repo, env.Recorded); inTheWay(f) && !links.InRepo(path, env.Repo) {
			found = append(found, links.Entry{Action: links.InTheWay, Target: file.Target, Path: path, Found: f})
		}
	}
	return found
}

// inspect says what is at a file's target, and whether it stays in the way: what someone agreed
// to replace does not.
func inspect(env Env, file File) (path string, found links.Found, blocked bool) {
	path = config.ExpandHome(file.Target, env.Home)
	found = links.Inspect(path, env.Repo, env.Recorded)
	return path, found, inTheWay(found) && !approved(env, path, found)
}

// Plan decides what happens to each file. It writes nothing.
func Plan(env Env, files []File) []Outcome {
	outcomes := make([]Outcome, 0, len(files))
	for _, file := range files {
		o := plan(env, file)
		if (o.Write || o.State == InTheWay) && o.Err == nil && links.InRepo(config.ExpandHome(o.Target, env.Home), env.Repo) {
			o.Write, o.Err = false, fmt.Errorf("%s: %w", o.Target, links.ErrInRepo)
		}
		outcomes = append(outcomes, o)
	}
	return outcomes
}

func approved(env Env, path string, found links.Found) bool {
	seen, ok := env.Replace[path]
	return ok && seen == found
}

func plan(env Env, file File) Outcome {
	path, found, blocked := inspect(env, file)
	if !inTheWay(found) {
		return planAt(env, file, path, found)
	}
	out := Outcome{File: file, State: InTheWay, Found: found}
	if !blocked || found.Kind == links.OtherLink {
		ifReplaced := planAt(env, file, path, found)
		// A yes is not remembered and what is in the way stays until the file renders, so a
		// file that waits for values is in the way, with a yes or without.
		if !blocked && ifReplaced.State != NeedsValues {
			return ifReplaced
		}
		out.IfReplaced = &ifReplaced
	}
	if out.IfReplaced == nil {
		out.Missing = missingValues(env, file)
	}
	return out
}

// missingValues are the values a template waits for, so what is in the way of it still names them.
func missingValues(env Env, file File) []string {
	text, err := template.ReadFile(file.Template)
	if err != nil {
		return nil
	}
	_, missing, _ := template.Render(text, env.Variables, env.Unavailable)
	return missing
}

// planAt decides what happens to a file whose target is free, or replaced with consent.
func planAt(env Env, file File, path string, found links.Found) Outcome {
	text, err := template.ReadFile(file.Template)
	if err != nil {
		return Outcome{File: file, State: BrokenTemplate, Err: err}
	}
	rendered, missing, err := template.Render(text, env.Variables, env.Unavailable)
	switch {
	case err != nil:
		return Outcome{File: file, State: BrokenTemplate, Err: err}
	case len(missing) > 0:
		return Outcome{File: file, State: NeedsValues, Missing: missing, Found: found}
	}
	live, hasLive, err := readLive(env, path, found)
	if err != nil {
		return Outcome{File: file, Found: found, State: Unreadable, Err: err}
	}
	base, hasBase, err := env.Store.Base(file.Name)
	if err != nil {
		return Outcome{File: file, Found: found, State: Unreadable, Err: err}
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
	out.File, out.Found = file, found
	out.Secret = usesSecret(env, text) || out.State == Merged && env.Store.BaseHeldSecret(file.Name)
	out.Changes = out.Write && (!hasLive || out.Content != live)
	// A link the file replaces holds the live version: it becomes a real file with that content,
	// whatever the rules decided.
	if (found.Kind == links.Replaceable || found.Kind == links.OtherLink) && hasLive && !out.Write && out.Err == nil {
		out.Content, out.Write = live, true
	}
	return out
}

// readLive reads the live version at a target. A link the file replaces holds it only while
// it points into the repo; one aqt-rig recorded that now points elsewhere holds none. A link
// to somewhere else, which is in the way, holds it while it points to a file, and a real folder
// holds none.
func readLive(env Env, path string, found links.Found) (string, bool, error) {
	switch found.Kind {
	case links.Nothing, links.RealFolder:
		return "", false, nil
	case links.Replaceable:
		if !links.Within(found.Target, links.Canonical(env.Repo)) {
			return "", false, nil
		}
	case links.OtherLink:
		if info, err := os.Stat(path); err == nil && info.IsDir() {
			return "", false, nil
		}
	case links.RealFile:
	}
	return read(path)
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

// Execute carries out the outcomes: it writes files to their targets, replacing what someone
// agreed to replace, and remembers bases. A failure is recorded on the outcome.
func Execute(env Env, outcomes []Outcome) []Outcome {
	done := make([]Outcome, 0, len(outcomes))
	for _, o := range outcomes {
		if o.Err == nil {
			o.Moved, o.Written, o.Err = execute(env, o)
		}
		var blocked *inTheWayError
		if errors.As(o.Err, &blocked) {
			o.State, o.Found, o.Write, o.Err = InTheWay, blocked.found, false, nil
		}
		done = append(done, o)
	}
	return done
}

// Change is what executing the outcome changed at its target, if anything: the file it wrote, or
// the folder it moved aside before a write that failed.
func (o Outcome) Change(home string) (state.FileChange, bool) {
	change := state.FileChange{Name: o.Name, Path: links.Absolute(config.ExpandHome(o.Target, home)), MovedTo: links.Absolute(o.Moved)}
	switch {
	case o.Written && !o.Changes:
		change.Action = state.FileLinkReplaced
	case o.Written:
		change.Action = writtenAction(o.State)
	case o.Moved != "":
		change.Action = state.FileSetAside
	default:
		return state.FileChange{}, false
	}
	return change, true
}

// writtenAction is what a write that changed the content did in a state. Only a link the file
// replaces is written in any other state, and that write changes no content.
func writtenAction(s State) state.FileAction {
	switch s {
	case Created:
		return state.FileCreated
	case Merged:
		return state.FileMerged
	case Overwritten:
		return state.FileOverwritten
	case Updated, InStep, AppEdited, Waiting, BrokenLive, NeedsValues, BrokenTemplate, Unreadable, InTheWay:
	}
	return state.FileUpdated
}

// writeFile writes through a temporary file renamed into place; tests make it fail.
var writeFile = state.ReplaceFile

// inTheWayError is something found in the way at write time that the yes did not cover.
type inTheWayError struct{ found links.Found }

func (e *inTheWayError) Error() string { return e.found.String() + " is in the way" }

func execute(env Env, o Outcome) (moved string, written bool, err error) {
	if o.Write {
		dest := config.ExpandHome(o.Target, env.Home)
		if links.InRepo(dest, env.Repo) {
			return "", false, fmt.Errorf("%s: %w", o.Target, links.ErrInRepo)
		}
		if found := links.Inspect(dest, env.Repo, env.Recorded); inTheWay(found) {
			if !approved(env, dest, found) {
				return "", false, &inTheWayError{found}
			}
			// The rename into place replaces a link to a file, and a failed write leaves it.
			// Only a folder, or a link to one, has to go first.
			if info, err := os.Stat(dest); err == nil && info.IsDir() {
				if moved, err = links.SetAside(dest, found, dest+".pre-aqt-rig"); err != nil {
					return "", false, err
				}
			}
		}
		if err := writeFile(dest, []byte(o.Content)); err != nil {
			return moved, false, err
		}
		written = true
	}
	if o.SetBase {
		return moved, written, env.Store.SetBase(o.Name, o.Base, o.Secret)
	}
	return moved, written, nil
}

// Names lists the values the files' templates use, in any branch. A template that cannot be
// read uses none.
func Names(files []File) []string {
	var names []string
	for _, file := range files {
		text, err := template.ReadFile(file.Template)
		if err != nil {
			continue
		}
		for _, name := range template.Names(text) {
			if !slices.Contains(names, name) {
				names = append(names, name)
			}
		}
	}
	return names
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
