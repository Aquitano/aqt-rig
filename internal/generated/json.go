package generated

import (
	"bytes"
	"encoding/json/jsontext"
	"errors"
	"io"
	"strings"
)

// value is a JSON value that keeps the order of an object's keys. Only objects are opened up;
// arrays and scalars stay raw, because the merge treats them as single values.
type value struct {
	members []member
	object  bool
	raw     jsontext.Value
}

type member struct {
	key   string
	value *value
}

func parseJSON(text string) (*value, error) {
	dec := jsontext.NewDecoder(strings.NewReader(text))
	v, err := readValue(dec)
	if err != nil {
		return nil, err
	}
	if _, err := dec.ReadToken(); !errors.Is(err, io.EOF) {
		return nil, errors.New("text after the JSON value")
	}
	return v, nil
}

func readValue(dec *jsontext.Decoder) (*value, error) {
	if dec.PeekKind() != '{' {
		raw, err := dec.ReadValue()
		if err != nil {
			return nil, err
		}
		return &value{raw: raw.Clone()}, nil
	}
	if _, err := dec.ReadToken(); err != nil {
		return nil, err
	}
	v := &value{object: true}
	for dec.PeekKind() != '}' {
		name, err := dec.ReadToken()
		if err != nil {
			return nil, err
		}
		key := name.String()
		child, err := readValue(dec)
		if err != nil {
			return nil, err
		}
		v.members = append(v.members, member{key, child})
	}
	_, err := dec.ReadToken()
	return v, err
}

func (v *value) get(key string) *value {
	if v == nil || !v.object {
		return nil
	}
	for _, m := range v.members {
		if m.key == key {
			return m.value
		}
	}
	return nil
}

func (v *value) encode(buf *bytes.Buffer) {
	if !v.object {
		buf.Write(v.raw)
		return
	}
	buf.WriteByte('{')
	for i, m := range v.members {
		if i > 0 {
			buf.WriteByte(',')
		}
		quoted, _ := jsontext.AppendQuote(nil, m.key)
		buf.Write(quoted)
		buf.WriteByte(':')
		m.value.encode(buf)
	}
	buf.WriteByte('}')
}

// canonical is the value with sorted keys and without whitespace, so formatting does not count
// as a change while true and 1 still differ. Numbers stay as written: read as float64,
// 9007199254740992 and 9007199254740993 would be equal.
func (v *value) canonical() string {
	var buf bytes.Buffer
	v.encode(&buf)
	out := jsontext.Value(buf.Bytes())
	if err := out.Canonicalize(jsontext.CanonicalizeRawInts(false), jsontext.CanonicalizeRawFloats(false)); err != nil {
		return buf.String()
	}
	return string(out)
}

// equal compares two values that may be missing.
func equal(a, b *value) bool {
	if a == nil || b == nil {
		return a == b
	}
	return a.canonical() == b.canonical()
}

// format writes a value with two-space indentation and a final newline.
func (v *value) format() string {
	var buf bytes.Buffer
	v.encode(&buf)
	out := jsontext.Value(buf.Bytes())
	if err := out.Indent(jsontext.WithIndent("  ")); err != nil {
		return buf.String() + "\n"
	}
	return string(out) + "\n"
}

// merge combines the live file with the new rendering, key by key, against the base. A key only
// the app changed keeps the app's value, a key only the template changed takes the template's,
// and a key both changed keeps the app's value and is returned as a conflict.
func merge(base, live, rendered *value, path string) (*value, []string) {
	if base != nil && live != nil && rendered != nil && base.object && live.object && rendered.object {
		merged := &value{object: true}
		var conflicts []string
		seen := map[string]bool{}
		for _, source := range []*value{live, rendered, base} {
			for _, m := range source.members {
				if seen[m.key] {
					continue
				}
				seen[m.key] = true
				child, sub := merge(base.get(m.key), live.get(m.key), rendered.get(m.key), join(path, m.key))
				conflicts = append(conflicts, sub...)
				if child != nil {
					merged.members = append(merged.members, member{m.key, child})
				}
			}
		}
		return merged, conflicts
	}
	switch {
	case equal(live, base):
		return rendered, nil
	case equal(rendered, base), equal(rendered, live):
		return live, nil
	}
	return live, []string{path}
}

func join(path, key string) string {
	if path == "" {
		return key
	}
	return path + "." + key
}
