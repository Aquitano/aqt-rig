package config

import (
	"fmt"
	"math"
	"os"
	"slices"
	"strconv"
	"strings"

	"go.yaml.in/yaml/v4"
)

// Error is a config file that cannot be used. Path names the file.
type Error struct {
	Path string
	Err  error
}

func (e *Error) Error() string { return fmt.Sprintf("%s: %v", e.Path, e.Err) }

func (e *Error) Unwrap() error { return e.Err }

// UnknownKeysError lists the keys a file has that its kind of file does not allow.
type UnknownKeysError struct {
	Keys []string
}

func (e *UnknownKeysError) Error() string {
	return "unknown keys: " + strings.Join(e.Keys, ", ")
}

type mapping map[string]*yaml.Node

// readMapping reads a YAML file whose top level is a mapping with only the allowed keys and keys
// that start with x-, which may hold anchors for the others. Aliases and merge keys are resolved.
// An empty file is an empty mapping.
func readMapping(path string, allowed ...string) (mapping, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, &Error{path, err}
	}
	var doc yaml.Node
	if err := yaml.Unmarshal(data, &doc); err != nil {
		return nil, &Error{path, err}
	}
	if len(doc.Content) == 0 {
		return mapping{}, nil
	}
	top, err := expand(doc.Content[0])
	if err != nil {
		return nil, &Error{path, err}
	}
	if top.Kind == yaml.MappingNode {
		for i := 0; i+1 < len(top.Content); i += 2 {
			if key := top.Content[i].Value; strings.HasPrefix(key, "x-") {
				allowed = append(allowed, key)
			}
		}
	}
	m, err := sub(top, allowed...)
	if err != nil {
		return nil, &Error{path, err}
	}
	return m, nil
}

// sub reads a mapping node that may hold only the allowed keys.
func sub(node *yaml.Node, allowed ...string) (mapping, error) {
	m, err := asMapping(node)
	if err != nil {
		return nil, err
	}
	var unknown []string
	for key := range m {
		if !slices.Contains(allowed, key) {
			unknown = append(unknown, key)
		}
	}
	if len(unknown) > 0 {
		slices.Sort(unknown)
		return nil, &UnknownKeysError{unknown}
	}
	return m, nil
}

func asMapping(node *yaml.Node) (mapping, error) {
	if node.Tag == "!!null" {
		return mapping{}, nil
	}
	if node.Kind != yaml.MappingNode {
		return nil, fmt.Errorf("line %d: expected a mapping", node.Line)
	}
	m := mapping{}
	for i := 0; i+1 < len(node.Content); i += 2 {
		m[node.Content[i].Value] = node.Content[i+1]
	}
	return m, nil
}

type pair struct {
	key   string
	value *yaml.Node
}

// pairs returns a mapping's entries in file order.
func pairs(node *yaml.Node) ([]pair, error) {
	if node == nil || node.Tag == "!!null" {
		return nil, nil
	}
	if node.Kind != yaml.MappingNode {
		return nil, fmt.Errorf("line %d: expected a mapping", node.Line)
	}
	out := make([]pair, 0, len(node.Content)/2)
	for i := 0; i+1 < len(node.Content); i += 2 {
		out = append(out, pair{node.Content[i].Value, node.Content[i+1]})
	}
	return out, nil
}

func decode[T any](node *yaml.Node) (T, error) {
	var value T
	if node == nil || node.Tag == "!!null" {
		return value, nil
	}
	err := node.Decode(&value)
	return value, err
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
		return "", fmt.Errorf("line %d: expected a single value", node.Line)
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

// StringMap reads a mapping of scalars into text.
func StringMap(node *yaml.Node) (map[string]string, error) {
	entries, err := pairs(node)
	if err != nil {
		return nil, err
	}
	values := make(map[string]string, len(entries))
	for _, entry := range entries {
		text, err := Stringify(entry.value)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", entry.key, err)
		}
		values[entry.key] = text
	}
	return values, nil
}
