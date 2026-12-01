// Package links links files from the home folder into the repo and removes dead links.
// It plans first and executes the plan after, so a dry run prints the plan and writes nothing.
package links

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/Aquitano/aqt-rig/internal/state"
)

// Action is what apply does, or would do, at one path in the home folder.
type Action int

const (
	// Create makes a link where nothing is.
	Create Action = iota
	// InPlace is a link that already points at its source.
	InPlace
	// Relink replaces a link that points elsewhere or nowhere.
	Relink
	// InTheWay is a real file or folder where a link should go. It is replaced only when
	// someone at a terminal says so.
	InTheWay
	// SourceMissing is a link whose source does not exist in the repo.
	SourceMissing
	// RemoveDead removes a dead link into the repo from a folder the config lists under clean.
	RemoveDead
	// RemoveStale removes a link aqt-rig made that the profile no longer asks for.
	RemoveStale
)

// Want asks for a link at Path, shown to people as Target, to Source, a slash path in the repo.
type Want struct {
	Target string
	Path   string
	Source string
	// Pending means an earlier phase of the same run writes the source.
	Pending bool
	// Moved means an earlier phase of the same run moves the real file at Path away.
	Moved bool
}

type Entry struct {
	Action Action
	// Target is the path as people read it: ~/.gitconfig.
	Target string
	Path   string
	// Source is absolute. Removals have none.
	Source string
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
		if target, ok := Target(path); ok && !wanted[path] && SamePath(target, link.Source) {
			add(Entry{Action: RemoveStale, Target: display(path, in.Home), Path: path})
		}
	}
	for _, want := range in.Want {
		source := filepath.Join(repo, filepath.FromSlash(want.Source))
		add(Entry{Action: decide(want, source), Target: want.Target, Path: filepath.Clean(want.Path), Source: source})
	}
	return entries
}

func decide(want Want, source string) Action {
	if !want.Pending && !Exists(source) {
		return SourceMissing
	}
	info, err := os.Lstat(want.Path)
	if err != nil {
		return Create
	}
	if IsLink(info) {
		if target, _ := Target(want.Path); SamePath(target, source) || sameFile(want.Path, source) {
			return InPlace
		}
		return Relink
	}
	// A real path that is the source itself, because a folder above it links into the repo.
	// Replacing it would delete the source.
	if sameFile(want.Path, source) {
		return InPlace
	}
	if want.Moved {
		return Create
	}
	return InTheWay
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

// Result is an entry after execution. Replaced is set when someone agreed to replace a
// real file that was in the way.
type Result struct {
	Entry
	Replaced bool
	Err      error
}

// Failed says whether the path does not end up as the plan wanted.
func (r Result) Failed() bool {
	switch r.Action {
	case SourceMissing:
		return true
	case InTheWay:
		return !r.Replaced || r.Err != nil
	case Create, InPlace, Relink, RemoveDead, RemoveStale:
		return r.Err != nil
	}
	return r.Err != nil
}

// Confirm asks whether to replace a real file that is in the way. It is nil without a terminal.
type Confirm func(Entry) (bool, error)

var errSourceMissing = errors.New("source missing")

// Execute carries out a plan.
func Execute(entries []Entry, confirm Confirm) []Result {
	results := make([]Result, 0, len(entries))
	for _, e := range entries {
		result := Result{Entry: e}
		switch e.Action {
		case InPlace:
		case SourceMissing:
			result.Err = fmt.Errorf("%s: %w", e.Source, errSourceMissing)
		case Create:
			result.Err = link(e)
		case Relink:
			result.Err = errors.Join(os.Remove(e.Path), link(e))
		case InTheWay:
			if confirm == nil {
				break
			}
			ok, err := confirm(e)
			if err != nil || !ok {
				result.Err = err
				break
			}
			result.Replaced = true
			result.Err = errors.Join(os.RemoveAll(e.Path), link(e))
		case RemoveDead, RemoveStale:
			result.Err = os.Remove(e.Path)
		}
		results = append(results, result)
	}
	return results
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
			owned = ok && SamePath(source, r.Source)
		case SourceMissing, RemoveDead, RemoveStale:
		}
		if owned && !r.Failed() {
			made = append(made, state.Link{Path: r.Path, Source: r.Source})
		}
	}
	return made
}
