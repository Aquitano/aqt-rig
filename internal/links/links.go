// Package links links files from the home folder into the repo and removes dead links.
// It plans first and executes the plan after, so a dry run prints the plan and writes nothing.
package links

import (
	"bytes"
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
	// KeepCopy keeps a copy aqt-rig made, where Windows refused a file link, in step with its
	// source, as Change says.
	KeepCopy
	// RemoveCopy removes a copy the profile no longer asks for, unless it changed since aqt-rig
	// wrote it.
	RemoveCopy
)

// CopyChange is how a copy, its source and the source as last copied (the base) differ, and so
// what keeping the copy in step does.
type CopyChange int

const (
	// CopyInStep: the copy equals its source.
	CopyInStep CopyChange = iota
	// FromRepo: the source changed and the copy did not, so the source is copied again.
	FromRepo
	// ToRepo: the copy changed and the source did not, so the copy is written into the repo, as
	// an edit through a link would be.
	ToRepo
	// BothChanged: both changed, or there is no base to tell which did. Both are kept.
	BothChanged
)

func decideCopy(copied, source, base []byte, hasCopy, hasBase bool) CopyChange {
	switch {
	case !hasCopy:
		return FromRepo
	case bytes.Equal(copied, source):
		return CopyInStep
	case hasBase && bytes.Equal(copied, base):
		return FromRepo
	case hasBase && bytes.Equal(source, base):
		return ToRepo
	}
	return BothChanged
}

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
	// Change is, for KeepCopy, what Plan expects keeping the copy in step to do. Execute decides
	// again from what the files hold then.
	Change CopyChange
	// seen is what Plan found at Path. Execute acts only while the path still holds it.
	seen seen
	// changed marks a path that holds something else than Plan found, which no yes covers.
	changed bool
	repo    string
	store   state.Store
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
	if recorded[filepath.Clean(path)] || errors.Is(statErr, fs.ErrNotExist) || Within(target, Canonical(repo)) {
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
	// Store holds the bases of copies.
	Store state.Store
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
			e.seen, e.repo, e.store = look(e.Path), repo, in.Store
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
	copies := recordedCopies(in.Recorded)
	for _, e := range stale(in, wanted, copies) {
		add(e)
	}
	recorded := recordedPaths(in.Recorded)
	for _, want := range in.Want {
		e := Entry{Target: want.Target, Path: filepath.Clean(want.Path), Source: filepath.Join(repo, filepath.FromSlash(want.Source)), Backup: want.Backup, store: in.Store}
		if e.Backup == "" {
			e.Backup = e.Path + ".pre-aqt-rig"
		}
		e.Action, e.Found = decide(want, e.Source, repo, recorded)
		if source, ok := copies[e.Path]; ok && e.Action == InTheWay && SamePath(source, e.Source) {
			e.Action, e.Found = KeepCopy, Found{}
			if f, err := readCopy(e); err == nil {
				e.Change = f.change()
			}
		}
		add(e)
	}
	return entries
}

// recordedCopies maps the path of each recorded copy that is still a real file to its source.
func recordedCopies(recorded []state.Link) map[string]string {
	copies := map[string]string{}
	for _, link := range recorded {
		if link.Copy && isRealFile(link.Path) {
			copies[filepath.Clean(link.Path)] = link.Source
		}
	}
	return copies
}

// stale plans the removal of the links and copies aqt-rig made that the profile no longer asks
// for. A recorded link that points elsewhere now is not aqt-rig's any more.
func stale(in Input, wanted map[string]bool, copies map[string]string) []Entry {
	var entries []Entry
	for _, link := range in.Recorded {
		path := filepath.Clean(link.Path)
		e := Entry{Target: display(path, in.Home), Path: path}
		_, isCopy := copies[path]
		switch target, ok := Target(path); {
		case wanted[path]:
			continue
		case isCopy:
			e.Action = RemoveCopy
		case ok && SamePath(target, link.Source):
			e.Action = RemoveStale
		default:
			continue
		}
		entries = append(entries, e)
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
		if _, err := os.Stat(path); isLink && err != nil && Within(target, repo) {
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
// in the way, and Moved to where a real file or folder that was in the way went.
// Copied is set when Windows refused the link and a copy took its place, and Kept when a copy
// the profile no longer asks for stays, since it changed.
type Result struct {
	Entry
	Replaced bool
	Moved    string
	Copied   bool
	Kept     bool
	Err      error
}

// Failed says whether the path does not end up as the plan wanted.
func (r Result) Failed() bool {
	switch r.Action {
	case SourceMissing:
		return true
	case Create, InPlace, Relink, InTheWay, RemoveDead, RemoveStale, KeepCopy, RemoveCopy:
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
		if e, ok := current(e); ok {
			results = append(results, execute(e, replace))
		}
	}
	return results
}

func execute(e Entry, replace bool) Result {
	result := Result{Entry: e}
	if result.Err = Refused(e); result.Err != nil {
		return result
	}
	switch e.Action {
	case InPlace:
	case SourceMissing:
		result.Err = fmt.Errorf("%s: %w", e.Source, errSourceMissing)
	case Create:
		result.Copied, result.Err = place(e, e.Path)
	case Relink:
		if result.Err = os.Remove(e.Path); result.Err == nil {
			result.Copied, result.Err = place(e, e.Path)
		}
	case InTheWay:
		if !replace || e.changed {
			break
		}
		if !Exists(e.Source) {
			result.Err = fmt.Errorf("%s: %w", e.Source, errSourceMissing)
			break
		}
		result.Replaced = true
		result.Moved, result.Copied, result.Err = replaceWithLink(e)
	case RemoveDead, RemoveStale:
		result.Err = os.Remove(e.Path)
	case KeepCopy:
		result.Change, result.Err = keepCopy(e)
	case RemoveCopy:
		result.Kept, result.Err = removeCopy(e)
	}
	return result
}

// current is the entry for what its path holds now. The plan is older than the question a person
// answered, and an earlier entry may have replaced a folder above the path with a link, so a path
// that changed gets a new decision: in place when it is the source itself, a new link when
// nothing is there, and in the way, which no yes covers, for anything else. A removal of what
// is no longer there is dropped. A copy is decided from what the files hold when it runs, since
// an editor that saves by rename makes it a new file.
func current(e Entry) (Entry, bool) {
	switch e.Action {
	case InPlace, SourceMissing, KeepCopy, RemoveCopy:
		return e, true
	case Create, Relink, InTheWay, RemoveDead, RemoveStale:
	}
	if look(e.Path).same(e.seen) {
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
func replaceWithLink(e Entry) (moved string, copied bool, err error) {
	staged := filepath.Join(filepath.Dir(e.Path), fmt.Sprintf(".%s.aqt-rig-%d", filepath.Base(e.Path), time.Now().UnixNano()))
	if copied, err = place(e, staged); err != nil {
		return "", false, err
	}
	moved, err = SetAside(e.Path, e.Found, e.Backup)
	if err != nil {
		return "", false, errors.Join(err, os.Remove(staged))
	}
	if err := os.Rename(staged, e.Path); err != nil {
		if moved != "" {
			err = errors.Join(err, os.Rename(moved, e.Path))
		}
		return "", false, errors.Join(err, os.Remove(staged))
	}
	return moved, copied, nil
}

// Refused is why Execute makes no link for the entry: it is in the repo or holds it. No yes
// changes that, so an entry in the way is refused too and never asked about. A dry run asks it
// too, so it says what apply would do.
func Refused(e Entry) error {
	if (e.Action == Create || e.Action == Relink || e.Action == InTheWay) && InRepo(e.Path, e.repo) {
		return fmt.Errorf("%s: %w", e.Target, ErrInRepo)
	}
	return nil
}

// place makes the entry's link at path, or, where Windows refuses a file link, a copy of the
// source with the source remembered as its base.
func place(e Entry, path string) (copied bool, err error) {
	if !Exists(e.Source) {
		return false, fmt.Errorf("%s: %w", e.Source, errSourceMissing)
	}
	if err := Make(path, e.Source); !errors.Is(err, errNoFileLinks) {
		return false, err
	}
	data, err := os.ReadFile(e.Source)
	if err != nil {
		return false, err
	}
	if err := state.ReplaceFile(path, data); err != nil {
		return false, err
	}
	return true, e.store.SetCopyBase(e.Path, data)
}

// copyFiles are a copy, its source and its base as they are now.
type copyFiles struct {
	copied, source, base []byte
	hasCopy, hasBase     bool
}

func readCopy(e Entry) (copyFiles, error) {
	var f copyFiles
	var err error
	if f.source, err = os.ReadFile(e.Source); err != nil {
		return f, err
	}
	f.copied, err = os.ReadFile(e.Path)
	switch {
	case errors.Is(err, fs.ErrNotExist):
	case err != nil:
		return f, err
	default:
		f.hasCopy = true
	}
	f.base, f.hasBase, err = e.store.CopyBase(e.Path)
	return f, err
}

func (f copyFiles) change() CopyChange {
	return decideCopy(f.copied, f.source, f.base, f.hasCopy, f.hasBase)
}

// keepCopy does what the files as they are now ask for. The base is written last: a run cut off
// before it leaves the copy equal to its source, which the next run finds in step.
func keepCopy(e Entry) (CopyChange, error) {
	f, err := readCopy(e)
	if err != nil {
		return BothChanged, err
	}
	change := f.change()
	base := f.source
	switch change {
	case FromRepo:
		err = state.ReplaceFile(e.Path, f.source)
	case ToRepo:
		base = f.copied
		err = state.ReplaceFile(e.Source, f.copied)
	case CopyInStep:
	case BothChanged:
		return change, nil
	}
	if err != nil {
		return change, err
	}
	if f.hasBase && bytes.Equal(f.base, base) {
		return change, nil
	}
	return change, e.store.SetCopyBase(e.Path, base)
}

// removeCopy removes a copy that still holds its base and forgets the base. A copy that changed
// since aqt-rig wrote it stays, as the owner's file, and so does a path a folder link now leads
// into the repo, where the file is the repo's own.
func removeCopy(e Entry) (kept bool, err error) {
	if InRepo(e.Path, e.repo) {
		return true, e.store.RemoveCopyBase(e.Path)
	}
	copied, err := os.ReadFile(e.Path)
	if errors.Is(err, fs.ErrNotExist) {
		return false, e.store.RemoveCopyBase(e.Path)
	}
	if err != nil {
		return false, err
	}
	base, hasBase, err := e.store.CopyBase(e.Path)
	if err != nil {
		return false, err
	}
	if kept = !hasBase || !bytes.Equal(copied, base); !kept {
		if err := os.Remove(e.Path); err != nil {
			return false, err
		}
	}
	return kept, e.store.RemoveCopyBase(e.Path)
}

func isRealFile(path string) bool {
	info, err := os.Lstat(path)
	return err == nil && info.Mode().IsRegular()
}

// Made lists the links that are aqt-rig's after execution, for the state: the links it created
// or replaced, and the recorded ones still in place with their recorded source. A link found in
// place that aqt-rig did not make stays unrecorded, so a later run never removes it.
func Made(results []Result, recorded []state.Link) []state.Link {
	byPath := map[string]state.Link{}
	for _, link := range recorded {
		byPath[filepath.Clean(link.Path)] = link
	}
	var made []state.Link
	for _, r := range results {
		before, wasRecorded := byPath[r.Path]
		if link, ok := owned(r, before, wasRecorded); ok {
			made = append(made, link)
		}
	}
	return made
}

// owned is the record of a result that is aqt-rig's after execution. A copy stays recorded when
// keeping it in step fails, so the next run tries again.
func owned(r Result, before state.Link, wasRecorded bool) (state.Link, bool) {
	link := state.Link{Path: r.Path, Source: r.Source, Copy: r.Copied}
	switch r.Action {
	case Create, Relink:
		return link, !r.Failed()
	case InTheWay:
		return link, r.Replaced && !r.Failed()
	case InPlace:
		return link, wasRecorded && SamePath(before.Source, r.Source)
	case KeepCopy:
		link.Copy = true
		return link, true
	case SourceMissing:
		// A copy stays recorded with its old source while the wanted source is gone: it is
		// aqt-rig's again when that source comes back, and in the way of a new source the profile
		// gave its path. A link that points at nothing heals as a dead link instead.
		return before, wasRecorded && before.Copy && isRealFile(r.Path)
	case RemoveDead, RemoveStale, RemoveCopy:
	}
	return link, false
}
