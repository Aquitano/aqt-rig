package config

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"

	"go.yaml.in/yaml/v4"
)

// Error is one problem in a config file. Path names the file, as a slash path relative to the
// repo once it leaves this package, and Line is 0 for a problem with the whole file. Cause, when
// set, is a sentinel such as ErrUnknownProfile.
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

// InRepo names the file of each problem as a slash path relative to repo, one outside it with
// "..". A file on another drive or share keeps its absolute path.
func (e Errors) InRepo(repo string) Errors {
	for _, problem := range e {
		problem.Path = relativeTo(repo, problem.Path)
	}
	return e
}

func relativeTo(repo, path string) string {
	rel, err := filepath.Rel(repo, path)
	if err != nil {
		return path
	}
	return filepath.ToSlash(rel)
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

// readPlain reads a YAML file as it is written. It is nil for an empty file, or one that cannot
// be read or parsed, which it adds to the problems.
func readPlain(path string, list *Errors) (*yaml.Node, problems) {
	p := problems{path: path, list: list}
	data, err := os.ReadFile(path)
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

// readOneDocument is readPlain of a file that takes one YAML document, with a second one added to
// the problems.
func readOneDocument(path string, list *Errors) (*yaml.Node, problems) {
	top, p := readPlain(path, list)
	if data, err := os.ReadFile(path); err == nil {
		p.oneDocument(data)
	}
	return top, p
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

type mapping map[string]*yaml.Node

// parseMapping reads data, read from path, as a mapping with only the allowed keys. Empty data is
// an empty mapping.
func parseMapping(path string, data []byte, list *Errors, allowed ...string) (mapping, problems) {
	top, p := parsePlain(path, data, list)
	return topMapping(top, p, allowed)
}

func topMapping(top *yaml.Node, p problems, allowed []string) (mapping, problems) {
	if top == nil {
		return mapping{}, p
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
	if node.ShortTag() == binaryTag {
		var text string
		if err := node.Decode(&text); err != nil {
			p.add(node, "%v", err)
			return "", false
		}
		return text, true
	}
	return node.Value, true
}

// binaryTag is how yaml.Marshal writes text that is not UTF-8, such as a path on Linux.
const binaryTag = "!!binary"

func lookup(node *yaml.Node, key string) *yaml.Node {
	if node == nil || node.Kind != yaml.MappingNode {
		return nil
	}
	for i := 0; i+1 < len(node.Content); i += 2 {
		if node.Content[i].Value == key {
			return node.Content[i+1]
		}
	}
	return nil
}

type item struct {
	text string
	node *yaml.Node
}

// items reads a list of single values with their nodes.
func (p problems) items(node *yaml.Node) []item {
	if absent(node) {
		return nil
	}
	if node.Kind != yaml.SequenceNode {
		p.add(node, "expected a list")
		return nil
	}
	items := make([]item, 0, len(node.Content))
	for _, child := range node.Content {
		if text, ok := p.text(child); ok {
			items = append(items, item{text, child})
		}
	}
	return items
}

func (p problems) texts(node *yaml.Node) []string {
	var texts []string
	for _, item := range p.items(node) {
		texts = append(texts, item.text)
	}
	return texts
}

// siblings lists what is in the folder that holds the slash path written relative to base,
// written the same way, so a misspelt name can be matched against them.

func lookupOrNil(node *yaml.Node, key string) *yaml.Node {
	if absent(node) {
		return nil
	}
	return lookup(node, key)
}
