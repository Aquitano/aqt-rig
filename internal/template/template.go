// Package template renders the config repo's templates: {{ name }} or {{ name|default }},
// and whole-line {{ if os == "mac" }} / {{ elif os == "linux" }} / {{ else }} / {{ end }} blocks.
package template

import (
	"errors"
	"fmt"
	"os"
	"regexp"
	"slices"
	"strings"
)

var (
	condition = regexp.MustCompile(`\A\s*\{\{\s*(if|elif)\s+os\s*==\s*"([^"]*)"\s*\}\}\s*\z`)
	elseLine  = regexp.MustCompile(`\A\s*\{\{\s*else\s*\}\}\s*\z`)
	endLine   = regexp.MustCompile(`\A\s*\{\{\s*end\s*\}\}\s*\z`)
	variable  = regexp.MustCompile(`\{\{\s*(\w+)\s*(?:\|([^}]*))?\}\}`)
)

// ErrSyntax is an if block that is not closed, or an elif, else or end without an if.
var ErrSyntax = errors.New("template syntax")

// frame is one open if block.
type frame struct {
	active  bool
	matched bool
}

// Render returns the output and the required variables it lacks, in order of first use.
// A variable without a value and without a default stays in the output as written. Unavailable
// names have a value that cannot be read here, so they count as lacking even with a default.
func Render(text string, variables map[string]string, unavailable []string) (string, []string, error) {
	r := renderer{variables: variables, unavailable: unavailable}
	var out strings.Builder
	for i, line := range lines(text) {
		directive, err := r.directive(line, i+1)
		if err != nil {
			return "", nil, err
		}
		if !directive && r.active() {
			out.WriteString(variable.ReplaceAllStringFunc(line, r.substitute))
		}
	}
	if len(r.frames) > 0 {
		return "", nil, fmt.Errorf("%w: unclosed if block", ErrSyntax)
	}
	return out.String(), r.missing, nil
}

type renderer struct {
	variables   map[string]string
	unavailable []string
	missing     []string
	frames      []frame
}

// directive handles a line that is an if, elif, else or end, and says whether it was one.
func (r *renderer) directive(line string, number int) (bool, error) {
	if m := condition.FindStringSubmatch(line); m != nil {
		matches := r.variables["os"] == m[2]
		if m[1] == "if" {
			r.frames = append(r.frames, frame{matches, matches})
			return true, nil
		}
		last, err := r.pop(number, "elif")
		r.frames = append(r.frames, frame{matches && !last.matched, last.matched || matches})
		return true, err
	}
	if elseLine.MatchString(line) {
		last, err := r.pop(number, "else")
		r.frames = append(r.frames, frame{!last.matched, true})
		return true, err
	}
	if endLine.MatchString(line) {
		_, err := r.pop(number, "end")
		return true, err
	}
	return false, nil
}

func (r *renderer) pop(number int, keyword string) (frame, error) {
	if len(r.frames) == 0 {
		return frame{}, fmt.Errorf("%w: line %d: %s without if", ErrSyntax, number, keyword)
	}
	last := r.frames[len(r.frames)-1]
	r.frames = r.frames[:len(r.frames)-1]
	return last, nil
}

func (r *renderer) active() bool {
	for _, f := range r.frames {
		if !f.active {
			return false
		}
	}
	return true
}

func (r *renderer) substitute(match string) string {
	m := variable.FindStringSubmatch(match)
	name, hasDefault := m[1], strings.Contains(match, "|")
	if value, ok := r.variables[name]; ok {
		return value
	}
	if hasDefault && !slices.Contains(r.unavailable, name) {
		return strings.TrimSpace(m[2])
	}
	if !slices.Contains(r.missing, name) {
		r.missing = append(r.missing, name)
	}
	return match
}

func isDirective(line string) bool {
	return condition.MatchString(line) || elseLine.MatchString(line) || endLine.MatchString(line)
}

// Names lists the variables a template uses, in any branch.
func Names(text string) []string {
	var names []string
	// Line by line, as Render reads: a default that is not closed must not swallow the next line.
	for _, line := range lines(text) {
		if isDirective(line) {
			continue
		}
		for _, m := range variable.FindAllStringSubmatch(line, -1) {
			if !slices.Contains(names, m[1]) {
				names = append(names, m[1])
			}
		}
	}
	return names
}

// Line is the number of the first line that uses the variable name, or 0 when none does.
func Line(text, name string) int {
	for i, line := range lines(text) {
		if isDirective(line) {
			continue
		}
		for _, m := range variable.FindAllStringSubmatch(line, -1) {
			if m[1] == name {
				return i + 1
			}
		}
	}
	return 0
}

// ReadFile reads a template the way Python's read_text does: CRLF and CR become LF.
func ReadFile(path string) (string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	return NormalizeNewlines(string(data)), nil
}

// NormalizeNewlines turns CRLF and lone CR into LF.
func NormalizeNewlines(text string) string {
	return strings.ReplaceAll(strings.ReplaceAll(text, "\r\n", "\n"), "\r", "\n")
}

func lines(text string) []string {
	parts := strings.SplitAfter(text, "\n")
	if parts[len(parts)-1] == "" {
		parts = parts[:len(parts)-1]
	}
	return parts
}
