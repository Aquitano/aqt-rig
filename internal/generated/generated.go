// Package generated writes the files rig.ts declares into the home folder, and gives back what
// was there before when a line goes, without losing what an app wrote into a file.
//
// Each file is a store of internal/engine, and the engine's rule decides every address: a leaf of
// a file written key by key, or the whole content of a text file. The records of what was there
// before are kept in the state folder.
package generated

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"

	"github.com/Aquitano/aqt-rig/internal/config"
	"github.com/Aquitano/aqt-rig/internal/doc"
	"github.com/Aquitano/aqt-rig/internal/engine"
	"github.com/Aquitano/aqt-rig/internal/links"
	"github.com/Aquitano/aqt-rig/internal/state"
)

// State is how a generated file ended, summed up from its addresses.
type State int

const (
	// Created: there was no live file, so it was written.
	Created State = iota
	// InStep: the live file already holds what the parts want, and nothing was given back.
	InStep
	// Updated: values were written.
	Updated
	// GaveBack: values were given back and nothing else was written.
	GaveBack
	// AppEdited: an app changed a text file aqt-rig wrote, and the rendering did not change. The
	// file is kept.
	AppEdited
	// KeptLeaves: a file written key by key keeps values of the app that the parts set otherwise,
	// and is written for its other leaves.
	KeptLeaves
	// Waiting: a text file holds another content than its rendering, which aqt-rig did not write
	// or both changed. The file is kept and an update waits.
	Waiting
	// BrokenLive: a live file written key by key does not parse. It is kept, and the run fails.
	BrokenLive
	// Overwritten: --overwrite named the file, so it takes what the parts want.
	Overwritten
	// NeedsValues: the parts use values this machine has not set. Nothing is decided.
	NeedsValues
	// BrokenRendering: what the parts want cannot be written into it.
	BrokenRendering
	// Unreadable: the live file or its records cannot be read. The file is kept, and the run fails.
	Unreadable
	// InTheWay: a link to somewhere else or a folder is at the target. It is kept until someone
	// at a terminal agrees to replace it.
	InTheWay
	// Raced: the file changed during the run, so nothing of it was written. The next run decides
	// it again.
	Raced
	// NotApplied: the file or its records could not be written, so nothing of it changed. The
	// next run decides it again.
	NotApplied
)

// File is one generated file of a plan.
type File struct {
	// Target is the file in the home folder, as the config writes it.
	Target string
	Format config.FileFormat
	// Parts are the calls that set the file, in the order rig.ts made them.
	Parts []config.Call
}

// Files lists a plan's generated files.
func Files(plan config.Plan) []File {
	var files []File
	for _, c := range plan.Of(config.FileCall) {
		i := slices.IndexFunc(files, func(f File) bool { return f.Target == c.Target })
		if i < 0 {
			files = append(files, File{Target: c.Target, Format: c.Format})
			i = len(files) - 1
		}
		files[i].Parts = append(files[i].Parts, c)
	}
	return files
}

// Find is the file a person named by its target: as the config writes it, or as the path the
// shell expands ~/ to. A name with .. in it names none, since a link on its way may lead elsewhere.
func Find(files []File, name, home string) (File, bool) {
	if slices.Contains(strings.Split(filepath.ToSlash(name), "/"), "..") {
		return File{}, false
	}
	i := slices.IndexFunc(files, func(f File) bool {
		return f.Target == name || filepath.Clean(name) == config.ExpandHome(f.Target, home)
	})
	if i < 0 {
		return File{}, false
	}
	return files[i], true
}

// Why says why the plan no longer declares an address that aqt-rig gives back.
type Why uint8

const (
	// LineGone: the line that set it is gone from rig.ts.
	LineGone Why = iota + 1
	// WhenFalse: the part that sets it is under an m.when that does not hold here any more.
	WhenFalse
	// OtherProfile: the machine took another profile, which does not declare it.
	OtherProfile
)

func (w Why) String() string {
	switch w {
	case LineGone:
		return "the line that set it is gone"
	case WhenFalse:
		return "its m.when no longer holds"
	case OtherProfile:
		return "the machine took another profile"
	}
	return ""
}

// Address is one address of a file as the rule decided it: a leaf, or the whole content of a text
// file, whose path is empty. It names the address and never holds a value, so it may be printed.
type Address struct {
	// Path ends where rig.ts stopped naming keys when an object of this machine set those below,
	// so several leaves of a sensitive object are one address here.
	Path    doc.Path
	Outcome engine.Outcome
	// Writes says the decision writes or gives back a value, Reset that the write puts the
	// declared value back over an app's change, Blocked that the shape of the file keeps the leaf
	// out, and Why why an address no longer declared is given back.
	Writes  bool
	Reset   bool
	Blocked bool
	Why     Why
	// Live is what an app holds at a key that sync() wraps and the app changed, and Allowed says
	// sync() allows it there. Only sync reads them, and no output shows them.
	Live    *doc.Value
	Allowed bool
}

// Outcome is what apply does, or would do, with one file.
type Outcome struct {
	File
	State State
	// Addresses are the file's addresses that are not quietly in step.
	Addresses []Address
	// Written says the target was written, and Removed that a file aqt-rig created was removed.
	Written bool
	Removed bool
	// Removes says the decision removes the file, which aqt-rig created.
	Removes bool
	Missing []string
	// Changes says whether the write changes the content at the target, as opposed to making a
	// link a real file with the content it points to.
	Changes bool
	// Overwrite says --overwrite named the file.
	Overwrite bool
	// IfReplaced is, for a link to a file that is in the way, what a yes to replacing it does.
	IfReplaced *Outcome
	// Found is what was at the target: a link that the file replaces, or what is in the way.
	Found links.Found
	// Moved is where a folder that was in the way went.
	Moved string
	// Copy is where the file as it was went, or would go, before the first write of aqt-rig into a
	// file it did not create. Only the owner removes it; the records give back.
	Copy string
	// Restore is where a folder moved aside for the file is, once the file is given back.
	// Restored says it moved back, and CopyGone that it was no longer there.
	Restore  string
	Restored bool
	CopyGone bool
	Err      error
}

// Kept are the addresses whose value of the app stays, though the parts want another.
func (o Outcome) Kept() []Address {
	var kept []Address
	for _, a := range o.Addresses {
		if a.Outcome.Kept() {
			kept = append(kept, a)
		}
	}
	return kept
}

// AppChanged is a key that sync() wraps whose value an app changed on this machine.
type AppChanged struct {
	Target string
	Path   doc.Path
	// Value is what the app holds there, and Allowed says sync() allows it.
	Value   *doc.Value
	Allowed bool
	// Conflict says the repo's value changed too, so the app's value stays here only.
	Conflict bool
}

// AppChanged are the keys that sync() wraps whose value an app changed.
func (o Outcome) AppChanged() []AppChanged {
	var changed []AppChanged
	for _, a := range o.Addresses {
		if a.Live != nil {
			changed = append(changed, AppChanged{Target: o.Target, Path: a.Path, Value: a.Live, Allowed: a.Allowed, Conflict: a.Outcome == engine.Conflict})
		}
	}
	return changed
}

// Given are the addresses the run gives back, or would.
func (o Outcome) Given() []Address {
	var given []Address
	for _, a := range o.Addresses {
		if a.Outcome == engine.GaveBack {
			given = append(given, a)
		}
	}
	return given
}

// Env is what deciding a file reads.
type Env struct {
	Repo  string
	Home  string
	Store state.Store
	// Profile is the profile the plan is of, which records name.
	Profile string
	// Known are the values of this machine the parts name.
	Known config.Known
	// Overwrite names the files to take the profile's values, by Name.
	Overwrite map[string]bool
	// Recorded are the home folder paths of links apply made before.
	Recorded map[string]bool
	// Plan remembers what each released target would hold before it changes kind.
	AfterRelease map[string]Restoration
	// Replace are the targets where someone agreed to replace what is in the way, with what
	// they saw there. Anything else found there later stays in the way.
	Replace map[string]links.Entry
	// Yes are, by file Name and address, the values someone agreed to replace: what the one
	// question saw there. A yes covers an address only while it holds that value.
	Yes map[string]map[string]*doc.Value
}

// Plan decides what happens to each file. It writes nothing.
func Plan(env Env, files []File) []Outcome {
	outcomes := make([]Outcome, 0, len(files))
	for _, file := range files {
		d := decideFile(env, file, false)
		if env.AfterRelease != nil && len(file.Parts) == 0 && d.Err == nil && (d.Changes || d.Restore != "") {
			env.AfterRelease[config.ExpandHome(file.Target, env.Home)] = Restoration{Copy: d.Restore, content: d.after}
		}
		outcomes = append(outcomes, d.Outcome)
	}
	return outcomes
}

// Apply decides each file and makes it so: it writes the file, gives back what the plan no
// longer declares, and saves the records around the write.
func Apply(env Env, files []File) []Outcome {
	env.AfterRelease = nil
	outcomes := make([]Outcome, 0, len(files))
	for _, file := range files {
		outcomes = append(outcomes, decideFile(env, file, true).Outcome)
	}
	return outcomes
}

// Released lists the files that have records but are not among files, or are among them in
// another format: the plan no longer declares that file, so apply gives back what it wrote
// there. Records that hold only a mark are listed once their file is gone, so apply clears it.
//
// A record file that cannot be read is named in the error, and the files of every other record
// file are listed beside it.
func Released(env Env, files []File) ([]File, error) {
	all, err := env.Store.AllRecords()
	if err != nil {
		err = fmt.Errorf("read the records: %w", err)
	}
	type declaration struct{ format, target string }
	declared := map[declaration]bool{}
	for _, f := range files {
		declared[declaration{string(f.Format), f.Target}] = true
	}
	var released []File
	for _, records := range all {
		if len(records.Records) == 0 && records.MovedTo == "" && !gone(env, records.Target) || declared[declaration{records.Format, records.Target}] || slices.ContainsFunc(files, func(f File) bool {
			return string(f.Format) == records.Format && sameFile(env, f.Target, records.Target)
		}) {
			continue
		}
		released = append(released, File{Target: records.Target, Format: config.FileFormat(records.Format)})
	}
	return released, err
}

func gone(env Env, target string) bool {
	_, err := os.Lstat(config.ExpandHome(target, env.Home))
	return links.Missing(err)
}

// decided is a file as the rule decided it, with what diff shows of it.
type decided struct {
	Outcome
	after     []byte
	rendering Rendering
	format    doc.Format
	tree      *doc.Value
	meta      map[string]meta
	// marked says the records mark the file: a run wrote a value that comes from a secret into it.
	marked  bool
	movedTo string
	hasLive bool
	// copies says the write is the first of aqt-rig into a real file it did not create, so the file
	// as it is gets a copy first.
	copies bool
	// raced says the link the file replaces changed before it was replaced, so nothing was.
	raced     bool
	decisions []engine.Decided[*doc.Value]
}

// hides says no output may show a text that can quote the file, its diff or a parser's message:
// its records are marked, or a part of it uses a sensitive value.
func (d *decided) hides() bool { return d.marked || d.rendering.Secret }

// decideFile refuses a file whose conditions read a sensitive value before it looks at the
// target, as apply refuses it before anything changes.
func decideFile(env Env, file File, write bool) decided {
	if exposed := Render(env.Known, file).Exposed; len(exposed) > 0 {
		return decided{Outcome: Outcome{File: file, State: BrokenRendering, Err: config.ExposedError(exposed)}}
	}
	if !write && len(env.AfterRelease) != 0 {
		path := config.ExpandHome(file.Target, env.Home)
		if restore, released := env.AfterRelease[path]; released {
			return previewReleased(env, file, path, restore)
		}
	}
	return decideTarget(env, file, write)
}

// decideTarget decides a file by what is at its target.
func decideTarget(env Env, file File, write bool) decided {
	path, found, blocked := inspect(env, file)
	if _, err := os.Lstat(path); err != nil && !links.Missing(err) {
		return decided{Outcome: Outcome{File: file, State: Unreadable, Err: err}}
	}
	if links.OnTheWay(path, env.Home) != nil {
		return decided{Outcome: Outcome{File: file, State: InTheWay, Found: found, Err: fmt.Errorf("%s: %w", file.Target, links.Reach(path, env.Home, env.Repo))}}
	}
	if Render(env.Known, file).None && found.Kind != links.Nothing && found.Kind != links.RealFile {
		// Nothing is wanted here and a folder or a link is not what aqt-rig wrote, so the give-back
		// reads no live version: what is there stays, and the records go.
		return decideAt(env, file, path, links.Found{Kind: links.Nothing}, write)
	}
	if !inTheWay(found) {
		return decideAt(env, file, path, found, write)
	}
	out := decided{Outcome: Outcome{File: file, State: InTheWay, Found: found}}
	if !blocked || found.Kind == links.OtherLink {
		ifReplaced := decideAt(env, file, path, found, write && !blocked)
		// A yes is not remembered and what is in the way stays until the file renders, so a
		// file that waits for values is in the way, with a yes or without.
		if !blocked && ifReplaced.State != NeedsValues {
			return ifReplaced
		}
		out.IfReplaced = &ifReplaced.Outcome
	}
	if out.IfReplaced == nil {
		out.Missing = Render(env.Known, file).Missing
	}
	if links.InRepo(path, env.Repo) {
		out.Err = fmt.Errorf("%s: %w", file.Target, links.ErrInRepo)
	}
	return out
}

// A dry run may give back a moved copy, an earlier value from the records, or nothing.
// The content stays private to the file decision, out of the report.
type Restoration struct {
	Copy    string
	content []byte
}

func (r Restoration) Inspect(home string) (links.Found, error) {
	if r.content != nil {
		return links.Found{Kind: links.RealFile}, nil
	}
	if r.Copy == "" {
		return links.Found{Kind: links.Nothing}, nil
	}
	if !links.InHome(r.Copy, home) || links.OnTheWay(r.Copy, home) != nil {
		return links.Found{}, links.ErrWayChanged
	}
	info, err := os.Lstat(r.Copy)
	switch {
	case links.Missing(err):
		return links.Found{Kind: links.Nothing}, nil
	case err != nil:
		return links.Found{}, err
	case links.IsLink(info):
		return links.Found{}, links.ErrWayChanged
	case info.IsDir():
		return links.Found{Kind: links.RealFolder}, nil
	default:
		return links.Found{Kind: links.RealFile}, nil
	}
}

func previewReleased(env Env, file File, path string, restore Restoration) decided {
	if err := links.Reach(path, env.Home, env.Repo); err != nil {
		return decided{Outcome: Outcome{File: file, State: InTheWay, Err: err}}
	}
	found, err := restore.Inspect(env.Home)
	if err != nil {
		return decided{Outcome: Outcome{File: file, State: Unreadable, Err: err}}
	}
	if found.Kind == links.RealFolder {
		return decided{Outcome: Outcome{File: file, State: InTheWay, Found: found}}
	}
	return decideAt(env, file, cmp.Or(restore.Copy, path), found, false)
}

// decideAt decides a file whose target is free, or replaced with consent, and writes it when
// write is set.
func decideAt(env Env, file File, path string, found links.Found, write bool) decided {
	d := decided{Outcome: Outcome{File: file, Found: found, Overwrite: env.Overwrite[file.Target]}}
	d.rendering = Render(env.Known, file)
	if len(d.rendering.Missing) > 0 {
		d.State, d.Missing = NeedsValues, d.rendering.Missing
		return d
	}
	if d.rendering.Err != nil {
		d.State, d.Err = BrokenRendering, d.rendering.reason(d.rendering.Err)
		return d
	}
	src, addresses, ok := d.read(env, path, found)
	if !ok {
		return d
	}
	// A target that does not exist is created from what the profile wants, whatever the records
	// say: the owner deleted the file.
	opts := engine.Options{Overwrite: d.Overwrite, Gone: !src.hasLive}
	if !d.plan(src, addresses, opts) {
		return d
	}
	if links.InRepo(path, env.Repo) && (writes(d.decisions) || found.Kind == links.Replaceable || found.Kind == links.OtherLink) {
		d.Err = fmt.Errorf("%s: %w", file.Target, links.ErrInRepo)
	} else {
		switch {
		case write:
			d.run(env, src, addresses, opts)
		case d.copies:
			d.Copy = copyPath(env, file)
		}
		d.moveBack(env, path, write)
	}
	d.summarize(src.hasLive, src.keyWise)
	return d
}

// source is what deciding a file reads: what is at its target, and how its addresses are named.
type source struct {
	env   Env
	path  string
	found links.Found
	// seen is the entry at the target as the run read it.
	seen    links.Entry
	format  doc.Format
	keyWise bool
	live    string
	hasLive bool
	// created says the records say the file did not exist before aqt-rig first wrote it, and
	// secret that it is marked or its parts use a secret.
	created bool
	secret  bool
	paths   map[string]doc.Path
}

// open is the file as a store of the engine, fresh for each decision.
func (s source) open() (engine.Store[*doc.Value], *target, error) {
	t := &target{env: s.env, path: s.path, found: s.found, seen: s.seen, live: s.live, hasLive: s.hasLive}
	if !s.keyWise {
		return &textStore{target: t}, t, nil
	}
	store, err := newKeyStore(t, s)
	return store, t, err
}

// read reads the live file and the records, and lists the addresses. It says whether it could.
func (d *decided) read(env Env, path string, found links.Found) (source, []engine.Address[*doc.Value], bool) {
	src := source{env: env, path: path, found: found, seen: links.Entry{Path: path}.Looked(), paths: map[string]doc.Path{}}
	var err error
	if restored := env.AfterRelease[path].content; restored != nil {
		src.live, src.hasLive = string(restored), true
	} else if src.live, src.hasLive, err = readLive(env, path, found); err != nil {
		d.State, d.Err = Unreadable, err
		return src, nil, false
	}
	stored, err := records(env, d.File)
	if err != nil {
		d.State, d.Err = Unreadable, err
		return src, nil, false
	}
	d.hasLive, d.marked, d.movedTo, src.created = src.hasLive, stored.Secret, stored.MovedTo, stored.Created
	src.secret = d.hides()
	src.format, src.keyWise = d.Format.KeyWise()
	addresses, metas, err := addressesOf(env, d.File, src.format, src.keyWise, d.rendering, stored)
	if err != nil {
		d.State, d.Err = Unreadable, err
		return src, nil, false
	}
	d.meta = metas
	for key, m := range metas {
		src.paths[key] = m.path
	}
	return src, addresses, true
}

// plan decides the addresses without writing, and says whether the file can be written as
// decided.
func (d *decided) plan(src source, addresses []engine.Address[*doc.Value], opts engine.Options) bool {
	store, _, err := src.open()
	if err != nil {
		d.State, d.Err = BrokenLive, err
		return false
	}
	d.format, d.decisions = src.format, engine.Plan(store, addresses, opts)
	content, err := contentOf(store, src.live, src.hasLive)
	if err != nil {
		d.State, d.Err = BrokenRendering, d.rendering.reason(err)
		return false
	}
	if keys, ok := store.(*keyStore); ok {
		d.tree = keys.tree
	}
	d.Changes = writes(d.decisions) && (!src.hasLive || content == nil || string(content) != src.live)
	d.Removes = writes(d.decisions) && src.hasLive && content == nil
	d.copies = d.firstWrite(src, store)
	if src.env.AfterRelease != nil && d.rendering.None && d.Changes {
		d.after = content
	}
	return true
}

// firstWrite says the decided write is the first of aqt-rig into a real file it did not create
// and that holds something: each record still holds what was there before as its base, once the
// value a cut-off run wrote is read as its base.
func (d *decided) firstWrite(src source, kind engine.Kind[*doc.Value]) bool {
	if !d.Changes || d.Removes || src.found.Kind != links.RealFile || src.live == "" || src.created {
		return false
	}
	return !slices.ContainsFunc(d.decisions, func(x engine.Decided[*doc.Value]) bool {
		if x.Record == nil {
			return false
		}
		base := x.Record.Base
		if x.Record.Pending != nil && kind.Equal(x.Live, *x.Record.Pending) {
			base = *x.Record.Pending
		}
		return !kind.Equal(x.Record.Before, base)
	})
}

// copyPath is where the copy before a first write goes: the free .pre-aqt-rig path beside the
// target. A dry run counts the copy a release moves back to the target first as free.
func copyPath(env Env, file File) string {
	target := config.ExpandHome(file.Target, env.Home)
	movesBack := env.AfterRelease[target].Copy
	backup := target + ".pre-aqt-rig"
	path := backup
	for n := 2; path != movesBack && links.Exists(path); n++ {
		path = fmt.Sprintf("%s-%d", backup, n)
	}
	return path
}

// run applies the file: the engine decides it again and saves it in three steps, and a link the
// file replaces becomes a real file even when nothing changed.
func (d *decided) run(env Env, src source, addresses []engine.Address[*doc.Value], opts engine.Options) {
	store, t, err := src.open()
	if err != nil {
		d.State, d.Err = BrokenLive, err
		return
	}
	// The record of the file itself is made once, with the first records: it says the file was absent.
	created := src.created || !src.hasLive && !slices.ContainsFunc(addresses, func(a engine.Address[*doc.Value]) bool { return a.Record != nil })
	// Gone means nothing is at the path. A release leaves a link the owner put there unread, which
	// is not gone: the file behind it may still hold the value.
	if d.marked && !src.hasLive && gone(env, d.Target) {
		if d.Err = unmark(env, d.File); d.Err != nil {
			return
		}
	}
	t.secret, t.copies = d.writesSecret(), d.copies
	if info, err := os.Stat(src.path); err == nil && info.IsDir() {
		t.aside = links.FreeBackup(src.path + ".pre-aqt-rig")
	}
	cut := &points{Store: store}
	result := engine.Run(cut, addresses, opts, cut.saving(saver(env, d.File, addresses, d.meta, created, t)))
	d.decisions = result.Decided
	var blocked *inTheWayError
	switch {
	case errors.As(result.Err, &blocked):
		d.Found = blocked.found
	case errors.Is(result.Err, engine.ErrChanged):
	case result.Err != nil:
		d.Err = result.Err
	}
	d.Written, d.Removed, d.Moved, d.Copy = t.written, t.removed, t.moved, t.copy
	if !errors.Is(result.Err, engine.ErrChanged) {
		d.replaceLink(src, t)
	}
}

// replaceLink makes a link the file replaces a real file with the live version it holds, whatever
// the rule decided, while the link and what it points to are still what the run read.
func (d *decided) replaceLink(src source, t *target) {
	if (d.Found.Kind != links.Replaceable && d.Found.Kind != links.OtherLink) || !src.hasLive || t.written || d.Err != nil {
		return
	}
	switch _, _, err := t.reread(); {
	case errors.Is(err, engine.ErrChanged):
		d.raced = true
	case err != nil:
		d.Err = err
	default:
		if err := t.put([]byte(src.live)); errors.Is(err, engine.ErrChanged) {
			d.raced = true
		} else {
			d.Err = err
		}
		d.Written, d.Moved = t.written, t.moved
	}
}

// moveBack gives back a folder a yes moved aside for the file once the file is given back, by
// the rule of links.GiveBack: the record of the folder goes once it is back, gone, or stays
// where it is because something of the owner's is at the target. Without write it only names
// the folder that would move back.
func (d *decided) moveBack(env Env, path string, write bool) {
	if !d.rendering.None || d.Err != nil {
		return
	}
	if !write {
		if d.movedTo == "" {
			return
		}
		// A release reads no live content from an owner's link or folder, but it still occupies the path.
		if _, err := os.Lstat(path); d.Removes || errors.Is(err, os.ErrNotExist) {
			d.Restore = d.movedTo
		}
		return
	}
	stored, err := records(env, d.File)
	if err != nil {
		d.Err = fmt.Errorf("read the records: %w", err)
		return
	}
	if stored.MovedTo == "" || len(stored.Records) > 0 {
		return
	}
	d.Restore = stored.MovedTo
	if d.Restored, d.CopyGone, d.Err = links.GiveBack(stored.MovedTo, path, env.Home, env.Repo); d.Err != nil {
		return
	}
	stored.MovedTo = ""
	if err := env.Store.SaveRecords(stored); err != nil {
		d.Err = fmt.Errorf("save the records: %w", err)
	}
}

// writesSecret says whether the decisions write a value that comes from a secret into the file.
func (d *decided) writesSecret() bool {
	_, keyWise := d.Format.KeyWise()
	return slices.ContainsFunc(d.decisions, func(x engine.Decided[*doc.Value]) bool {
		if x.Want.Released() || !x.Writes {
			return false
		}
		return !keyWise && d.rendering.Secret || d.fromSecret(d.meta[x.Key].path)
	})
}

// fromSecret says whether the parts set a leaf from a secret.
func (d *decided) fromSecret(path doc.Path) bool {
	return slices.ContainsFunc(d.rendering.SecretLeaves, func(secret doc.Path) bool { return doc.Overlaps(d.format, secret, path) })
}

// unmark takes the mark from the records of a file apply found gone: nothing else clears it.
func unmark(env Env, file File) error {
	stored, err := recordsAt(env, file)
	if err != nil {
		return err
	}
	stored.Secret = false
	if err := env.Store.SaveRecords(stored); err != nil {
		return fmt.Errorf("save the records: %w", err)
	}
	return nil
}

// contentOf is what a write of the store would leave in the file, or nil when it removes a text
// file. A dry run and apply both find a file whose changes cannot be written here.
func contentOf(store engine.Store[*doc.Value], live string, hasLive bool) ([]byte, error) {
	switch s := store.(type) {
	case *keyStore:
		return s.content([]byte(live), hasLive)
	case *textStore:
		if s.staged && s.next != nil {
			return []byte(s.next.Text), nil
		}
		if s.staged {
			return nil, nil
		}
	}
	return []byte(live), nil
}

func writes(decisions []engine.Decided[*doc.Value]) bool {
	return slices.ContainsFunc(decisions, func(d engine.Decided[*doc.Value]) bool { return d.Writes })
}

// summarize sums the addresses up into the file's state.
func (d *decided) summarize(hasLive, keyWise bool) {
	seen := map[engine.Outcome]bool{}
	for _, x := range d.decisions {
		seen[x.Outcome] = true
		if !x.Outcome.Quiet() {
			m := d.meta[x.Key]
			a := Address{Path: m.shown, Outcome: x.Outcome, Writes: x.Writes, Reset: x.Reset, Blocked: x.Blocked, Why: m.why}
			if wrapped, ok := d.rendering.Synced[x.Key]; ok && (x.Outcome == engine.ChangedOutside || x.Outcome == engine.Conflict) {
				a.Live, a.Allowed = x.Live, wrapped.Allows(x.Live)
			}
			if !slices.ContainsFunc(d.Addresses, func(b Address) bool { return reflect.DeepEqual(a, b) }) {
				d.Addresses = append(d.Addresses, a)
			}
		}
	}
	seen[engine.Raced] = seen[engine.Raced] || d.raced
	d.State = stateOf(seen, hasLive, keyWise, d.Overwrite)
}

func stateOf(seen map[engine.Outcome]bool, hasLive, keyWise, overwrite bool) State {
	kept := slices.ContainsFunc([]engine.Outcome{engine.InTheWay, engine.ChangedOutside, engine.Conflict}, func(o engine.Outcome) bool { return seen[o] })
	switch {
	case seen[engine.Raced]:
		return Raced
	case seen[engine.Failed]:
		return NotApplied
	case !hasLive && seen[engine.Wrote]:
		return Created
	case kept && keyWise:
		return KeptLeaves
	case kept && seen[engine.ChangedOutside]:
		return AppEdited
	case kept:
		return Waiting
	case seen[engine.Wrote] && overwrite:
		return Overwritten
	case seen[engine.Wrote]:
		return Updated
	case seen[engine.GaveBack]:
		return GaveBack
	}
	return InStep
}

// records reads the records of a file. Records made for another format belong to another file,
// so they are none, but for the mark, which is the target's.
func records(env Env, file File) (state.StoreRecords, error) {
	stored, err := recordsAt(env, file)
	if stored.Format != string(file.Format) {
		return state.StoreRecords{Secret: stored.Secret}, err
	}
	return stored, err
}

// recordsAt reads what the records hold for a file's target in any format, also when they were
// kept under another target that is the same file, such as ~/.Foo for ~/.foo where names ignore
// case.
func recordsAt(env Env, file File) (state.StoreRecords, error) {
	stored, ok, err := env.Store.Records(file.Target)
	if err == nil && !ok {
		stored, _ = respelled(env, file)
	}
	return stored, err
}

// respelled are the records kept under another target that is the same file as file's.
func respelled(env Env, file File) (state.StoreRecords, bool) {
	// A record file that cannot be read is another file's failure, reported where it is released.
	all, _ := env.Store.AllRecords()
	for _, stored := range all {
		if stored.Target != file.Target && sameFile(env, stored.Target, file.Target) {
			return stored, true
		}
	}
	return state.StoreRecords{}, false
}

// sameFile says whether two targets name one file that exists.
func sameFile(env Env, a, b string) bool {
	infoA, errA := os.Stat(config.ExpandHome(a, env.Home))
	infoB, errB := os.Stat(config.ExpandHome(b, env.Home))
	return errA == nil && errB == nil && os.SameFile(infoA, infoB)
}

// meta is what an address is beyond its key: its path, how many keys of it rig.ts named, the part
// of the path output may show, and why it is given back.
type meta struct {
	path  doc.Path
	named int
	shown doc.Path
	why   Why
}

// shownPath is path without the keys that may be a sensitive value's: those below a leaf the parts
// set from a secret, and of a leaf no part sets any more those rig.ts did not name. A record that
// does not say how many it named shows only the first key in a file that holds a secret.
func (out Rendering) shownPath(format doc.Format, path doc.Path, named int, released, secret bool) doc.Path {
	for _, leaf := range out.SecretLeaves {
		if len(leaf) < len(path) && doc.Overlaps(format, leaf, path) {
			return path[:len(leaf)]
		}
	}
	switch {
	case !released:
	case named > 0:
		return path[:min(named, len(path))]
	case secret:
		return path[:min(1, len(path))]
	}
	return path
}

var errHiddenReason = errors.New("a sensitive value it holds has no form in this format; the reason is not shown, since it may name a key of the value")

// reason is why the parts cannot be written, unless that may name a key inside a sensitive value.
func (out Rendering) reason(err error) error {
	for _, leaf := range out.Leaves {
		if len(out.SecretLeaves) > 0 && out.Named[doc.Key(leaf.Path)] < len(leaf.Path) {
			return errHiddenReason
		}
	}
	return err
}

// addressesOf lists the addresses of a file: what the parts declare, in order, then what the
// records hold that the parts no longer declare.
func addressesOf(env Env, file File, format doc.Format, keyWise bool, rendering Rendering, stored state.StoreRecords) ([]engine.Address[*doc.Value], map[string]meta, error) {
	keyOf := func(path doc.Path) string {
		if !keyWise {
			return ""
		}
		return doc.Key(path)
	}
	held := map[string]*engine.Record[*doc.Value]{}
	for _, r := range stored.Records {
		record, err := recordOf(r)
		if err != nil {
			return nil, nil, fmt.Errorf("the records of %s: %w", file.Target, err)
		}
		held[keyOf(r.Address)] = record
	}
	var addresses []engine.Address[*doc.Value]
	metas := map[string]meta{}
	add := func(path doc.Path, named int, want engine.Want[*doc.Value], why Why) {
		key := keyOf(path)
		if _, seen := metas[key]; seen {
			return
		}
		metas[key] = meta{path: path, named: named, why: why, shown: rendering.shownPath(format, path, named, want.Released(), stored.Secret)}
		a := engine.Address[*doc.Value]{Key: key, Want: want, Record: held[key], KeepOnRelease: keyWise}
		if keyWise && !want.Released() {
			a.Enforce = rendering.Modes[key] == config.Enforce
		}
		if keyWise && want.Released() {
			a.MakeRoom = slices.ContainsFunc(rendering.Leaves, func(l doc.Leaf) bool { return doc.Overlaps(format, l.Path, path) })
		}
		if seen, ok := env.Yes[file.Target][key]; ok {
			a.Yes = &seen
		}
		addresses = append(addresses, a)
	}
	switch {
	case rendering.None:
	case keyWise:
		for _, l := range rendering.Leaves {
			add(l.Path, rendering.Named[doc.Key(l.Path)], engine.Declare(doc.InFormat(format, l.Value)), 0)
		}
	default:
		add(nil, 0, engine.Declare(text(rendering.Text)), 0)
	}
	for _, r := range stored.Records {
		add(r.Address, r.Named, engine.Release[*doc.Value](), whyGone(env, file, format, keyWise, r))
	}
	return addresses, metas, nil
}

// whyGone says why the plan no longer declares a recorded address.
func whyGone(env Env, file File, format doc.Format, keyWise bool, r state.Record) Why {
	if r.Profile != env.Profile {
		return OtherProfile
	}
	for _, part := range file.Parts {
		if decision, _, _ := env.Known.Decide(part.When); decision != config.DoesNotHold {
			continue
		}
		if !keyWise || slices.ContainsFunc(part.Doc.Leaves(), func(l config.Leaf) bool { return doc.SameLeaf(format, l.Path, r.Address) }) {
			return WhenFalse
		}
	}
	return LineGone
}

func recordOf(r state.Record) (*engine.Record[*doc.Value], error) {
	before, err := valueOf(r.Before)
	if err != nil {
		return nil, err
	}
	base, err := valueOf(r.Base)
	if err != nil {
		return nil, err
	}
	record := &engine.Record[*doc.Value]{Before: before, Base: base, Enforced: r.Enforced}
	if len(r.Pending) > 0 {
		pending, err := valueOf(r.Pending)
		if err != nil {
			return nil, err
		}
		record.Pending = &pending
	}
	return record, nil
}

func valueOf(raw json.RawMessage) (*doc.Value, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	return doc.UnmarshalTyped(raw)
}

func rawOf(v *doc.Value) (json.RawMessage, error) {
	if v == nil {
		return nil, nil
	}
	return doc.MarshalTyped(v)
}

// saved is a record as the state folder holds it, without its address and profile.
func saved(record engine.Record[*doc.Value]) (state.Record, error) {
	out := state.Record{Enforced: record.Enforced}
	var err error
	if out.Before, err = rawOf(record.Before); err != nil {
		return out, err
	}
	if out.Base, err = rawOf(record.Base); err != nil || record.Pending == nil {
		return out, err
	}
	out.Pending, err = rawOf(*record.Pending)
	return out, err
}

// saver saves the records of a file in the state folder, in the order of its addresses. A record
// the plan declares is the current profile's, and one it no longer declares keeps its profile.
func saver(env Env, file File, addresses []engine.Address[*doc.Value], metas map[string]meta, created bool, t *target) engine.Saver[*doc.Value] {
	stored, _ := records(env, file)
	profiles := map[string]string{}
	for _, r := range stored.Records {
		profiles[doc.Key(r.Address)] = r.Profile
	}
	return func(records engine.Records[*doc.Value]) error {
		movedTo := stored.MovedTo
		if movedTo != "" && !links.InHome(movedTo, env.Home) {
			movedTo = ""
		}
		out := state.StoreRecords{Target: file.Target, Format: string(file.Format), Secret: t.marks(stored.Secret), Created: created && (stored.Created || !t.tried || t.written), MovedTo: cmp.Or(movedTo, t.movedTo())}
		for _, a := range addresses {
			record, ok := records[a.Key]
			if !ok {
				continue
			}
			r, err := saved(record)
			if err != nil {
				return err
			}
			r.Address, r.Named, r.Profile = metas[a.Key].path, metas[a.Key].named, env.Profile
			if a.Want.Released() {
				r.Profile = profiles[doc.Key(metas[a.Key].path)]
			}
			out.Records = append(out.Records, r)
		}
		if err := env.Store.SaveRecords(out); err != nil || stored.Target == "" || stored.Target == file.Target {
			return err
		}
		return env.Store.SaveRecords(state.StoreRecords{Target: stored.Target})
	}
}

// Question is a value in the way of a file, for the one question: a key the file holds that the
// profile sets otherwise, or a text file's content, which aqt-rig has no record of. It never
// holds the value it saw in a form that prints.
type Question struct {
	Target string
	// Path is the leaf, empty for a text file.
	Path doc.Path
	key  string
	seen *doc.Value
}

// ValuesInTheWay lists the values in the way of the files that render here: a key the file holds
// that the profile sets otherwise, and the content of a file written whole, wherever the rule
// takes it on a yes.
func ValuesInTheWay(env Env, files []File) []Question {
	var questions []Question
	for _, file := range files {
		rendering := Render(env.Known, file)
		if !rendering.renders() || env.Overwrite[file.Target] {
			continue
		}
		path, found, _ := inspect(env, file)
		if inTheWay(found) || links.OnTheWay(path, env.Home) != nil {
			continue
		}
		live, hasLive, err := readLive(env, path, found)
		if err != nil || !hasLive {
			continue
		}
		stored, err := records(env, file)
		if err != nil {
			continue
		}
		questions = append(questions, questionsOf(file, rendering, live, stored)...)
	}
	return questions
}

func questionsOf(file File, rendering Rendering, live string, stored state.StoreRecords) []Question {
	format, keyWise := file.Format.KeyWise()
	held := map[string]*engine.Record[*doc.Value]{}
	for _, r := range stored.Records {
		key := ""
		if keyWise {
			key = doc.Key(r.Address)
		}
		if record, err := recordOf(r); err == nil {
			held[key] = record
		}
	}
	if !keyWise {
		seen := text(live)
		a := engine.Address[*doc.Value]{Record: held[""], Want: engine.Declare(text(rendering.Text))}
		if a.Decide(&textStore{}, seen, engine.Consent{}).Outcome != engine.InTheWay {
			return nil
		}
		return []Question{{Target: file.Target, seen: seen}}
	}
	tree, err := doc.Parse(format, []byte(live))
	if err != nil {
		return nil
	}
	var questions []Question
	for _, leaf := range rendering.Leaves {
		key := doc.Key(leaf.Path)
		seen, blocked := doc.Look(tree, leaf.Path)
		if blocked {
			continue
		}
		want := doc.InFormat(format, leaf.Value)
		a := engine.Address[*doc.Value]{Record: held[key], Want: engine.Declare(want), Enforce: rendering.Modes[key] == config.Enforce}
		if a.Decide(&keyStore{}, seen, engine.Consent{}).Outcome != engine.InTheWay {
			continue
		}
		questions = append(questions, Question{Target: file.Target, Path: rendering.shownPath(format, leaf.Path, 0, false, false), key: key, seen: seen})
	}
	return questions
}

// Agree is env with a yes to the questions: each covers its address while it holds what the
// question saw.
func (env Env) Agree(questions []Question) Env {
	yes := map[string]map[string]*doc.Value{}
	for name, keys := range env.Yes {
		yes[name] = maps.Clone(keys)
	}
	for _, q := range questions {
		if yes[q.Target] == nil {
			yes[q.Target] = map[string]*doc.Value{}
		}
		yes[q.Target][q.key] = q.seen
	}
	env.Yes = yes
	return env
}

// Change is what applying the outcome changed at its target, if anything: the file it wrote or
// removed, or the folder it moved aside before a write that failed.
func (o Outcome) Change(home string) (state.FileChange, bool) {
	change := state.FileChange{Name: o.Target, Path: links.Absolute(config.ExpandHome(o.Target, home)), MovedTo: links.Absolute(o.Moved)}
	switch {
	case o.Removed:
		change.Action = state.FileRemoved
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
	case KeptLeaves:
		return state.FileMerged
	case Overwritten:
		return state.FileOverwritten
	case GaveBack:
		return state.FileGaveBack
	case Updated, InStep, AppEdited, Waiting, BrokenLive, NeedsValues, BrokenRendering, Unreadable, InTheWay, Raced, NotApplied:
	}
	return state.FileUpdated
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

// InTheWayOf lists the targets where something is in the way of a file that renders here, with
// what it is, leaving out a link to a file that a yes could not write, such as one that does not
// parse.
func InTheWayOf(env Env, files []File) []links.Entry {
	var found []links.Entry
	for _, file := range files {
		if !Render(env.Known, file).renders() {
			continue
		}
		path := config.ExpandHome(file.Target, env.Home)
		f := links.Inspect(path, env.Repo, env.Recorded)
		if !inTheWay(f) || links.Reach(path, env.Home, env.Repo) != nil || f.Kind == links.OtherLink && decideAt(env, file, path, f, false).Err != nil {
			continue
		}
		found = append(found, links.Entry{Action: links.InTheWay, Target: file.Target, Path: path, Found: f}.Looked())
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

func approved(env Env, path string, found links.Found) bool {
	seen, ok := env.Replace[path]
	return ok && seen.Found == found && seen.Unchanged()
}

// Rendering is what a file's parts want on this machine: its parts that hold, folded in order,
// with every value of the machine filled in.
type Rendering struct {
	// Modes are the modes of the leaves of a file written key by key, by their key, and Synced
	// the leaves that sync() wraps.
	Modes  map[string]config.SettingMode
	Synced map[string]config.Value
	// Named is, by the key of a leaf, how many keys of its path rig.ts wrote. An object of this
	// machine sets the leaves below them.
	Named map[string]int
	// Text is the content of a file written whole, and Leaves the leaves of a file written key by
	// key, or of the object an INI or git config file is written from.
	Text   string
	Leaves []doc.Leaf
	// Err says why an INI or git config file cannot be written from its object.
	Err error
	// Missing are the values it waits for, and Secret says it holds a sensitive one.
	Missing []string
	Secret  bool
	// SecretLeaves are the leaves that hold a sensitive value.
	SecretLeaves []doc.Path
	// Exposed are the sensitive names a part's conditions read.
	Exposed []string
	// None says that no part holds on this machine.
	None bool
}

// Render folds the parts of a file that hold on this machine. The parts of a file written from an
// object merge key by key, a later leaf replacing an earlier one, and an INI or git config file is
// then written whole from the object; a text file's later part replaces an earlier one.
func Render(known config.Known, file File) Rendering {
	var out Rendering
	held := false
	for _, part := range file.Parts {
		decision, _, missing := known.Decide(part.When)
		switch decision {
		case config.DoesNotHold:
			continue
		case config.Undecided:
			out.Missing = appendNew(out.Missing, missing...)
			continue
		case config.Exposes:
			out.Exposed = appendNew(out.Exposed, missing...)
			continue
		case config.Holds:
		}
		held = true
		resolved := known.Resolve(part.Doc)
		out.Missing = appendNew(out.Missing, resolved.Missing...)
		out.Secret = out.Secret || len(resolved.Sensitive) > 0
		if len(resolved.Missing) > 0 {
			continue
		}
		if format, object := file.Format.Object(); object {
			out.addLeaves(known, format, part.Doc, resolved.Value)
		} else {
			out.Text = resolved.Plain()
		}
	}
	out.None = !held && len(out.Missing) == 0 && len(out.Exposed) == 0
	if len(out.Missing) == 0 {
		out.writeWhole(file.Format)
	}
	return out
}

// writeWhole writes an INI or git config file whole from the leaves its parts set.
func (out *Rendering) writeWhole(format config.FileFormat) {
	var text []byte
	switch format {
	case config.INIFile:
		text, out.Err = doc.WriteINI(out.Leaves)
	case config.GitconfigFile:
		text, out.Err = doc.WriteGitconfig(out.Leaves)
	case config.JSONFile, config.TOMLFile, config.TextFile:
		return
	}
	out.Text = string(text)
}

// addLeaves folds the leaves of a part into what a file written key by key wants.
func (out *Rendering) addLeaves(known config.Known, format doc.Format, part, resolved config.Value) {
	if out.Modes == nil {
		out.Modes, out.Synced, out.Named = make(map[string]config.SettingMode), make(map[string]config.Value), make(map[string]int)
	}
	written := map[string]bool{}
	for _, leaf := range part.Leaves() {
		key := doc.Key(leaf.Path)
		written[key] = true
		out.Modes[key] = leaf.Mode
		delete(out.Synced, key)
		if leaf.Mode == config.Sync {
			out.Synced[key] = leaf.Value
		}
		if len(known.Resolve(leaf.Value).Sensitive) > 0 {
			out.SecretLeaves = append(out.SecretLeaves, leaf.Path)
		}
	}
	for _, leaf := range doc.Leaves(resolved.Shape()) {
		named := len(leaf.Path)
		for named > 0 && !written[doc.Key(leaf.Path[:named])] {
			named--
		}
		out.Named[doc.Key(leaf.Path)] = named
		out.Leaves = fold(format, out.Leaves, leaf)
	}
}

// fold sets a leaf of a later part over the leaves of the earlier ones. It takes the place of the
// same leaf, and replaces every leaf it leads into or that leads into it, as an object of a later
// part merges key by key and anything else replaces.
func fold(format doc.Format, leaves []doc.Leaf, next doc.Leaf) []doc.Leaf {
	if i := slices.IndexFunc(leaves, func(l doc.Leaf) bool { return doc.SameLeaf(format, l.Path, next.Path) }); i >= 0 {
		leaves[i] = next
		return leaves
	}
	leaves = slices.DeleteFunc(leaves, func(l doc.Leaf) bool { return doc.Overlaps(format, l.Path, next.Path) })
	return append(leaves, next)
}

// renders says whether the file can be written here: a part of it holds, and nothing of it waits
// for a value, shows a sensitive one or cannot be written.
func (out Rendering) renders() bool {
	return !out.None && len(out.Missing)+len(out.Exposed) == 0 && out.Err == nil
}

func appendNew(list []string, names ...string) []string {
	for _, name := range names {
		if !slices.Contains(list, name) {
			list = append(list, name)
		}
	}
	return list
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
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	return string(data), true, nil
}

// writeFile writes through a temporary file renamed into place; tests make it fail.
var writeFile = state.ReplaceFile

// inTheWayError is something found in the way at write time that the yes did not cover.
type inTheWayError struct{ found links.Found }

func (e *inTheWayError) Error() string { return e.found.String() + " is in the way" }

// normalizeNewlines reads CRLF as LF, so a file an editor on Windows saved compares as the same.
func normalizeNewlines(text string) string {
	return strings.ReplaceAll(strings.ReplaceAll(text, "\r\n", "\n"), "\r", "\n")
}
