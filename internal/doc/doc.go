// Package doc reads JSON and TOML files into one tree, decides key by key what aqt-rig may write,
// and edits such a file so that everything aqt-rig does not own stays as it was. It writes an INI
// or git config file whole from a tree.
package doc

import (
	"bytes"
	"errors"
	"fmt"
	"math/big"
	"strings"
)

// Format is a file format whose content is an object of keys.
type Format string

const (
	JSON      Format = "json"
	TOML      Format = "toml"
	INI       Format = "ini"
	Gitconfig Format = "gitconfig"
)

// Kind is what a Value holds.
type Kind uint8

const (
	Object Kind = iota
	Array
	String
	Integer
	Float
	Bool
	Null
	Datetime
)

// Value is one tree for every format: an object with ordered members, an array, or a scalar.
// Text holds a scalar: the content of a string, and a number, boolean or date as it was written.
type Value struct {
	Kind    Kind
	Text    string
	Items   []*Value
	Members []Member
}

// Member is one key of an object.
type Member struct {
	Key   string
	Value *Value
}

// Path names a leaf by the object keys that lead to it. An array is a leaf: it is owned whole.
type Path []string

func (p Path) String() string { return strings.Join(p, ".") }

// Change sets one leaf, or removes it when Value is nil.
type Change struct {
	Path  Path
	Value *Value
}

var (
	errNotObject   = errors.New("the file does not hold an object at the top")
	errThroughLeaf = errors.New("the path goes through a value that is not an object")
	errNotLeaf     = errors.New("a change names a leaf, not an object")
	errHollow      = errors.New("the value holds an item or a member that is nothing")
)

// Parse reads a file. No data is an empty object.
func Parse(format Format, data []byte) (*Value, error) {
	c, err := codecFor(format)
	if err != nil {
		return nil, err
	}
	v, err := c.parse(bytes.TrimPrefix(data, byteOrderMark))
	if err != nil {
		return nil, fmt.Errorf("parse %s: %w", format, err)
	}
	return v, nil
}

// byteOrderMark starts a UTF-8 file that some Windows editors save. The apps read past it.
var byteOrderMark = []byte("\xef\xbb\xbf")

// Edit applies the changes and leaves every other byte of the file as it was, as far as the
// format allows. A change that sets what the file already holds, or removes what it does not
// hold, writes nothing.
func Edit(format Format, data []byte, changes []Change) ([]byte, error) {
	if rest, marked := bytes.CutPrefix(data, byteOrderMark); marked {
		out, err := Edit(format, rest, changes)
		if err != nil {
			return nil, err
		}
		return append(bytes.Clone(byteOrderMark), out...), nil
	}
	c, err := codecFor(format)
	if err != nil {
		return nil, err
	}
	tree, err := c.parse(data)
	if err != nil {
		return nil, fmt.Errorf("parse %s: %w", format, err)
	}
	for _, change := range changes {
		if len(change.Path) == 0 || change.Value != nil && change.Value.Kind == Object {
			return nil, fmt.Errorf("set %s: %w", change.Path, errNotLeaf)
		}
		if !whole(change.Value) {
			return nil, fmt.Errorf("set %s: %w", change.Path, errHollow)
		}
		change.Value = InFormat(format, change.Value)
		ok, err := writes(format, tree, change)
		if err != nil {
			return nil, fmt.Errorf("edit %s %s: %w", format, change.Path, err)
		}
		if !ok {
			continue
		}
		if data, err = c.apply(data, change); err != nil {
			return nil, fmt.Errorf("edit %s %s: %w", format, change.Path, err)
		}
		if tree, err = c.parse(data); err != nil {
			return nil, fmt.Errorf("edit %s %s: the result does not parse: %w", format, change.Path, err)
		}
	}
	return data, nil
}

// writes tells whether a change makes a difference to the file. A leaf may take the place of an
// empty object, never of one that holds anything.
func writes(format Format, tree *Value, change Change) (bool, error) {
	live, state := lookup(format, tree, change.Path)
	switch state {
	case found:
		if live.Kind == Object && (change.Value == nil || len(live.Members) > 0) {
			return false, errNotLeaf
		}
		return !Equal(live, change.Value), nil
	case absent:
		return change.Value != nil, nil
	case blocked:
	}
	return true, nil
}

type codec interface {
	parse(data []byte) (*Value, error)
	apply(data []byte, change Change) ([]byte, error)
}

func codecFor(format Format) (codec, error) {
	switch format {
	case JSON:
		return jsonCodec{}, nil
	case TOML:
		return tomlCodec{}, nil
	case INI, Gitconfig:
		return nil, fmt.Errorf("%s is written whole, not key by key", format)
	}
	return nil, fmt.Errorf("unknown format %q", format)
}

// Equal compares two values by kind and content. Integers compare by value, so large ones
// compare exactly and 0x10 equals 16; floats, dates and booleans compare as written.
func Equal(a, b *Value) bool {
	if a == nil || b == nil {
		return a == b
	}
	if a.Kind != b.Kind {
		return false
	}
	switch a.Kind {
	case Object:
		return equalMembers(a.Members, b.Members)
	case Array:
		if len(a.Items) != len(b.Items) {
			return false
		}
		for i := range a.Items {
			if !Equal(a.Items[i], b.Items[i]) {
				return false
			}
		}
		return true
	case Integer:
		x, okA := integer(a.Text)
		y, okB := integer(b.Text)
		if okA && okB {
			return x.Cmp(y) == 0
		}
		return a.Text == b.Text
	case Float:
		return strings.ReplaceAll(a.Text, "_", "") == strings.ReplaceAll(b.Text, "_", "")
	case String, Bool, Null, Datetime:
		return a.Text == b.Text
	}
	return false
}

func equalMembers(a, b []Member) bool {
	if len(a) != len(b) {
		return false
	}
	for _, m := range a {
		if !Equal(m.Value, counterpart(b, m)) {
			return false
		}
	}
	return true
}

// counterpart finds the member of the same key, and an object for an object, since a gitconfig
// section may hold a variable and a subsection of one name.
func counterpart(members []Member, m Member) *Value {
	for _, n := range members {
		if n.Key == m.Key && (n.Value.Kind == Object) == (m.Value.Kind == Object) {
			return n.Value
		}
	}
	return nil
}

// integer reads an integer as JSON or TOML writes it.
func integer(text string) (*big.Int, bool) {
	text = strings.ReplaceAll(text, "_", "")
	sign := ""
	if text != "" && (text[0] == '+' || text[0] == '-') {
		if text[0] == '-' {
			sign = "-"
		}
		text = text[1:]
	}
	base := 10
	if len(text) > 2 && text[0] == '0' {
		switch text[1] {
		case 'x':
			base = 16
		case 'o':
			base = 8
		case 'b':
			base = 2
		}
		if base != 10 {
			text = text[2:]
		}
	}
	return new(big.Int).SetString(sign+text, base)
}

func get(members []Member, key string) *Value {
	for _, m := range members {
		if m.Key == key {
			return m.Value
		}
	}
	return nil
}

func newObject() *Value { return &Value{Kind: Object} }

// lookupState tells whether a path names a value, names nothing, or runs into a value that is
// not an object before its end.
type lookupState uint8

const (
	absent lookupState = iota
	found
	blocked
)

func lookup(format Format, v *Value, path Path) (*Value, lookupState) {
	for depth := range path {
		if v.Kind != Object {
			return v, blocked
		}
		i := step(format, v.Members, path, depth)
		if i < 0 {
			return nil, absent
		}
		v = v.Members[i].Value
	}
	return v, found
}

// step finds the member one key of a path names. A gitconfig section may hold a variable and a
// subsection of one name: the key names the subsection when the path goes on, and the variable
// when the path ends there.
func step(format Format, members []Member, path Path, depth int) int {
	last := depth == len(path)-1
	for i, m := range members {
		if !sameKey(format, len(path), depth, m.Key, path[depth]) {
			continue
		}
		if format == Gitconfig && (m.Value.Kind == Object) == last {
			continue
		}
		return i
	}
	return -1
}

// sameKey compares the key at one depth of a path. Git compares section and variable names
// without case and subsection names with case. A leaf path in a gitconfig is [section, variable]
// or [section, subsection, variable].
func sameKey(format Format, pathLen, depth int, a, b string) bool {
	if format == Gitconfig && (depth == 0 || depth == pathLen-1) {
		return strings.EqualFold(a, b)
	}
	return a == b
}

// SameLeaf says whether two paths name one leaf in a format: in a gitconfig, section and variable
// names compare without case.
func SameLeaf(format Format, a, b Path) bool {
	return len(a) == len(b) && Overlaps(format, a, b)
}

// Overlaps says whether two paths name one leaf, or one leads into the other, so that a part that
// sets one replaces what another part set at the other. In a gitconfig section.name and
// section.name.variable are independent variables, so only the same leaf overlaps.
func Overlaps(format Format, a, b Path) bool {
	if format == Gitconfig && len(a) != len(b) {
		return false
	}
	for depth := range min(len(a), len(b)) {
		if !sameKey(format, len(a), depth, a[depth], b[depth]) {
			return false
		}
	}
	return true
}

// Lookup is what a file's tree holds at a path, an object included, or nil.
func Lookup(format Format, tree *Value, path Path) *Value {
	if tree == nil || len(path) == 0 {
		return nil
	}
	v, state := lookup(format, tree, path)
	if state != found {
		return nil
	}
	return v
}

// canonical is a path as a map key under the format's rule for case.
func canonical(format Format, path Path) string {
	parts := make([]string, len(path))
	for i, key := range path {
		if format == Gitconfig && (i == 0 || i == len(path)-1) {
			key = strings.ToLower(key)
		}
		parts[i] = key
	}
	return pathKey(parts)
}

// pathKey is a path as a map key. Quoting each key keeps two paths apart whatever their keys hold.
func pathKey(path Path) string { return fmt.Sprintf("%q", []string(path)) }

// Leaf is a value at the end of a path: anything that is not an object.
type Leaf struct {
	Path  Path
	Value *Value
}

// Leaves lists every leaf of an object in order. An empty object has none.
func Leaves(v *Value) []Leaf {
	var out []Leaf
	var walk func(prefix Path, v *Value)
	walk = func(prefix Path, v *Value) {
		for _, m := range v.Members {
			path := append(append(Path{}, prefix...), m.Key)
			if m.Value.Kind == Object {
				walk(path, m.Value)
				continue
			}
			out = append(out, Leaf{path, m.Value})
		}
	}
	if v != nil && v.Kind == Object {
		walk(nil, v)
	}
	return out
}

// set puts a leaf into an object, making the objects on its way. It fails when the path runs
// into a value that is not an object.
func set(format Format, root *Value, path Path, value *Value) error {
	v := root
	for depth, key := range path {
		last := depth == len(path)-1
		i := step(format, v.Members, path, depth)
		switch {
		case last && i >= 0:
			v.Members[i].Value = value
		case last:
			v.Members = append(v.Members, Member{key, value})
		case i < 0:
			child := newObject()
			v.Members = append(v.Members, Member{key, child})
			v = child
		case v.Members[i].Value.Kind != Object:
			return errThroughLeaf
		default:
			v = v.Members[i].Value
		}
	}
	return nil
}

// remove takes a leaf out of an object, and with it every object the removal leaves empty.
func remove(format Format, v *Value, path Path) {
	removeFrom(format, v, path, 0)
}

func removeFrom(format Format, v *Value, path Path, depth int) {
	if depth >= len(path) || v.Kind != Object {
		return
	}
	i := step(format, v.Members, path, depth)
	if i < 0 {
		return
	}
	child := v.Members[i].Value
	if depth < len(path)-1 {
		if child.Kind != Object {
			return
		}
		removeFrom(format, child, path, depth+1)
		if len(child.Members) > 0 {
			return
		}
	}
	v.Members = append(v.Members[:i:i], v.Members[i+1:]...)
}

func clone(v *Value) *Value {
	if v == nil {
		return nil
	}
	out := &Value{Kind: v.Kind, Text: v.Text}
	for _, item := range v.Items {
		out.Items = append(out.Items, clone(item))
	}
	for _, m := range v.Members {
		out.Members = append(out.Members, Member{m.Key, clone(m.Value)})
	}
	return out
}

// InFormat gives a leaf as the format holds it. INI and gitconfig hold text, so a number or a
// boolean becomes the text it is written as. Git holds a variable set once as one value, so a
// leaf that is an array of one is that value, and an array of none is no variable.
func InFormat(format Format, v *Value) *Value {
	if v == nil || format == JSON || format == TOML {
		return v
	}
	if format == Gitconfig && v.Kind == Array {
		switch {
		case len(v.Items) == 0:
			return nil
		case len(v.Items) == 1 && v.Items[0] != nil && v.Items[0].Kind != Object && v.Items[0].Kind != Array:
			return asText(v.Items[0])
		}
	}
	return asText(v)
}

// whole tells whether every item and member of v is a value.
func whole(v *Value) bool {
	if v == nil {
		return true
	}
	switch v.Kind {
	case Array:
		for _, item := range v.Items {
			if item == nil || !whole(item) {
				return false
			}
		}
	case Object:
		for _, m := range v.Members {
			if m.Value == nil || !whole(m.Value) {
				return false
			}
		}
	case String, Integer, Float, Bool, Null, Datetime:
	}
	return true
}

func asText(v *Value) *Value {
	if v == nil {
		return nil
	}
	switch v.Kind {
	case Array:
		out := &Value{Kind: Array}
		for _, item := range v.Items {
			out.Items = append(out.Items, asText(item))
		}
		return out
	case Integer, Float, Bool, Datetime:
		return &Value{Kind: String, Text: v.Text}
	case Object, String, Null:
	}
	return v
}
