package doc

import (
	"maps"
	"path/filepath"
	"slices"
	"testing"

	"github.com/pelletier/go-toml/v2"
)

func FuzzTOML(f *testing.F) {
	fuzzFormat(f, TOML, "[[rules]]\nname = \"a\"\n[rules.sub]\nk = 1\n[[rules]]\nname = \"b\"\n[other]\nx = 1\n", "x = 1\n[[a.b]]\nc = 1\n[a]\nd = 2\n")
}

func TestTOMLRefuses(t *testing.T) {
	t.Parallel()
	refuses(t, TOML, "", Change{Path{"a"}, &Value{Kind: Null, Text: "null"}})
	refuses(t, TOML, "a = 1\n", Change{Path{"a", "b"}, text("x")})
	refuses(t, TOML, "[[a]]\nb = 1\n", Change{Path{"a", "b"}, text("x")})
	refuses(t, TOML, "[a]\nb = 1\n", Change{Path{"a"}, text("x")})
	broken(t, TOML, "a = ", "a = 1\na = 2\n", "[a]\n[a]\n")
}

// TestTOMLAgrees checks the tree against go-toml's own decoder.
func TestTOMLAgrees(t *testing.T) {
	t.Parallel()
	inputs, err := filepath.Glob(filepath.Join("testdata", "toml", "*.toml"))
	if err != nil {
		t.Fatal(err)
	}
	inputs = append(inputs, "")
	for _, input := range inputs {
		data := []byte(`a = 0x10
b = 1_000.5
c = 1979-05-27T07:32:00Z
d = """multi
line"""
e = 'C:\path'
f = [[1, 2], { x = "y" }]
g.h.i = true

[t]
"quoted key" = -3

[[arr]]
k = 1
[arr.sub]
m = 2
[[arr]]
k = 2
`)
		if input != "" {
			data = readFile(t, input)
		}
		tree, err := Parse(TOML, data)
		if err != nil {
			t.Fatalf("Parse %s: %v", input, err)
		}
		var decoded map[string]any
		if err := toml.Unmarshal(data, &decoded); err != nil {
			t.Fatal(err)
		}
		if got := plain(t, tree); !equalPlain(got, decoded) {
			t.Errorf("%s: Parse gives\n%v\ngo-toml decodes\n%v", input, got, decoded)
		}
	}
}

// plain turns a tree into the values go-toml decodes to.
func plain(t *testing.T, v *Value) any {
	t.Helper()
	switch v.Kind {
	case Object:
		out := map[string]any{}
		for _, m := range v.Members {
			out[m.Key] = plain(t, m.Value)
		}
		return out
	case Array:
		out := make([]any, len(v.Items))
		for i, item := range v.Items {
			out[i] = plain(t, item)
		}
		return out
	case Integer, Float, Bool:
		var out map[string]any
		if err := toml.Unmarshal([]byte("v = "+v.Text), &out); err != nil {
			t.Fatal(err)
		}
		return out["v"]
	case Datetime:
		return "datetime"
	case String, Null:
	}
	return v.Text
}

func equalPlain(a, b any) bool {
	switch x := a.(type) {
	case map[string]any:
		y, ok := b.(map[string]any)
		return ok && maps.EqualFunc(x, y, equalPlain)
	case []any:
		y, ok := b.([]any)
		return ok && slices.EqualFunc(x, y, equalPlain)
	case string:
		if x == "datetime" {
			_, isString := b.(string)
			return !isString
		}
	}
	return a == b
}

// TestTOMLKeysThatLookAlikeStayApart edits a key holding a NUL beside a.b, and the root beside a
// table named "".
func TestTOMLKeysThatLookAlikeStayApart(t *testing.T) {
	t.Parallel()
	five := &Value{Kind: Integer, Text: "5"}
	cases := []struct {
		data   string
		change Change
		want   string
	}{
		{"\"a\\u0000b\" = 1\n[a]\nb = 2\n", Change{Path{"a\x00b"}, five}, "\"a\\u0000b\" = 5\n[a]\nb = 2\n"},
		{"a = 1\n[\"\"]\nb = 2\n", Change{Path{"c"}, five}, "a = 1\nc = 5\n[\"\"]\nb = 2\n"},
	}
	for _, c := range cases {
		if out, err := Edit(TOML, []byte(c.data), []Change{c.change}); err != nil || string(out) != c.want {
			t.Errorf("Edit(%q, %s) = %q, %v; want %q", c.data, c.change.Path, out, err, c.want)
		}
	}
}

// TestTOMLArrayOfTablesReplacedWhole removes and replaces an array of [[tables]], with the tables
// under it, and keeps everything around it.
func TestTOMLArrayOfTablesReplacedWhole(t *testing.T) {
	t.Parallel()
	data := []byte("top = 1\n\n[[rules]]\nname = \"a\" # first\n\n[rules.sub]\nk = 1\n\n# about b\n[[rules]]\nname = \"b\"\n\n# about other\n[other]\nx = 1\n")
	rest := "\n# about other\n[other]\nx = 1\n"
	cases := []struct {
		value *Value
		want  string
	}{
		{nil, "top = 1\n" + rest},
		{mustJSON(t, `[{"name": "c", "n": {"k": [1, 2]}}]`), "top = 1\nrules = [{ name = \"c\", n = { k = [1, 2] } }]\n" + rest},
	}
	for _, c := range cases {
		out := checkEdit(t, TOML, data, []Change{{Path{"rules"}, c.value}})
		if string(out) != c.want {
			t.Errorf("Edit to %s wrote %q, want %q", show(c.value), out, c.want)
		}
		var decoded map[string]any
		if err := toml.Unmarshal(out, &decoded); err != nil {
			t.Fatal(err)
		}
		tree, err := Parse(TOML, out)
		if err != nil {
			t.Fatal(err)
		}
		if got := plain(t, tree); !equalPlain(got, decoded) {
			t.Errorf("Parse gives\n%v\ngo-toml decodes\n%v", got, decoded)
		}
	}
}

// TestTOMLArrayOfTablesKeepsFooterComment removes the last array of tables of a file and keeps the
// comment lines that follow its last key.
func TestTOMLArrayOfTablesKeepsFooterComment(t *testing.T) {
	t.Parallel()
	data := []byte("top = 1\n\n[[rules]]\nname = \"a\"\n\n# footer\n")
	if out := checkEdit(t, TOML, data, []Change{{Path{"rules"}, nil}}); string(out) != "top = 1\n\n# footer\n" {
		t.Errorf("Edit wrote %q", out)
	}
}

func TestTOMLLeafReplacingHeaderKeepsCommentAndLineEnding(t *testing.T) {
	t.Parallel()
	got, err := Edit(TOML, []byte("[x] # keep  \r\n"), []Change{{Path: Path{"x"}, Value: &Value{Kind: Integer, Text: "1"}}})
	if want := "# keep  \r\nx = 1\r\n"; err != nil || string(got) != want {
		t.Errorf("Edit = %q, %v; want %q", got, err, want)
	}
}

func TestTOMLArrayOfTablesReplacedInAFileOfOnlyThemKeepsLineEnding(t *testing.T) {
	t.Parallel()
	value := &Value{Kind: Array, Items: []*Value{{Kind: Object, Members: []Member{{"name", &Value{Kind: String, Text: "b"}}}}}}
	got, err := Edit(TOML, []byte("[[rules]]\r\nname = \"a\"\r\n"), []Change{{Path{"rules"}, value}})
	if want := "rules = [{ name = \"b\" }]\r\n"; err != nil || string(got) != want {
		t.Errorf("Edit = %q, %v; want %q", got, err, want)
	}
}

func FuzzTOMLGiveBack(f *testing.F) {
	fuzzGiveBack(f, TOML, "a = 0x10 # hex\r\n[t]\r\nb = 1979-05-27\r\nc = { d = 1.5, e = true }\r\n", "x = 1\n[[a.b]]\nc = 1\n[a]\nd = 2\n")
}
