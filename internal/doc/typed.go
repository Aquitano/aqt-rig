package doc

import (
	"encoding/json"
	"fmt"
	"unicode/utf8"
)

// typed is a value with its kind named and its scalars as written, so that it reads back as the
// same value in every format: a TOML date stays a date, 1.0 a float, inf a float, and a large
// integer keeps every digit. Text that is not UTF-8 is kept as Bytes, which JSON keeps exactly.
type typed struct {
	Kind    string        `json:"kind"`
	Text    string        `json:"text,omitempty"`
	Bytes   []byte        `json:"bytes,omitempty"`
	Items   []typed       `json:"items,omitempty"`
	Members []typedMember `json:"members,omitempty"`
}

type typedMember struct {
	Key   string `json:"key"`
	Value typed  `json:"value"`
}

// MarshalTyped writes a value so that UnmarshalTyped gives back the same value.
func MarshalTyped(v *Value) ([]byte, error) {
	if v == nil || !whole(v) {
		return nil, errHollow
	}
	return json.Marshal(toTyped(v))
}

// UnmarshalTyped reads a value MarshalTyped wrote.
func UnmarshalTyped(data []byte) (*Value, error) {
	var t typed
	if err := json.Unmarshal(data, &t); err != nil {
		return nil, fmt.Errorf("parse a typed value: %w", err)
	}
	return fromTyped(t)
}

func toTyped(v *Value) typed {
	t := typed{Kind: kindName(v.Kind), Text: v.Text}
	if !utf8.ValidString(v.Text) {
		t.Text, t.Bytes = "", []byte(v.Text)
	}
	for _, item := range v.Items {
		t.Items = append(t.Items, toTyped(item))
	}
	for _, m := range v.Members {
		t.Members = append(t.Members, typedMember{m.Key, toTyped(m.Value)})
	}
	return t
}

func fromTyped(t typed) (*Value, error) {
	kind, ok := kindNamed(t.Kind)
	if !ok {
		return nil, fmt.Errorf("parse a typed value: unknown kind %q", t.Kind)
	}
	v := &Value{Kind: kind, Text: t.Text}
	if t.Bytes != nil {
		v.Text = string(t.Bytes)
	}
	for _, item := range t.Items {
		child, err := fromTyped(item)
		if err != nil {
			return nil, err
		}
		v.Items = append(v.Items, child)
	}
	for _, m := range t.Members {
		child, err := fromTyped(m.Value)
		if err != nil {
			return nil, err
		}
		v.Members = append(v.Members, Member{m.Key, child})
	}
	return v, nil
}

var kinds = []Kind{Object, Array, String, Integer, Float, Bool, Null, Datetime}

func kindName(k Kind) string {
	switch k {
	case Object:
		return "object"
	case Array:
		return "array"
	case String:
		return "string"
	case Integer:
		return "integer"
	case Float:
		return "float"
	case Bool:
		return "bool"
	case Null:
		return "null"
	case Datetime:
		return "datetime"
	}
	return ""
}

func kindNamed(name string) (Kind, bool) {
	for _, k := range kinds {
		if kindName(k) == name {
			return k, true
		}
	}
	return 0, false
}
