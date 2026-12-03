package generated

import (
	"slices"
	"strings"

	"github.com/aymanbagabas/go-udiff"

	"github.com/Aquitano/aqt-rig/internal/links"
	"github.com/Aquitano/aqt-rig/internal/template"
)

// Difference is how a generated file compares to its template.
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

// Comparison is one file's difference. Diff is empty when the file holds a sensitive value.
type Comparison struct {
	File
	Difference Difference
	Diff       string
	Hidden     bool
	Missing    []string
	// Found is what is in the way, for Obstructed.
	Found links.Found
	Err   error
}

// Compare shows how each live file differs from its template now. It writes nothing.
func Compare(env Env, files []File, hidden []string) []Comparison {
	comparisons := make([]Comparison, 0, len(files))
	for _, file := range files {
		comparisons = append(comparisons, compare(env, file, hidden))
	}
	return comparisons
}

func compare(env Env, file File, hidden []string) Comparison {
	c := Comparison{File: file}
	text, err := template.ReadFile(file.Template)
	if err != nil {
		c.Difference, c.Err = CannotRender, err
		return c
	}
	rendered, missing, err := template.Render(text, env.Variables, env.Unavailable)
	if err != nil {
		c.Difference, c.Err = CannotRender, err
		return c
	}
	path, found, blocked := inspect(env, file)
	switch {
	case blocked:
		c.Difference, c.Found, c.Missing = Obstructed, found, missing
		return c
	case len(missing) > 0:
		c.Difference, c.Missing = WaitsForValues, missing
		return c
	}
	live, hasLive, err := readLive(env, path, found)
	switch {
	case err != nil:
		c.Difference, c.Err = CannotRead, err
		return c
	case !hasLive:
		c.Difference = NotGenerated
		return c
	case sameContent(strings.HasSuffix(file.Target, ".json"), live, rendered):
		return c
	}
	c.Difference = Differs
	// The live file may hold an old value that no current value matches, so a template that
	// uses a sensitive value, now or in the rendering the base keeps, hides the whole diff too.
	if holdsAny(hidden, live, rendered) || usesSecret(env, text) || env.Store.BaseHeldSecret(file.Name) {
		c.Hidden = true
		return c
	}
	c.Diff = udiff.Unified("current", "new", live, rendered)
	return c
}

func usesSecret(env Env, text string) bool {
	return slices.ContainsFunc(template.Names(text), func(name string) bool {
		return slices.Contains(env.Secrets, name)
	})
}

// holdsAny says whether any of the texts contains one of the hidden values.
func holdsAny(hidden []string, texts ...string) bool {
	return slices.ContainsFunc(hidden, func(value string) bool {
		return slices.ContainsFunc(texts, func(text string) bool { return strings.Contains(text, value) })
	})
}

func sameContent(isJSON bool, a, b string) bool {
	if !isJSON {
		return a == b
	}
	va, errA := parseJSON(a)
	vb, errB := parseJSON(b)
	if errA != nil || errB != nil {
		return a == b
	}
	return equal(va, vb)
}
