// Package links links files from the home folder into the repo and removes dead links.
// It plans first and executes the plan after, so a dry run prints the plan and writes nothing.
package links

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"github.com/Aquitano/aqt-rig/internal/state"
)

// Action is what apply does, or would do, at one path in the home folder.
type Action int

const (
	// Create makes a link where nothing is.
	Create Action = iota
	// InPlace is a link that already points at its source.
	InPlace
	// Relink replaces a link aqt-rig recorded, a dead link, or a link into the repo.
	Relink
	// InTheWay is anything else where a link should go: a link to somewhere else, a real file
	// or a real folder. It is replaced only when someone says so, and a real file or folder
	// moves aside to Backup.
	InTheWay
	// SourceMissing is a link whose source does not exist in the repo.
	SourceMissing
	// RemoveDead removes a dead link into the repo from a folder the config lists under clean.
	RemoveDead
	// RemoveStale removes a link aqt-rig made that the profile no longer asks for.
	RemoveStale
)

// Want asks for a link at Path, shown to people as Target, to Source, a slash path in the repo.
// Backup is where a real file or folder in the way moves; empty means Path with .pre-aqt-rig added.
type Want struct {
	Target string
	Path   string
	Source string
	Backup string
}

type Entry struct {
	Action Action
	// Target is the path as people read it: ~/.gitconfig.
	Target string
	Path   string
	// Source is absolute. Removals have none.
	Source string
	// Found is what is in the way, for InTheWay.
	Found  Found
	Backup string
	// seen is what Plan found at Path. Execute acts only while the path still holds it.
	seen seen
	// changed marks a path that holds something else than Plan found, which no yes covers.
	changed bool
	repo    string
}

// seen is what holds a path: nothing, or one file, folder or link, with a link's text.
type seen struct {
	info fs.FileInfo
	link string
}

func look(path string) seen {
	info, err := os.Lstat(path)
	if err != nil {
		return seen{}
	}
	s := seen{info: info}
	if IsLink(info) {
		s.link, _ = os.Readlink(path)
	}
	return s
}

// same says whether both are the same object, not merely one of the same kind: a file swapped
// for another file, or the link of the same text in another folder, is something else.
func (s seen) same(other seen) bool {
	if s.info == nil || other.info == nil {
		return s.info == nil && other.info == nil
	}
	return os.SameFile(s.info, other.info) && s.link == other.link
}

// Kind is what Inspect finds at a path.
type Kind int

const (
	// Nothing is at the path.
	Nothing Kind = iota
	// Replaceable is a link aqt-rig recorded, a dead link, or a link into the repo.
	Replaceable
	// OtherLink is a link to somewhere outside the repo.
	OtherLink
	RealFile
	RealFolder
)

// Found is what is at a path: its kind and, for a link, where it points.
type Found struct {
	Kind   Kind
	Target string
}

func (f Found) String() string {
	switch f.Kind {
	case OtherLink:
		return "a link to " + f.Target
	case RealFile:
		return "a real file"
	case RealFolder:
		return "a real folder"
	case Replaceable:
		return "a link aqt-rig replaces"
	case Nothing:
		return "nothing"
	}
	return "unknown"
}

// Inspect says what is at path. Anything but Nothing and Replaceable is in the way of a link
// or file aqt-rig puts there.
func Inspect(path, repo string, recorded map[string]bool) Found {
	info, err := os.Lstat(path)
	switch {
	case err != nil:
		return Found{Kind: Nothing}
	case !IsLink(info) && info.IsDir():
		return Found{Kind: RealFolder}
	case !IsLink(info):
		return Found{Kind: RealFile}
	}
	target, _ := Target(path)
	_, statErr := os.Stat(path)
	if recorded[filepath.Clean(path)] || Missing(statErr) || Within(target, Canonical(repo)) {
		return Found{Kind: Replaceable, Target: target}
	}
	return Found{Kind: OtherLink, Target: target}
}

type Input struct {
	Home string
	Repo string
	Want []Want
	// Clean are folders, absolute, whose dead links into the repo are removed.
	Clean []string
	// Recorded are the links apply made before.
	Recorded []state.Link
}

func recordedPaths(links []state.Link) map[string]bool {
	paths := map[string]bool{}
	for _, link := range links {
		paths[filepath.Clean(link.Path)] = true
	}
	return paths
}

// Plan decides what to do at every path. It changes nothing.
func Plan(in Input) []Entry {
	repo := Canonical(in.Repo)
	wanted := map[string]bool{}
	for _, want := range in.Want {
		wanted[filepath.Clean(want.Path)] = true
	}
	var entries []Entry
	planned := map[string]bool{}
	add := func(e Entry) {
		if !planned[e.Path] {
			planned[e.Path] = true
			e.seen, e.repo = look(e.Path), repo
			entries = append(entries, e)
		}
	}
	for _, dir := range in.Clean {
		for _, path := range deadLinksInto(dir, repo) {
			if !wanted[path] {
				add(Entry{Action: RemoveDead, Target: display(path, in.Home), Path: path})
			}
		}
	}
	for _, link := range in.Recorded {
		path := filepath.Clean(link.Path)
		if target, ok := Target(path); ok && !wanted[path] && SamePath(target, located(link.Source)) {
			add(Entry{Action: RemoveStale, Target: display(path, in.Home), Path: path})
		}
	}
	recorded := recordedPaths(in.Recorded)
	for _, want := range in.Want {
		e := Entry{Target: want.Target, Path: filepath.Clean(want.Path), Source: filepath.Join(repo, filepath.FromSlash(want.Source)), Backup: want.Backup}
		if e.Backup == "" {
			e.Backup = e.Path + ".pre-aqt-rig"
		}
		e.Action, e.Found = decide(want, e.Source, repo, recorded)
		add(e)
	}
	return entries
}

func decide(want Want, source, repo string, recorded map[string]bool) (Action, Found) {
	if !Exists(source) {
		return SourceMissing, Found{}
	}
	// A real path that is the source itself, because a folder above it links into the repo.
	// Replacing it would delete the source.
	if target, isLink := Target(want.Path); isLink && SamePath(target, source) || sameFile(want.Path, source) {
		return InPlace, Found{}
	}
	found := Inspect(want.Path, repo, recorded)
	switch found.Kind {
	case Nothing:
		return Create, found
	case Replaceable:
		return Relink, found
	case OtherLink, RealFile, RealFolder:
	}
	return InTheWay, found
}

func sameFile(a, b string) bool {
	infoA, errA := os.Stat(a)
	infoB, errB := os.Stat(b)
	return errA == nil && errB == nil && os.SameFile(infoA, infoB)
}

func deadLinksInto(dir, repo string) []string {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var dead []string
	for _, entry := range entries {
		path := filepath.Join(dir, entry.Name())
		target, isLink := Target(path)
		if _, err := os.Stat(path); isLink && Missing(err) && Within(target, repo) {
			dead = append(dead, path)
		}
	}
	return dead
}

func display(path, home string) string {
	if rel, err := filepath.Rel(home, path); err == nil && filepath.IsLocal(rel) {
		return "~/" + filepath.ToSlash(rel)
	}
	return path
}

// Result is an entry after execution. Replaced is set when someone agreed to replace what was
// in the way, Moved to where a real file or folder that was in the way went, and Removed when
// the link at the path was removed, also when a new one then failed.
type Result struct {
	Entry
	Replaced bool
	Moved    string
	Removed  bool
	Err      error
}

// Change is what executing the entry changed at its path, if anything.
func (r Result) Change() (state.LinkChange, bool) {
	made := r.Err == nil && (r.Action == Create || r.Action == Relink || r.Action == InTheWay && r.Replaced)
	switch {
	case made:
		return state.LinkChange{Action: state.LinkMade, Path: Absolute(r.Path), Source: Absolute(r.Source), MovedTo: Absolute(r.Moved)}, true
	case r.Removed:
		return state.LinkChange{Action: state.LinkRemoved, Path: Absolute(r.Path)}, true
	}
	return state.LinkChange{}, false
}

// Failed says whether the path does not end up as the plan wanted.
func (r Result) Failed() bool {
	switch r.Action {
	case SourceMissing:
		return true
	case Create, InPlace, Relink, InTheWay, RemoveDead, RemoveStale:
		return r.Err != nil
	}
	return r.Err != nil
}

var errSourceMissing = errors.New("source missing")

// InTheWayOf lists the entries whose path holds something in the way.
func InTheWayOf(entries []Entry) []Entry {
	var found []Entry
	for _, e := range entries {
		if e.Action == InTheWay && Refused(e) == nil {
			found = append(found, e)
		}
	}
	return found
}

// Execute carries out a plan. What is in the way is replaced only when replace is set, which
// someone at a terminal decides.
func Execute(entries []Entry, replace bool) []Result {
	results := make([]Result, 0, len(entries))
	for _, e := range entries {
		e, ok := current(e)
		if !ok {
			continue
		}
		result := Result{Entry: e}
		if result.Err = Refused(e); result.Err != nil {
			results = append(results, result)
			continue
		}
		switch e.Action {
		case InPlace:
		case SourceMissing:
			result.Err = fmt.Errorf("%s: %w", e.Source, errSourceMissing)
		case Create:
			result.Err = link(e)
		case Relink:
			removeErr := os.Remove(e.Path)
			result.Removed = removeErr == nil
			result.Err = errors.Join(removeErr, link(e))
		case InTheWay:
			if !replace || e.changed {
				break
			}
			if !Exists(e.Source) {
				result.Err = fmt.Errorf("%s: %w", e.Source, errSourceMissing)
				break
			}
			result.Replaced = true
			result.Moved, result.Err = replaceWithLink(e)
		case RemoveDead, RemoveStale:
			result.Err = os.Remove(e.Path)
			result.Removed = result.Err == nil
		}
		results = append(results, result)
	}
	return results
}

// current is the entry for what its path holds now. The plan is older than the question a person
// answered, and an earlier entry may have replaced a folder above the path with a link, so a path
// that changed gets a new decision: in place when it is the source itself, a new link when
// nothing is there, and in the way, which no yes covers, for anything else. A removal of what
// is no longer there is dropped.
func current(e Entry) (Entry, bool) {
	if e.Action == InPlace || e.Action == SourceMissing || look(e.Path).same(e.seen) {
		return e, true
	}
	found := Found{Kind: Nothing}
	if info, err := os.Lstat(e.Path); err == nil {
		switch {
		case IsLink(info):
			found.Kind = OtherLink
			found.Target, _ = Target(e.Path)
		case info.IsDir():
			found.Kind = RealFolder
		default:
			found.Kind = RealFile
		}
	}
	switch {
	case e.Action == RemoveDead || e.Action == RemoveStale:
		return e, false
	case sameFile(e.Path, e.Source):
		e.Action = InPlace
	case found.Kind == Nothing:
		e.Action = Create
	default:
		e.Action, e.Found, e.changed = InTheWay, found, true
	}
	return e, true
}

// SetAside clears path of what was found there. A link is removed, never what it points to. A
// real file or folder moves to backup, or to backup with -2, -3 and so on added when that is
// taken, and SetAside returns where it went.
func SetAside(path string, found Found, backup string) (string, error) {
	switch found.Kind {
	case RealFile, RealFolder:
		moved := backup
		for n := 2; Exists(moved); n++ {
			moved = fmt.Sprintf("%s-%d", backup, n)
		}
		if err := os.MkdirAll(filepath.Dir(moved), 0o750); err != nil {
			return "", err
		}
		if err := os.Rename(path, moved); err != nil {
			return "", err
		}
		return moved, nil
	case Replaceable, OtherLink:
		return "", os.Remove(path)
	case Nothing:
	}
	return "", nil
}

// replaceWithLink makes the link beside what is in the way before setting that aside, so a link
// that cannot be made leaves what was there in place.
func replaceWithLink(e Entry) (string, error) {
	staged := filepath.Join(filepath.Dir(e.Path), fmt.Sprintf(".%s.aqt-rig-%d", filepath.Base(e.Path), time.Now().UnixNano()))
	if err := Make(staged, e.Source); err != nil {
		return "", err
	}
	moved, err := SetAside(e.Path, e.Found, e.Backup)
	if err != nil {
		return "", errors.Join(err, os.Remove(staged))
	}
	if err := os.Rename(staged, e.Path); err != nil {
		if moved != "" {
			err = errors.Join(err, os.Rename(moved, e.Path))
		}
		return "", errors.Join(err, os.Remove(staged))
	}
	return moved, nil
}

// Refused is why Execute makes no link for the entry: it is in the repo or holds it, or its source
// is a folder this system cannot link to. No yes changes that, so an entry in the way is refused
// too and never asked about. A dry run asks it too, so it says what apply would do.
func Refused(e Entry) error {
	if e.Action != Create && e.Action != Relink && e.Action != InTheWay {
		return nil
	}
	if InRepo(e.Path, e.repo) {
		return fmt.Errorf("%s: %w", e.Target, ErrInRepo)
	}
	if err := linkable(e.Source); err != nil {
		return fmt.Errorf("%s: %w", e.Target, err)
	}
	return nil
}

func link(e Entry) error {
	if !Exists(e.Source) {
		return fmt.Errorf("%s: %w", e.Source, errSourceMissing)
	}
	return Make(e.Path, e.Source)
}

// Made lists the links that are aqt-rig's after execution, for the state: the links it created
// or replaced, and the recorded ones still in place with their recorded source. A link found in
// place that aqt-rig did not make stays unrecorded, so a later run never removes it.
func Made(results []Result, recorded []state.Link) []state.Link {
	sources := map[string]string{}
	for _, link := range recorded {
		sources[filepath.Clean(link.Path)] = link.Source
	}
	var made []state.Link
	for _, r := range results {
		owned := false
		switch r.Action {
		case Create, Relink:
			owned = true
		case InTheWay:
			owned = r.Replaced
		case InPlace:
			source, ok := sources[r.Path]
			owned = ok && SamePath(located(source), located(r.Source))
		case SourceMissing, RemoveDead, RemoveStale:
		}
		if owned && !r.Failed() {
			made = append(made, state.Link{Path: r.Path, Source: r.Source})
		}
	}
	return made
}
