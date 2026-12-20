package doc

import (
	"bytes"
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"io"
	"strings"
)

// FromJSON reads a JSON value, such as the desired values of a plan or a value of a record.
func FromJSON(data []byte) (*Value, error) {
	dec := jsontext.NewDecoder(bytes.NewReader(data))
	v, err := readJSON(dec)
	if err != nil {
		return nil, fmt.Errorf("parse json: %w", err)
	}
	if _, err := dec.ReadToken(); !errors.Is(err, io.EOF) {
		return nil, errors.New("parse json: text after the value")
	}
	return v, nil
}

// MarshalJSON writes the value as JSON. Numbers stay as written where JSON allows it.
func (v *Value) MarshalJSON() ([]byte, error) {
	var buf bytes.Buffer
	if err := writeJSON(&buf, v); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

type jsonCodec struct{}

func (jsonCodec) parse(data []byte) (*Value, error) {
	if len(bytes.TrimSpace(data)) == 0 {
		return newObject(), nil
	}
	v, err := FromJSON(data)
	if err != nil {
		return nil, err
	}
	if v.Kind != Object {
		return nil, errNotObject
	}
	return v, nil
}

// apply writes the whole file again with two-space indentation and the file's line ending, as
// aqt-rig always wrote JSON: member order is kept and a new key goes after the existing ones.
func (c jsonCodec) apply(data []byte, change Change) ([]byte, error) {
	tree, err := c.parse(data)
	if err != nil {
		return nil, err
	}
	if change.Value == nil {
		remove(tree, change.Path)
	} else if err := set(tree, change.Path, change.Value); err != nil {
		return nil, err
	}
	compact, err := tree.MarshalJSON()
	if err != nil {
		return nil, err
	}
	out := jsontext.Value(compact)
	if err := out.Indent(jsontext.WithIndent("  ")); err != nil {
		return nil, err
	}
	return []byte(lineBreaks(data, string(out)+"\n")), nil
}

func readJSON(dec *jsontext.Decoder) (*Value, error) {
	if kind := dec.PeekKind(); kind == '{' || kind == '[' {
		return readJSONContainer(dec, kind)
	}
	tok, err := dec.ReadToken()
	if err != nil {
		return nil, err
	}
	switch tok.Kind() {
	case jsontext.KindString:
		return &Value{Kind: String, Text: tok.String()}, nil
	case jsontext.KindNumber:
		text := tok.String()
		kind := Integer
		if strings.ContainsAny(text, ".eE") {
			kind = Float
		}
		return &Value{Kind: kind, Text: text, NumberOffset: int(dec.InputOffset()) - len(text)}, nil
	case jsontext.KindTrue, jsontext.KindFalse:
		return &Value{Kind: Bool, Text: tok.String()}, nil
	case jsontext.KindNull:
		return &Value{Kind: Null, Text: "null"}, nil
	case jsontext.KindInvalid, jsontext.KindBeginObject, jsontext.KindEndObject, jsontext.KindBeginArray, jsontext.KindEndArray:
	}
	return nil, fmt.Errorf("unexpected JSON token %s", tok.Kind())
}

func readJSONContainer(dec *jsontext.Decoder, kind jsontext.Kind) (*Value, error) {
	if _, err := dec.ReadToken(); err != nil {
		return nil, err
	}
	v, end := &Value{Kind: Array}, jsontext.Kind(']')
	if kind == '{' {
		v.Kind, end = Object, '}'
	}
	for dec.PeekKind() != end {
		key := ""
		if v.Kind == Object {
			name, err := dec.ReadToken()
			if err != nil {
				return nil, err
			}
			key = name.String()
		}
		child, err := readJSON(dec)
		if err != nil {
			return nil, err
		}
		if v.Kind == Object {
			v.Members = append(v.Members, Member{key, child})
		} else {
			v.Items = append(v.Items, child)
		}
	}
	_, err := dec.ReadToken()
	return v, err
}

func writeJSON(buf *bytes.Buffer, v *Value) error {
	switch v.Kind {
	case Object:
		buf.WriteByte('{')
		for i, m := range v.Members {
			if i > 0 {
				buf.WriteByte(',')
			}
			if err := writeJSONString(buf, m.Key); err != nil {
				return err
			}
			buf.WriteByte(':')
			if err := writeJSON(buf, m.Value); err != nil {
				return err
			}
		}
		buf.WriteByte('}')
	case Array:
		buf.WriteByte('[')
		for i, item := range v.Items {
			if i > 0 {
				buf.WriteByte(',')
			}
			if err := writeJSON(buf, item); err != nil {
				return err
			}
		}
		buf.WriteByte(']')
	case String, Datetime:
		return writeJSONString(buf, v.Text)
	case Integer, Float:
		return writeJSONNumber(buf, v)
	case Bool, Null:
		buf.WriteString(v.Text)
	}
	return nil
}

func writeJSONString(buf *bytes.Buffer, s string) error {
	quoted, err := jsontext.AppendQuote(nil, s)
	buf.Write(quoted)
	return err
}

// writeJSONNumber writes a number as it was written when JSON allows that. A TOML integer such
// as 0x10 becomes decimal; a float JSON has no form for, such as inf, is an error.
func writeJSONNumber(buf *bytes.Buffer, v *Value) error {
	text := strings.TrimPrefix(strings.ReplaceAll(v.Text, "_", ""), "+")
	if v.Kind == Integer {
		if n, ok := integer(v.Text); ok {
			text = n.String()
		}
		if jsontext.Value(v.Text).IsValid() {
			text = v.Text
		}
	}
	if !jsontext.Value(text).IsValid() {
		return fmt.Errorf("%s has no JSON form", v.Text)
	}
	buf.WriteString(text)
	return nil
}
