// Package links links files from the home folder into the repo and removes dead links.
// It plans first and executes the plan after, so a dry run prints the plan and writes nothing.
package links

import (
	"cmp"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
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
	// Relink replaces a link aqt-rig recorded, a dead link, or a link into the repo; of skill
	// links, only a recorded one that still points at its recorded source, or one that points at
	// the skill of its own name in the shared skills folder (see Want).
	Relink
	// InTheWay is anything else where a link should go: a link to somewhere else, a real file
	// or a real folder. It is replaced only when someone says so, and a real file or folder
	// moves aside to Backup.
	InTheWay
	// SourceMissing is a link whose source does not exist in the repo.
	SourceMissing
	// RemoveDead removes a dead link into the repo from a folder the config lists under clean.
	RemoveDead
	// RemoveStale removes a link aqt-rig made that the profile no longer asks for, and moves back
	// what it replaced.
	RemoveStale
	// Forget leaves what is at the path of a link aqt-rig made that the profile no longer asks
	// for, when that is no longer the link aqt-rig put there, and drops its record. The copy of
	// what the link replaced stays where it is.
	Forget
	// MoveBack moves back the real file or folder a link aqt-rig made had replaced, when the
	// profile no longer asks for the link and nothing is at its path, as after an update or a
	// move back that failed.
	MoveBack
)

// Want asks for a link at Path, shown to people as Target, to Source, a slash path in the repo.
// Backup is where a real file or folder in the way moves; empty means Path with .pre-aqt-rig added.
// From is the folder below which a link on the way to Path refuses it; empty means the home folder.
// A skill link has its agent's folder, whose own way the skills phase checks.
// Skills is, for a skill link, the canonical folder of shared skills. An unrecorded link there to
// <Skills>/<name> or <Skills>/<group>/<name>, where name is the link's own, is replaced without a
// question, since it pointed at this skill before the skill moved into, out of or between groups.
type Want struct {
	Target string
	Path   string
	Source string
	Backup string
	From   string
	Skills string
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
	// Restore is, for RemoveStale, the real file or folder the link replaced, which goes back.
	Restore string
	// seen is what Plan found at Path. Execute acts only while the path still holds it.
	seen seen
	// changed marks a path that holds something else than Plan found, which no yes covers.
	changed bool
	// skill marks an entry of a skill link (see Input).
	skill bool
	repo  string
	home  string
	// from is the folder below which a link on the way refuses the entry (see Want).
	from string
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
// for another file, or the link of the same text in another folder, is something else. A file
// made where one was removed may get its inode, so the time it was last changed counts too.
func (s seen) same(other seen) bool {
	if s.info == nil || other.info == nil {
		return s.info == nil && other.info == nil
	}
	return os.SameFile(s.info, other.info) && s.info.ModTime().Equal(other.info.ModTime()) && s.link == other.link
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
	// Skills plans skill links, which only their records make aqt-rig's: at a wanted path only a
	// recorded link that still points at its recorded source, or one to the skill of its own name
	// in Want.Skills, is replaced without a question, and a link found in place stays unrecorded.
	// A recorded one the plan no longer wants is checked for links on its way from the folder that
	// holds its agent's folder, as its want was.
	Skills bool
}

// OwnPaths are the paths of the recorded links that still point where aqt-rig made them point. The
// owner put any other link there, so a file does not take its place unasked.
func OwnPaths(records []state.Link) map[string]bool { return recordedPaths(records, true) }

// recordedPaths says which paths hold a link of a record, and of skill links only one that still
// points where aqt-rig made it point, since another tool may have put its own link there.
func recordedPaths(records []state.Link, skills bool) map[string]bool {
	paths := map[string]bool{}
	for _, link := range records {
		path := filepath.Clean(link.Path)
		paths[path] = !skills || StillMade(path, link)
	}
	return paths
}

// StillMade says whether the link at path still points where aqt-rig made it point.
func StillMade(path string, link state.Link) bool {
	target, ok := Target(path)
	return ok && SamePath(target, Located(link.Source))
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
			e.seen, e.repo, e.home, e.skill = look(e.Path), repo, in.Home, in.Skills
			e.from = cmp.Or(e.from, in.Home)
			entries = append(entries, e)
		}
	}
	for _, dir := range in.Clean {
		for _, path := range deadLinksInto(dir, repo) {
			if !wanted[path] {
				add(Entry{Action: RemoveDead, Target: Display(path, in.Home), Path: path})
			}
		}
	}
	for _, link := range in.Recorded {
		path := filepath.Clean(link.Path)
		if wanted[path] {
			continue
		}
		e := Entry{Action: released(path, link), Target: Display(path, in.Home), Path: path, Restore: link.MovedTo}
		if in.Skills {
			e.from = filepath.Dir(filepath.Dir(path))
		}
		add(e)
	}
	recorded := recordedPaths(in.Recorded, in.Skills)
	for _, want := range in.Want {
		e := Entry{Target: want.Target, Path: filepath.Clean(want.Path), Source: filepath.Join(repo, filepath.FromSlash(want.Source)), Backup: want.Backup, from: want.From}
		if e.Backup == "" {
			e.Backup = e.Path + ".pre-aqt-rig"
		}
		e.Action, e.Found = decide(want, e.Source, repo, recorded)
		if in.Skills && e.Action == Relink && !recorded[e.Path] && !movedSkill(want, e.Found.Target) {
			e.Action, e.Found.Kind = InTheWay, OtherLink
		}
		add(e)
	}
	return entries
}

// movedSkill says whether target is where the skill of want's name was in the shared skills folder:
// directly in it or in a group.
func movedSkill(want Want, target string) bool {
	if want.Skills == "" {
		return false
	}
	rel, err := filepath.Rel(want.Skills, target)
	if err != nil || !filepath.IsLocal(rel) {
		return false
	}
	depth := len(strings.Split(rel, string(filepath.Separator)))
	return depth <= 2 && SamePath(filepath.Base(rel), filepath.Base(want.Path))
}

// released is what happens to a link aqt-rig made that the profile no longer asks for.
func released(path string, link state.Link) Action {
	_, err := os.Lstat(path)
	switch {
	case StillMade(path, link):
		return RemoveStale
	case Missing(err) && link.MovedTo != "":
		return MoveBack
	}
	return Forget
}

// Looked is e with what its path holds now, which Unchanged compares with later.
func (e Entry) Looked() Entry {
	e.seen = look(e.Path)
	return e
}

// Unchanged says whether the path still holds what it held when e was looked at: the same entry,
// changed at the same time.
func (e Entry) Unchanged() bool {
	return look(e.Path).same(e.seen)
}

// AskedAs is e compared at Execute with what the path held when asked was planned, so a yes to
// the question about asked covers e only while the path holds what that question named.
func (e Entry) AskedAs(asked Entry) Entry {
	e.seen = asked.seen
	return e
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

// Display is a path as people read it: ~/.claude/skills/alpha.
func Display(path, home string) string {
	if rel, err := filepath.Rel(home, path); err == nil && filepath.IsLocal(rel) {
		return "~/" + filepath.ToSlash(rel)
	}
	return path
}

// Result is an entry after execution. Replaced is set when someone agreed to replace what was
// in the way, Moved to where a real file or folder that was in the way went, and Removed when
// the link at the path was removed or replaced, also when giving back its copy then failed. Restored says a removed
// link's Restore moved back, and CopyGone that it was no longer there to move back. Cleanup is
// the failure to remove the old link a relink moved aside, after the new link took its place.
type Result struct {
	Entry
	Replaced bool
	Moved    string
	Removed  bool
	Restored bool
	CopyGone bool
	Err      error
	Cleanup  error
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
	case Create, InPlace, Relink, InTheWay, RemoveDead, RemoveStale, Forget, MoveBack:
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
		results = append(results, execute(result, replace))
	}
	return results
}

func execute(result Result, replace bool) Result {
	e := result.Entry
	switch e.Action {
	case InPlace:
	case SourceMissing:
		result.Err = fmt.Errorf("%s: %w", e.Source, errSourceMissing)
	case Create:
		result.Err = link(e)
	case Relink:
		result.Cleanup, result.Err = relink(e)
		result.Removed = result.Err == nil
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
	case RemoveDead:
		result.Err = os.Remove(e.Path)
		result.Removed = result.Err == nil
	case RemoveStale, MoveBack, Forget:
		return putBack(result)
	}
	return result
}

// putBack removes a stale link, and gives back the copy of a released link (see GiveBack). Nothing
// changes when the copy may not move back. A released link without a copy whose path cannot be
// looked at fails, so its record stays.
func putBack(result Result) Result {
	e := result.Entry
	if e.Action == RemoveStale {
		if result.Err = reach(e.Path, e.from, e.home, e.repo); result.Err == nil && e.Restore != "" {
			result.Err = movesBack(e.Restore, e.Path, e.from, e.repo)
		}
		if result.Err != nil {
			return result
		}
		result.Err = os.Remove(e.Path)
		if result.Removed = result.Err == nil; !result.Removed {
			return result
		}
	}
	if e.Restore == "" {
		if _, err := os.Lstat(e.Path); err != nil && !Missing(err) {
			result.Err = fmt.Errorf("%s: %w", e.Target, err)
		}
		return result
	}
	result.Restored, result.CopyGone, result.Err = giveBack(e.Restore, e.Path, e.home, e.from, e.repo)
	return result
}

// current is the entry for what its path and its source hold now. A source that went missing
// since the plan, as a step before the link may cause, removes nothing. The plan is older than
// the question a person answered, and an earlier entry may have replaced a folder above the path
// with a link, so a path that changed gets a new decision: in place when it is the source itself,
// a new link when nothing is there, and in the way, which no yes covers, for anything else. A
// released link that changed is no longer aqt-rig's to remove, and only its copy is given back.
// A dead link that is no longer there is dropped.
func current(e Entry) (Entry, bool) {
	if e.makesLink() && !Exists(e.Source) {
		e.Action = SourceMissing
	}
	if e.settled() || look(e.Path).same(e.seen) {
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
	case e.Action == RemoveDead:
		return e, false
	case e.Action == RemoveStale:
		e.Action = Forget
	case sameFile(e.Path, e.Source):
		e.Action = InPlace
	case found.Kind == Nothing:
		e.Action = Create
	default:
		e.Action, e.Found, e.changed = InTheWay, found, true
	}
	return e, true
}

// settled says the entry does not depend on what its path holds now.
func (e Entry) settled() bool {
	return e.Action == InPlace || e.Action == SourceMissing || e.Action == Forget || e.Action == MoveBack
}

func (e Entry) makesLink() bool {
	return e.Action == Create || e.Action == Relink
}

// SetAside clears path of what was found there. A link is removed, never what it points to. A
// real file or folder moves to backup, or to backup with -2, -3 and so on added when that is
// taken, and SetAside returns where it went.
func SetAside(path string, found Found, backup string) (string, error) {
	switch found.Kind {
	case RealFile, RealFolder:
		moved := FreeBackup(backup)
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

// FreeBackup is where SetAside moves a real file or folder: backup, or backup with -2, -3 and so
// on added when that is taken.
func FreeBackup(backup string) string {
	moved := backup
	for n := 2; Exists(moved); n++ {
		moved = fmt.Sprintf("%s-%d", backup, n)
	}
	return moved
}

// replaceWithLink makes the link beside what is in the way before setting that aside, so a link
// that cannot be made leaves what was there in place.
func replaceWithLink(e Entry) (string, error) {
	staged := stagedBeside(e.Path, "new")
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

// relink makes the new link beside the old one and moves the old one aside before renaming the new
// one into place, so a link that cannot be made or moved there leaves the old link as it was. Once
// the new link is in place, failing to remove the old one is cleanup, not err.
func relink(e Entry) (cleanup, err error) {
	if !Exists(e.Source) {
		return nil, fmt.Errorf("%s: %w", e.Source, errSourceMissing)
	}
	staged, aside := stagedBeside(e.Path, "new"), stagedBeside(e.Path, "old")
	if err := Make(staged, e.Source); err != nil {
		return nil, err
	}
	if err := os.Rename(e.Path, aside); err != nil {
		return nil, errors.Join(err, os.Remove(staged))
	}
	if err := os.Rename(staged, e.Path); err != nil {
		return nil, errors.Join(err, os.Rename(aside, e.Path), os.Remove(staged))
	}
	return removeAside(aside), nil
}

func stagedBeside(path, what string) string {
	return filepath.Join(filepath.Dir(path), fmt.Sprintf(".%s.aqt-rig-%s-%d", filepath.Base(path), what, time.Now().UnixNano()))
}

// Refused is why Execute makes no link, or removes no dead one, for the entry: it is in the repo
// or holds it, a folder on its way is a link, or its source is a folder this system cannot link
// to. No yes changes that, so an entry in the way is refused too and never asked about. A dry run
// asks it too, so it says what apply would do.
func Refused(e Entry) error {
	if e.Action != Create && e.Action != Relink && e.Action != InTheWay && e.Action != RemoveDead {
		return nil
	}
	if err := reach(e.Path, e.from, cmp.Or(e.home, e.from), e.repo); err != nil {
		return fmt.Errorf("%s: %w", e.Target, err)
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

// ownedInPlace says whether the link found in place is aqt-rig's: any link, and of skill links only
// one whose record says aqt-rig made it point there.
func (r Result) ownedInPlace(before map[string]state.Link) bool {
	if r.skill {
		link, recorded := before[r.Path]
		return recorded && StillMade(r.Path, link)
	}
	_, isLink := Target(r.Path)
	return isLink
}

// Made lists the links that are aqt-rig's after execution, for the state: the links it created
// or replaced, with where a real file or folder it replaced went, and the links in place that
// point at their source. A link into this repo found in place is aqt-rig's too, with nothing to
// give back, so removing its line removes it; a skill link found in place is aqt-rig's only while
// its record says aqt-rig made it point there. A path that failed, or that something else is still in the way of, keeps its
// record exactly as it was.
func Made(results []Result, recorded []state.Link) []state.Link {
	before := map[string]state.Link{}
	for _, link := range recorded {
		before[filepath.Clean(link.Path)] = link
	}
	var made []state.Link
	for _, r := range results {
		if link, ok := before[r.Path]; ok && (r.Failed() || r.Action == InTheWay && !r.Replaced) {
			made = append(made, link)
			continue
		}
		owned, movedTo := false, before[r.Path].MovedTo
		switch r.Action {
		case Create, Relink:
			owned = true
		case InTheWay:
			owned = r.Replaced
			movedTo = cmp.Or(movedTo, r.Moved)
		case InPlace:
			owned = r.ownedInPlace(before)
		case SourceMissing, RemoveDead, RemoveStale, Forget, MoveBack:
		}
		if owned && !r.Failed() {
			made = append(made, state.Link{Path: r.Path, Source: r.Source, MovedTo: movedTo})
		}
	}
	return made
}
