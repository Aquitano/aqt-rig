package config

import (
	"bytes"
	"cmp"
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/Aquitano/aqt-rig/internal/doc"
)

// ValueKind is what a value of the plan is.
type ValueKind int

const (
	// Literal is a string, number, boolean or null, as rig.ts wrote it.
	Literal ValueKind = iota
	List
	Object
	// Reference is a value of the machine, which apply fills in.
	Reference
)

// Value is what a file's data, a command or a condition holds: JSON, where an object with the one
// key $rig is a value of the machine, or a value that local(), enforce() or sync() wrapped, which
// Mode names. Objects keep the order of their keys.
type Value struct {
	Mode SettingMode `json:",omitempty"`
	// Choices are the strings a string that sync() wraps may be.
	Choices []string `json:",omitempty"`
	Kind    ValueKind
	Raw     jsontext.Value
	Items   []Value
	Members []Member
	Ref     *Ref
}

type Member struct {
	Key   string
	Value Value
}

// RefKind is where a value of the machine comes from.
type RefKind int

const (
	// RefEnv is a value .env.schema declares, env.NAME. Varlock decides at apply whether it is
	// sensitive.
	RefEnv RefKind = iota
	// RefFact is a fact of the machine, such as m.home.
	RefFact
	// RefFmt is text and values joined, fmt`...`.
	RefFmt
)

// Fact is a fact of the machine that rig.ts reads as m.<fact>.
type Fact string

const (
	FactHome     Fact = "home"
	FactUser     Fact = "user"
	FactHostname Fact = "hostname"
	FactArch     Fact = "arch"
	FactWSL      Fact = "wsl"
)

// Ref is a value of the machine.
type Ref struct {
	Kind RefKind
	// Name is the name of a value of .env.schema, or the fact.
	Name string
	// Or is the fallback of an optional value, nil when rig.ts gave none.
	Or *Value
	// Parts are the texts and values of fmt, in order.
	Parts []Value
}

// Text is a literal string value.
func Text(s string) Value {
	raw, _ := jsontext.AppendQuote(nil, s)
	return Value{Kind: Literal, Raw: raw}
}

// ParseValue reads a value of the plan from its JSON.
func ParseValue(raw []byte) (Value, error) {
	dec := jsontext.NewDecoder(bytes.NewReader(raw))
	v, err := decodeValue(dec)
	if err != nil {
		return Value{}, err
	}
	if _, err := dec.ReadToken(); !errors.Is(err, io.EOF) {
		return Value{}, errors.New("text after the value")
	}
	return v, nil
}

func decodeValue(dec *jsontext.Decoder) (Value, error) {
	switch dec.PeekKind() {
	case jsontext.KindBeginArray:
		if _, err := dec.ReadToken(); err != nil {
			return Value{}, err
		}
		v := Value{Kind: List, Items: []Value{}}
		for dec.PeekKind() != ']' {
			item, err := decodeValue(dec)
			if err != nil {
				return Value{}, err
			}
			v.Items = append(v.Items, item)
		}
		_, err := dec.ReadToken()
		return v, err
	case jsontext.KindBeginObject:
		if _, err := dec.ReadToken(); err != nil {
			return Value{}, err
		}
		v := Value{Kind: Object, Members: []Member{}}
		for dec.PeekKind() != '}' {
			token, err := dec.ReadToken()
			if err != nil {
				return Value{}, err
			}
			name := token.String()
			item, err := decodeValue(dec)
			if err != nil {
				return Value{}, err
			}
			v.Members = append(v.Members, Member{name, item})
		}
		if _, err := dec.ReadToken(); err != nil {
			return Value{}, err
		}
		if len(v.Members) == 1 && v.Members[0].Key == "$rig" {
			return decodeMarker(v.Members[0].Value)
		}
		return v, nil
	case jsontext.KindInvalid, jsontext.KindNull, jsontext.KindFalse, jsontext.KindTrue, jsontext.KindString, jsontext.KindNumber,
		jsontext.KindEndObject, jsontext.KindEndArray:
	}
	raw, err := dec.ReadValue()
	return Value{Kind: Literal, Raw: raw.Clone()}, err
}

func readRef(v Value) (*Ref, error) {
	get := func(key string) (Value, bool) {
		for _, m := range v.Members {
			if m.Key == key {
				return m.Value, true
			}
		}
		return Value{}, false
	}
	name := func(key string) string {
		value, _ := get(key)
		text, _ := value.Text()
		return text
	}
	if _, ok := get("env"); ok {
		ref := &Ref{Kind: RefEnv, Name: name("env")}
		if fallback, ok := get("or"); ok {
			ref.Or = &fallback
		}
		return ref, nil
	}
	if _, ok := get("fact"); ok {
		return &Ref{Kind: RefFact, Name: name("fact")}, nil
	}
	if parts, ok := get("fmt"); ok && parts.Kind == List {
		return &Ref{Kind: RefFmt, Parts: parts.Items}, nil
	}
	return nil, errors.New("a $rig value that is none of env, fact and fmt")
}

// Text is the string a literal holds.
func (v Value) Text() (string, bool) {
	if v.Kind != Literal || len(v.Raw) == 0 || v.Raw[0] != '"' {
		return "", false
	}
	token, err := jsontext.NewDecoder(bytes.NewReader(v.Raw)).ReadToken()
	if err != nil {
		return "", false
	}
	return token.String(), true
}

// Refs lists every value of the machine v names, those inside fmt and fallbacks included.
func (v Value) Refs() []Ref {
	var refs []Ref
	switch v.Kind {
	case Reference:
		refs = append(refs, *v.Ref)
		for _, part := range v.Ref.Parts {
			refs = append(refs, part.Refs()...)
		}
		if v.Ref.Or != nil {
			refs = append(refs, v.Ref.Or.Refs()...)
		}
	case List:
		for _, item := range v.Items {
			refs = append(refs, item.Refs()...)
		}
	case Object:
		for _, m := range v.Members {
			refs = append(refs, m.Value.Refs()...)
		}
	case Literal:
	}
	return refs
}

var escapeTemplate = strings.NewReplacer("\\", "\\\\", "`", "\\`", "${", "\\${")

// String is the value as rig.ts names it: a literal as written, env.NAME, m.home or fmt`...`.
func (r Ref) String() string {
	switch r.Kind {
	case RefEnv:
		if r.Or != nil {
			return "env." + r.Name + ".or(" + r.Or.String() + ")"
		}
		return "env." + r.Name
	case RefFact:
		return "m." + r.Name
	case RefFmt:
		var out strings.Builder
		out.WriteString("fmt`")
		for _, part := range r.Parts {
			if text, ok := part.Text(); ok {
				out.WriteString(escapeTemplate.Replace(text))
				continue
			}
			out.WriteString("${" + part.String() + "}")
		}
		out.WriteString("`")
		return out.String()
	}
	return "?"
}

// String is the value as rig.ts wrote it, in short.
func (v Value) String() string {
	if v.Mode != "" {
		inner := v
		inner.Mode = ""
		return string(v.Mode) + "(" + inner.String() + ")"
	}
	switch v.Kind {
	case Reference:
		return v.Ref.String()
	case List:
		parts := make([]string, len(v.Items))
		for i, item := range v.Items {
			parts[i] = item.String()
		}
		return "[" + strings.Join(parts, ", ") + "]"
	case Object:
		parts := make([]string, len(v.Members))
		for i, m := range v.Members {
			parts[i] = fmt.Sprintf("%q: %s", m.Key, m.Value.String())
		}
		return "{" + strings.Join(parts, ", ") + "}"
	case Literal:
	}
	return string(v.Raw)
}

// JSON is a value without references as compact JSON, with the keys of objects in order.
func (v Value) JSON() string {
	return v.canonical()
}

// canonical is the value as JSON with the keys of objects in order and no spaces, so two parts
// that set a leaf compare by what they set.
func (v Value) canonical() string {
	var out strings.Builder
	v.write(&out)
	return out.String()
}

func (v Value) write(out *strings.Builder) {
	switch v.Kind {
	case Reference:
		out.WriteString("{\"$rig\":" + v.Ref.String() + "}")
	case List:
		out.WriteString("[")
		for i, item := range v.Items {
			if i > 0 {
				out.WriteString(",")
			}
			item.write(out)
		}
		out.WriteString("]")
	case Object:
		out.WriteString("{")
		for i, m := range v.Members {
			if i > 0 {
				out.WriteString(",")
			}
			key, _ := jsontext.AppendQuote(nil, m.Key)
			out.Write(key)
			out.WriteString(":")
			m.Value.write(out)
		}
		out.WriteString("}")
	case Literal:
		canonical := jsontext.Value(bytes.Clone(v.Raw))
		if canonical.Compact() != nil {
			out.Write(v.Raw)
			return
		}
		out.Write(canonical)
	}
}

// Shape is the value as internal/doc reads it. A reference reads as text, which most values of the
// machine become in a file, so the shape of a part checks what a format can hold. Once Resolve
// has filled in every reference, the shape is what the file gets.
func (v Value) Shape() *doc.Value {
	switch v.Kind {
	case Reference:
		return &doc.Value{Kind: doc.String}
	case List:
		out := &doc.Value{Kind: doc.Array}
		for _, item := range v.Items {
			out.Items = append(out.Items, item.Shape())
		}
		return out
	case Object:
		out := &doc.Value{Kind: doc.Object}
		for _, m := range v.Members {
			out.Members = append(out.Members, doc.Member{Key: m.Key, Value: m.Value.Shape()})
		}
		return out
	case Literal:
	}
	literal, err := doc.FromJSON(v.Raw)
	if err != nil {
		return &doc.Value{Kind: doc.String}
	}
	return literal
}

// SettingMode is how a leaf of m.json or m.toml takes an app's edit: enforce writes the declared
// value back, and local keeps the app's value on this machine and reports it.
type SettingMode string

const (
	Enforce SettingMode = "enforce"
	Local   SettingMode = "local"
	// Sync keeps the app's change, and sync commits it to the repo for every machine.
	Sync SettingMode = "sync"
)

// Leaf is a value a file's part sets, by the keys that lead to it, with the mode it follows.
// Objects merge key by key; anything else is a leaf.
type Leaf struct {
	Path  []string
	Value Value
	// Mode is the mode of the nearest local(), enforce() or sync() around the leaf, or without one
	// local for a list and enforce for anything else.
	Mode SettingMode
}

// Key is the path of the leaf as text, its keys joined by dots, or "" for the whole content.
func (l Leaf) Key() string {
	return strings.Join(l.Path, ".")
}

// Leaves lists the leaves of a part's data, in order.
func (v Value) Leaves() []Leaf {
	var leaves []Leaf
	var walk func(path []string, v Value, mode SettingMode)
	walk = func(path []string, v Value, mode SettingMode) {
		mode = cmp.Or(v.Mode, mode)
		if v.Kind != Object {
			if mode == "" {
				mode = Enforce
				if v.Kind == List {
					mode = Local
				}
			}
			v.Mode = ""
			leaves = append(leaves, Leaf{Path: path, Value: v, Mode: mode})
			return
		}
		for _, m := range v.Members {
			walk(append(slices.Clone(path), m.Key), m.Value, mode)
		}
	}
	walk(nil, v, "")
	return leaves
}

// decodeMarker reads what $rig holds: a value of the machine, or a mode and the value it wraps.
// A wrapper inside keeps its own mode, since the nearest one wins.
func decodeMarker(data Value) (Value, error) {
	if len(data.Members) == 3 && data.Members[0].Key == "mode" && data.Members[1].Key == "value" && data.Members[2].Key == "choices" {
		return decodeSync(data.Members[1].Value, data.Members[2].Value)
	}
	if len(data.Members) != 2 || data.Members[0].Key != "mode" || data.Members[1].Key != "value" {
		ref, err := readRef(data)
		return Value{Kind: Reference, Ref: ref}, err
	}
	text, _ := data.Members[0].Value.Text()
	if mode := SettingMode(text); mode != Enforce && mode != Local {
		return Value{}, fmt.Errorf("a $rig value with the mode %q, which is neither enforce nor local", text)
	}
	wrapped := data.Members[1].Value
	wrapped.Mode = cmp.Or(wrapped.Mode, SettingMode(text))
	return wrapped, nil
}

// decodeSync reads what sync() wraps: a boolean, or a string that one of choices is.
func decodeSync(value, choices Value) (Value, error) {
	shape := value.Shape()
	if value.Kind != Literal || choices.Kind != List || shape.Kind != doc.Bool && shape.Kind != doc.String {
		return Value{}, errors.New("sync() takes a boolean, or a string and the strings it may be")
	}
	value.Mode = Sync
	for _, choice := range choices.Items {
		text, ok := choice.Text()
		if !ok || choice.Kind != Literal {
			return Value{}, errors.New("sync() takes choices that are strings")
		}
		value.Choices = append(value.Choices, text)
	}
	if !value.Allows(shape) {
		return Value{}, fmt.Errorf("sync(%s) is not one of its choices", value.JSON())
	}
	return value, nil
}

// Allows says whether a key that sync() wraps may hold v: a boolean for a boolean, and for a
// string one of its choices.
func (v Value) Allows(other *doc.Value) bool {
	switch {
	case other == nil || v.Mode != Sync:
		return false
	case len(v.Choices) == 0:
		return other.Kind == doc.Bool
	}
	return other.Kind == doc.String && slices.Contains(v.Choices, other.Text)
}
