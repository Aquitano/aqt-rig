package config

import (
	"errors"
	"fmt"
	"io/fs"
	"math"
	"slices"
	"strconv"
	"strings"

	"go.yaml.in/yaml/v4"
)

// Error is one problem in a config file. Path names the file, and Line is 0 for a problem with
// the whole file. Cause, when set, is a sentinel such as ErrUnknownProfile.
type Error struct {
	Path    string
	Line    int
	Message string
	Cause   error
}

func (e *Error) Unwrap() error { return e.Cause }

func (e *Error) Error() string {
	if e.Line == 0 {
		return e.Path + ": " + e.Message
	}
	return fmt.Sprintf("%s:%d: %s", e.Path, e.Line, e.Message)
}

// Errors are the problems found in the config files, in the order they were found.
type Errors []*Error

func (e Errors) Error() string {
	if len(e) == 1 {
		return e[0].Error()
	}
	return fmt.Sprintf("%s (and %d more; aqt-rig validate lists them)", e[0], len(e)-1)
}

func (e Errors) Unwrap() []error {
	out := make([]error, len(e))
	for i, problem := range e {
		out[i] = problem
	}
	return out
}

// problems adds what is wrong in one file to a list, each message after the keys that lead
// to it.
type problems struct {
	path   string
	prefix string
	list   *Errors
}

func (p problems) in(key string) problems {
	p.prefix += key + ": "
	return p
}

func (p problems) add(node *yaml.Node, format string, args ...any) {
	line := 0
	if node != nil {
		line = node.Line
	}
	p.at(line, format, args...)
}

func (p problems) at(line int, format string, args ...any) {
	*p.list = append(*p.list, &Error{Path: p.path, Line: line, Message: p.prefix + fmt.Sprintf(format, args...)})
}

// readFile reads a YAML file with its anchors and merge keys resolved. It is nil for an empty
// file, or one that cannot be read or parsed, which it adds to the problems.
func readFile(path string, list *Errors) (*yaml.Node, problems) {
	return resolveAnchors(readPlain(path, list))
}

// readPlain reads a YAML file as it is written, with its anchors and merge keys left alone.
func readPlain(path string, list *Errors) (*yaml.Node, problems) {
	p := problems{path: path, list: list}
	data, err := readSource(path)
	if err != nil {
		var pathErr *fs.PathError
		if errors.As(err, &pathErr) {
			err = pathErr.Err
		}
		p.add(nil, "cannot be read: %v", err)
		return nil, p
	}
	return parsePlain(path, data, list)
}

// parseFile parses data, read from path, with its anchors and merge keys resolved.
func parseFile(path string, data []byte, list *Errors) (*yaml.Node, problems) {
	return resolveAnchors(parsePlain(path, data, list))
}

func parsePlain(path string, data []byte, list *Errors) (*yaml.Node, problems) {
	p := problems{path: path, list: list}
	var doc yaml.Node
	if err := yaml.Unmarshal(data, &doc); err != nil {
		var syntax *yaml.LoadError
		if errors.As(err, &syntax) {
			p.at(syntax.Mark.Line, "%s", syntax.Message)
		} else {
			p.add(nil, "%v", err)
		}
		return nil, p
	}
	if len(doc.Content) == 0 {
		return nil, p
	}
	return doc.Content[0], p
}

func resolveAnchors(node *yaml.Node, p problems) (*yaml.Node, problems) {
	if node == nil {
		return nil, p
	}
	top, failure := expand(node)
	if failure != nil {
		p.at(failure.line, "%s", failure.message)
		return nil, p
	}
	return top, p
}

type mapping map[string]*yaml.Node

// readMapping reads a YAML file whose top level is a mapping with only the allowed keys and keys
// that start with x-, which may hold anchors for the others. An empty file is an empty mapping.
func readMapping(path string, list *Errors, allowed ...string) (mapping, problems) {
	top, p := readFile(path, list)
	return topMapping(top, p, allowed)
}

// parseMapping is readMapping of bytes already read from path.
func parseMapping(path string, data []byte, list *Errors, allowed ...string) (mapping, problems) {
	top, p := parseFile(path, data, list)
	return topMapping(top, p, allowed)
}

func topMapping(top *yaml.Node, p problems, allowed []string) (mapping, problems) {
	if top == nil {
		return mapping{}, p
	}
	for i := 0; i+1 < len(top.Content); i += 2 {
		if key := top.Content[i].Value; strings.HasPrefix(key, "x-") {
			allowed = append(allowed, key)
		}
	}
	return p.mapping(top, allowed...), p
}

// mapping reads a mapping node that may hold only the allowed keys. A node that is no mapping
// reads as an empty one.
func (p problems) mapping(node *yaml.Node, allowed ...string) mapping {
	m := mapping{}
	for _, entry := range p.pairs(node) {
		if !slices.Contains(allowed, entry.key) {
			p.add(entry.keyNode, "unknown key %s%s", entry.key, Suggest(entry.key, allowed))
			continue
		}
		m[entry.key] = entry.value
	}
	return m
}

type pair struct {
	key     string
	keyNode *yaml.Node
	value   *yaml.Node
}

// pairs returns a mapping's entries in file order.
func (p problems) pairs(node *yaml.Node) []pair {
	if absent(node) {
		return nil
	}
	if node.Kind != yaml.MappingNode {
		p.add(node, "expected a mapping")
		return nil
	}
	out := make([]pair, 0, len(node.Content)/2)
	for i := 0; i+1 < len(node.Content); i += 2 {
		out = append(out, pair{node.Content[i].Value, node.Content[i], node.Content[i+1]})
	}
	return out
}

func absent(node *yaml.Node) bool {
	return node == nil || node.ShortTag() == "!!null"
}

// text reads a single value as text. ok is false when it is absent or not a single value.
func (p problems) text(node *yaml.Node) (string, bool) {
	if absent(node) {
		return "", false
	}
	if node.Kind != yaml.ScalarNode {
		p.add(node, "expected a single value")
		return "", false
	}
	return node.Value, true
}

// Python's PyYAML reads YAML 1.1, where these plain words are booleans.
var yaml11Bools = map[string]bool{
	"yes": true, "Yes": true, "YES": true, "on": true, "On": true, "ON": true,
	"no": false, "No": false, "NO": false, "off": false, "Off": false, "OFF": false,
}

// Stringify turns a scalar into the text Python's str() gives the value PyYAML reads,
// so templates render the same bytes as the Python installer.
func Stringify(node *yaml.Node) (string, error) {
	if node.Kind != yaml.ScalarNode {
		return "", errors.New("expected a single value")
	}
	switch node.ShortTag() {
	case "!!null":
		return "None", nil
	case "!!bool":
		var b bool
		if err := node.Decode(&b); err != nil {
			return "", err
		}
		return pythonBool(b), nil
	case "!!int":
		var i int64
		if err := node.Decode(&i); err != nil {
			return "", err
		}
		return strconv.FormatInt(i, 10), nil
	case "!!float":
		var f float64
		if err := node.Decode(&f); err != nil {
			return "", err
		}
		return pythonFloat(f), nil
	}
	if b, ok := yaml11Bools[node.Value]; ok && node.Style == 0 {
		return pythonBool(b), nil
	}
	return node.Value, nil
}

func pythonBool(b bool) string {
	if b {
		return "True"
	}
	return "False"
}

func pythonFloat(f float64) string {
	switch {
	case math.IsInf(f, 1):
		return "inf"
	case math.IsInf(f, -1):
		return "-inf"
	case math.IsNaN(f):
		return "nan"
	}
	if abs := math.Abs(f); abs != 0 && (abs < 1e-4 || abs >= 1e16) {
		return strconv.FormatFloat(f, 'e', -1, 64)
	}
	s := strconv.FormatFloat(f, 'f', -1, 64)
	if !strings.Contains(s, ".") {
		s += ".0"
	}
	return s
}

// stringMap reads a mapping of scalars into text.
func (p problems) stringMap(node *yaml.Node) map[string]string {
	entries := p.pairs(node)
	values := make(map[string]string, len(entries))
	for _, entry := range entries {
		text, err := Stringify(entry.value)
		if err != nil {
			p.in(entry.key).add(entry.value, "%v", err)
			continue
		}
		values[entry.key] = text
	}
	return values
}
