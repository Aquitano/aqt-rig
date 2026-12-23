package generated

import (
	"slices"
	"strings"

	"github.com/aymanbagabas/go-udiff"

	"github.com/Aquitano/aqt-rig/internal/doc"
	"github.com/Aquitano/aqt-rig/internal/engine"
	"github.com/Aquitano/aqt-rig/internal/links"
)

// Difference is how a generated file compares to what its parts want.
type Difference int

const (
	Same Difference = iota
	Differs
	NotGenerated
	WaitsForValues
	CannotRender
	CannotRead
	// Obstructed is a link to somewhere else, or a folder, in the way at the target.
	Obstructed
)

// Comparison is one file's difference. A text file has a Diff, which is empty when the file holds
// a sensitive value; a file written key by key has Leaves.
type Comparison struct {
	File
	Difference Difference
	Diff       string
	Hidden     bool
	Leaves     []Leaf
	Missing    []string
	// Found is what is in the way, for Obstructed.
	Found links.Found
	Err   error
}

// Leaf is an address of a file that apply would write, give back or keep: a leaf of a file
// written key by key, or the content of a text file, whose path is empty.
type Leaf struct {
	// Path is an Address's, without keys that may be secret.
	Path doc.Path
	// Want is what the parts want and Holds what the file holds, each nil for nothing. Hidden
	// says that either may be sensitive, so neither may be shown.
	Want, Holds *doc.Value
	Hidden      bool
	// Outcome is what apply does there. A value given back is never shown: it is a value of the
	// records, and Why says why the plan no longer declares it.
	Outcome engine.Outcome
	// Reset says apply puts the declared value back over an app's change.
	Reset   bool
	Blocked bool
	Why     Why
	// Recorded says aqt-rig holds a record for the leaf.
	Recorded bool
}

// Compare shows how each live file differs from what its parts want now, and what apply would
// give back. A file no part of which holds here and that has no records is no difference. It
// writes nothing.
func Compare(env Env, files []File, hidden []string) []Comparison {
	comparisons := make([]Comparison, 0, len(files))
	for _, file := range files {
		comparisons = append(comparisons, compare(env, file, hidden))
	}
	return comparisons
}

func compare(env Env, file File, hidden []string) Comparison {
	c := Comparison{File: file}
	d := decideFile(env, file, false)
	switch d.State {
	case InTheWay:
		c.Difference, c.Found, c.Missing = Obstructed, d.Found, d.Missing
		return c
	case NeedsValues:
		c.Difference, c.Missing = WaitsForValues, d.Missing
		return c
	case BrokenLive, Unreadable:
		c.Difference, c.Err = CannotRead, d.Err
		return c
	case BrokenRendering:
		c.Difference, c.Err = CannotRender, d.Err
		return c
	case Created, InStep, Updated, GaveBack, AppEdited, KeptLeaves, Waiting, Overwritten, Raced, NotApplied:
	}
	if !d.hasLive && !d.rendering.None && writes(d.decisions) {
		c.Difference = NotGenerated
		return c
	}
	c.Leaves = d.leaves(hidden)
	if len(c.Leaves) == 0 {
		return c
	}
	c.Difference = Differs
	if _, keyWise := file.Format.KeyWise(); keyWise || !slices.ContainsFunc(c.Leaves, func(l Leaf) bool { return l.Outcome != engine.GaveBack }) {
		return c
	}
	// A text file shows a diff of its content. The live file may hold an old value that no
	// current value matches, so a file that uses a sensitive value, or whose records are marked,
	// hides the whole diff too.
	c.Leaves = nil
	path, found, _ := inspect(env, file)
	content, _, err := readLive(env, path, found)
	content = normalizeNewlines(content)
	if err != nil || holdsAny(hidden, content, d.rendering.Text) || d.hides() {
		c.Hidden = true
		return c
	}
	c.Diff = udiff.Unified("current", "new", content, d.rendering.Text)
	return c
}

// leaves are the addresses apply would write, give back or keep.
func (d *decided) leaves(hidden []string) []Leaf {
	var out []Leaf
	for _, x := range d.decisions {
		switch x.Outcome {
		case engine.Wrote, engine.GaveBack, engine.InTheWay, engine.ChangedOutside, engine.Conflict:
		case engine.FoundAsDeclared, engine.Settled, engine.Released, engine.ChangedSince, engine.Failed, engine.Raced:
			continue
		}
		m := d.meta[x.Key]
		l := Leaf{Path: m.shown, Outcome: x.Outcome, Reset: x.Reset, Blocked: x.Blocked, Why: m.why, Recorded: x.Record != nil, Hidden: d.marked}
		if want, ok := x.Want.Declared(); ok {
			l.Want = want
			if d.tree != nil {
				l.Holds = doc.Lookup(d.tree, m.path)
			}
			l.Hidden = l.Hidden || d.fromSecret(m.path) || holdsAny(hidden, append(texts(l.Want), texts(l.Holds)...)...)
		}
		if l.Hidden && slices.ContainsFunc(out, func(seen Leaf) bool {
			return seen.Hidden && slices.Equal(seen.Path, l.Path) && seen.Outcome == l.Outcome && seen.Why == l.Why
		}) {
			continue
		}
		out = append(out, l)
	}
	return out
}

// texts lists the decoded text in a value at any depth, every key included, since JSON text
// escapes a newline or a quote that a hidden value holds.
func texts(v *doc.Value) []string {
	if v == nil {
		return nil
	}
	out := []string{v.Text}
	// diff prints a leaf as JSON, so a hidden value may also match that text as a whole.
	if printed, err := v.MarshalJSON(); err == nil {
		out = append(out, string(printed))
	}
	for _, item := range v.Items {
		out = append(out, texts(item)...)
	}
	for _, m := range v.Members {
		out = append(append(out, m.Key), texts(m.Value)...)
	}
	return out
}

// holdsAny says whether any of the texts contains one of the hidden values.
func holdsAny(hidden []string, texts ...string) bool {
	return slices.ContainsFunc(hidden, func(value string) bool {
		return slices.ContainsFunc(texts, func(text string) bool { return strings.Contains(text, value) })
	})
}
