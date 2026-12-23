package doc

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

// question is a file with changes to it, or, without a format, desired values as JSON. Data is hex,
// since a file can hold any bytes.
type question struct {
	Format  Format           `json:"format"`
	Data    string           `json:"data"`
	Changes []questionChange `json:"changes"`
	Other   string           `json:"other"`
}

type questionChange struct {
	Path  Path            `json:"path"`
	Value json.RawMessage `json:"value"`
}

type answer struct {
	Error   string          `json:"error"`
	Tree    json.RawMessage `json:"tree"`
	Numbers []int           `json:"numbers"`
	JSON    *string         `json:"json"`

	Edited    *string           `json:"edited"`
	EditError string            `json:"edit_error"`
	Looks     []look            `json:"looks"`
	Applied   []json.RawMessage `json:"applied"`

	Checks    map[Format]string `json:"checks"`
	INI       *string           `json:"ini"`
	Gitconfig *string           `json:"gitconfig"`
	Leaves    []leafAnswer      `json:"leaves"`
	Equal     bool              `json:"equal"`
}

type look struct {
	Value   json.RawMessage `json:"value"`
	Blocked bool            `json:"blocked"`
}

type leafAnswer struct {
	Path     Path                       `json:"path"`
	Is       map[Format]json.RawMessage `json:"is"`
	Overlaps map[Format][]bool          `json:"overlaps"`
	SameLeaf map[Format][]bool          `json:"same_leaf"`
}

// TestOracleDoc answers what the Rust documents have to match.
func TestOracleDoc(t *testing.T) {
	dir := os.Getenv("AQT_RIG_ORACLE")
	if dir == "" {
		t.Skip("cargo test runs this")
	}
	in, err := os.ReadFile(filepath.Join(dir, "in"))
	if err != nil {
		t.Fatal(err)
	}
	var questions []question
	if err := json.Unmarshal(in, &questions); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	encode := json.NewEncoder(&out)
	for _, q := range questions {
		if err := encode.Encode(q.ask(t)); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(dir, "out"), out.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
}

func (q question) ask(t *testing.T) answer {
	t.Helper()
	data, err := hex.DecodeString(q.Data)
	if err != nil {
		t.Fatal(err)
	}
	var tree *Value
	if q.Format == "" {
		tree, err = FromJSON(data)
	} else {
		tree, err = Parse(q.Format, data)
	}
	if err != nil {
		return answer{Error: err.Error()}
	}
	out := answer{Tree: typedOrNull(t, tree), Numbers: offsets(tree)}
	if text, err := tree.MarshalJSON(); err == nil {
		out.JSON = new(string(text))
	}
	if q.Format == "" {
		q.desired(t, tree, &out)
	} else {
		q.edits(t, data, tree, &out)
	}
	return out
}

func (q question) edits(t *testing.T, data []byte, tree *Value, out *answer) {
	t.Helper()
	changes := make([]Change, len(q.Changes))
	applied := clone(tree)
	for i, c := range q.Changes {
		changes[i].Path = c.Path
		if string(c.Value) != "null" {
			value, err := UnmarshalTyped(c.Value)
			if err != nil {
				t.Fatal(err)
			}
			changes[i].Value = value
		}
		value, blocked := Look(tree, c.Path)
		out.Looks = append(out.Looks, look{typedOrNull(t, value), blocked})
		if len(c.Path) > 0 {
			changes[i].Apply(applied)
		}
		out.Applied = append(out.Applied, typedOrNull(t, applied))
	}
	edited, err := Edit(q.Format, data, changes)
	if err != nil {
		out.EditError = err.Error()
		return
	}
	out.Edited = new(hex.EncodeToString(edited))
}

func (q question) desired(t *testing.T, tree *Value, out *answer) {
	t.Helper()
	out.Checks = map[Format]string{}
	for _, format := range []Format{JSON, TOML, INI, Gitconfig} {
		if err := Check(format, tree); err != nil {
			out.Checks[format] = err.Error()
		}
	}
	leaves := Leaves(tree)
	if text, err := WriteINI(leaves); err == nil {
		out.INI = new(string(text))
	}
	if text, err := WriteGitconfig(leaves); err == nil {
		out.Gitconfig = new(string(text))
	}
	for _, l := range leaves {
		a := leafAnswer{l.Path, map[Format]json.RawMessage{}, map[Format][]bool{}, map[Format][]bool{}}
		for _, format := range []Format{JSON, INI, Gitconfig} {
			a.Is[format] = typedOrNull(t, InFormat(format, l.Value))
			for _, other := range leaves {
				a.Overlaps[format] = append(a.Overlaps[format], Overlaps(format, l.Path, other.Path))
				a.SameLeaf[format] = append(a.SameLeaf[format], SameLeaf(format, l.Path, other.Path))
			}
		}
		out.Leaves = append(out.Leaves, a)
	}
	other, err := FromJSON([]byte(q.Other))
	out.Equal = err == nil && Equal(tree, other)
}

func typedOrNull(t *testing.T, v *Value) json.RawMessage {
	t.Helper()
	if v == nil {
		return json.RawMessage("null")
	}
	out, err := MarshalTyped(v)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func offsets(v *Value) []int {
	var out []int
	if v.Kind == Integer || v.Kind == Float {
		out = append(out, v.NumberOffset)
	}
	for _, item := range v.Items {
		out = append(out, offsets(item)...)
	}
	for _, m := range v.Members {
		out = append(out, offsets(m.Value)...)
	}
	return out
}

// TestOracleBytes answers the typed form of text of any bytes, each item in hex.
func TestOracleBytes(t *testing.T) {
	dir := os.Getenv("AQT_RIG_ORACLE")
	if dir == "" {
		t.Skip("cargo test runs this")
	}
	in, err := os.ReadFile(filepath.Join(dir, "in"))
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	for line := range bytes.Lines(in) {
		data, err := hex.DecodeString(string(bytes.TrimSpace(line)))
		if err != nil {
			t.Fatal(err)
		}
		out.Write(typedOrNull(t, &Value{Kind: String, Text: string(data)}))
		out.WriteByte('\n')
	}
	if err := os.WriteFile(filepath.Join(dir, "out"), out.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
}

// TestOracleEqual says which pairs of typed values are equal.
func TestOracleEqual(t *testing.T) {
	dir := os.Getenv("AQT_RIG_ORACLE")
	if dir == "" {
		t.Skip("cargo test runs this")
	}
	in, err := os.ReadFile(filepath.Join(dir, "in"))
	if err != nil {
		t.Fatal(err)
	}
	var pairs [][2]json.RawMessage
	if err := json.Unmarshal(in, &pairs); err != nil {
		t.Fatal(err)
	}
	equal := make([]bool, 0, len(pairs))
	for _, pair := range pairs {
		a, errA := UnmarshalTyped(pair[0])
		b, errB := UnmarshalTyped(pair[1])
		if err := errors.Join(errA, errB); err != nil {
			t.Fatal(err)
		}
		equal = append(equal, Equal(a, b))
	}
	out, err := json.Marshal(equal)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "out"), out, 0o600); err != nil {
		t.Fatal(err)
	}
}
