// Package rigdata reads imported data for both the TypeScript content mapper and rig.ts.
package rigdata

import (
	"bytes"
	"encoding/json"
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"math"
	"path"
	"regexp"
	"slices"
	"strconv"
	"unicode/utf8"

	"github.com/pelletier/go-toml/v2"
	"go.yaml.in/yaml/v4"

	"github.com/Aquitano/aqt-rig/internal/doc"
)

// TypeScript handles .json itself and refuses a mapper for it.
var mapped = []string{".toml", ".yaml", ".yml"}

func Supported(name string) bool {
	ext := path.Ext(name)
	return ext == ".json" || slices.Contains(mapped, ext)
}

type parseError struct {
	line int
	err  error
}

func (e *parseError) Error() string { return e.err.Error() }
func (e *parseError) Unwrap() error { return e.err }

func Line(err error) int {
	if e, ok := errors.AsType[*parseError](err); ok {
		return max(e.line, 1)
	}
	if e, ok := errors.AsType[*toml.DecodeError](err); ok {
		line, _ := e.Position()
		return max(line, 1)
	}
	if e, ok := errors.AsType[*yaml.LoadError](err); ok {
		return max(e.Mark.Line, 1)
	}
	return 1
}

// Parse returns JSON, including for a scalar or list. The checker and the engine
// must see the same numbers, dates and strings, even for an unsaved editor buffer.
func Parse(name string, data []byte) ([]byte, error) {
	return parse(name, data, &yaml.Node{})
}

func parse(name string, data []byte, root *yaml.Node) ([]byte, error) {
	data = bytes.TrimPrefix(data, []byte("\xef\xbb\xbf"))
	if !utf8.Valid(data) {
		return nil, errors.New("expected UTF-8 data")
	}
	var value *doc.Value
	var err error
	switch path.Ext(name) {
	case ".json":
		value, err = doc.FromJSON(data)
		if syntax, ok := errors.AsType[*jsontext.SyntacticError](err); ok {
			off := max(0, min(syntax.ByteOffset, int64(len(data))))
			return nil, &parseError{bytes.Count(data[:off], []byte("\n")) + 1, err}
		}
	case ".toml":
		value, err = doc.Parse(doc.TOML, data)
		if syntax, ok := errors.AsType[*toml.DecodeError](err); ok {
			return nil, syntax
		}
	case ".yaml", ".yml":
		if err = yaml.Load(data, root); err == nil {
			value, err = fromYAML(root)
		}
	default:
		return nil, fmt.Errorf("unsupported data file %s", name)
	}
	if err != nil {
		return nil, err
	}
	if bad := unsafeNumber(value); bad != nil {
		return nil, &parseError{bytes.Count(data[:bad.NumberOffset], []byte("\n")) + 1, errUnsafeNumber}
	}
	literal, err := json.Marshal(value)
	if err != nil {
		return nil, fmt.Errorf("convert data to JSON: %w", err)
	}
	return literal, nil
}

var errUnsafeNumber = errors.New("number outside JavaScript's safe range, quote it to keep it as text")

func unsafeNumber(v *doc.Value) *doc.Value {
	if v.Kind == doc.Integer {
		n, err := strconv.ParseInt(v.Text, 0, 64)
		if err != nil || n <= -1<<53 || n >= 1<<53 {
			return v
		}
	}
	if v.Kind == doc.Float {
		n, err := strconv.ParseFloat(v.Text, 64)
		if err != nil || math.IsNaN(n) || math.Abs(n) >= 1<<53 {
			return v
		}
	}
	for _, m := range v.Members {
		if bad := unsafeNumber(m.Value); bad != nil {
			return bad
		}
	}
	for _, item := range v.Items {
		if bad := unsafeNumber(item); bad != nil {
			return bad
		}
	}
	return nil
}

func fromYAML(n *yaml.Node) (*doc.Value, error) {
	if n.Anchor != "" {
		return nil, &parseError{n.Line, errors.New("YAML anchors and aliases are not supported")}
	}
	switch n.Kind {
	case yaml.AliasNode:
		return nil, &parseError{n.Line, errors.New("YAML anchors and aliases are not supported")}
	case yaml.StreamNode, yaml.DocumentNode:
		if len(n.Content) == 1 {
			return fromYAML(n.Content[0])
		}
	case yaml.MappingNode:
		return yamlObject(n)
	case yaml.SequenceNode:
		out := &doc.Value{Kind: doc.Array}
		for _, child := range n.Content {
			item, err := fromYAML(child)
			if err != nil {
				return nil, err
			}
			out.Items = append(out.Items, item)
		}
		return out, nil
	case yaml.ScalarNode:
		return yamlScalar(n)
	}
	return nil, &parseError{n.Line, errors.New("expected YAML data")}
}

func yamlObject(n *yaml.Node) (*doc.Value, error) {
	out := &doc.Value{Kind: doc.Object}
	seen := map[string]bool{}
	for i := 0; i < len(n.Content); i += 2 {
		key := n.Content[i]
		if key.Kind != yaml.ScalarNode || key.Anchor != "" || key.ShortTag() == "!!merge" {
			return nil, &parseError{key.Line, errors.New("expected a plain key without anchors or merges")}
		}
		if seen[key.Value] {
			return nil, &parseError{key.Line, fmt.Errorf("duplicate YAML key %q", key.Value)}
		}
		seen[key.Value] = true
		value, err := fromYAML(n.Content[i+1])
		if err != nil {
			return nil, err
		}
		out.Members = append(out.Members, doc.Member{Key: key.Value, Value: value})
	}
	return out, nil
}

// yamlNumber is a decimal number of YAML's core schema.
var yamlNumber = regexp.MustCompile(`^[-+]?(\.[0-9]+|[0-9]+(\.[0-9]*)?)([eE][-+]?[0-9]+)?$`)

func yamlScalar(n *yaml.Node) (*doc.Value, error) {
	// The YAML reader takes a number too large for a float as text.
	if n.ShortTag() == "!!str" && n.Style == 0 && n.Tag != "!" && yamlNumber.MatchString(n.Value) {
		return nil, &parseError{n.Line, errUnsafeNumber}
	}
	switch n.ShortTag() {
	case "!!str", "!!timestamp":
		return &doc.Value{Kind: doc.String, Text: n.Value}, nil
	case "!!null", "!!bool", "!!int", "!!float":
		var v any
		if err := n.Decode(&v); err != nil {
			return nil, &parseError{n.Line, err}
		}
		data, err := json.Marshal(v)
		if err != nil {
			return nil, &parseError{n.Line, err}
		}
		value, err := doc.FromJSON(data)
		if err == nil && unsafeNumber(value) != nil {
			return nil, &parseError{n.Line, errUnsafeNumber}
		}
		return value, err
	default:
		return nil, &parseError{n.Line, fmt.Errorf("unsupported YAML tag %s", n.ShortTag())}
	}
}
