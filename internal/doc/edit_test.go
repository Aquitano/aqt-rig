package doc

import (
	"bytes"
	"encoding/json"
	"flag"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

var update = flag.Bool("update", false, "write the golden files from the current output")

// formats lists the formats with a folder in testdata.
func formats(t *testing.T) []Format {
	t.Helper()
	entries, err := os.ReadDir("testdata")
	if err != nil {
		t.Fatal(err)
	}
	var out []Format
	for _, e := range entries {
		if e.IsDir() && e.Name() != "fuzz" {
			out = append(out, Format(e.Name()))
		}
	}
	return out
}

// TestGolden edits each testdata/<format>/<case>.in with <case>.changes.json and compares the
// result with <case>.want.
func TestGolden(t *testing.T) {
	t.Parallel()
	for _, format := range formats(t) {
		ext := "." + string(format)
		inputs, err := filepath.Glob(filepath.Join("testdata", string(format), "*.in"+ext))
		if err != nil || len(inputs) == 0 {
			t.Fatalf("no golden inputs for %s: %v", format, err)
		}
		for _, input := range inputs {
			name := strings.TrimSuffix(filepath.Base(input), ".in"+ext)
			t.Run(string(format)+"/"+name, func(t *testing.T) {
				t.Parallel()
				data := readFile(t, input)
				changes := readChanges(t, filepath.Join("testdata", string(format), name+".changes.json"))
				got := checkEdit(t, format, data, changes)
				wantPath := filepath.Join("testdata", string(format), name+".want"+ext)
				if *update {
					if err := os.WriteFile(wantPath, got, 0o600); err != nil {
						t.Fatal(err)
					}
				}
				if want := readFile(t, wantPath); !bytes.Equal(got, want) {
					t.Errorf("Edit wrote\n%s\nwant\n%s", got, want)
				}
				if again, err := Edit(format, data, nil); err != nil || !bytes.Equal(again, data) {
					t.Errorf("Edit with no changes changed the file: %v", err)
				}
				if again, err := Edit(format, got, changes); err != nil || !bytes.Equal(again, got) {
					t.Errorf("Edit with the same changes again changed the file: %v\n%s", err, again)
				}
			})
		}
	}
}

// checkEdit edits data and checks that Parse of the result shows each change and every other
// leaf as it was.
func checkEdit(t *testing.T, format Format, data []byte, changes []Change) []byte {
	t.Helper()
	before, err := Parse(format, data)
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	out, err := Edit(format, data, changes)
	if err != nil {
		t.Fatalf("Edit: %v", err)
	}
	after, err := Parse(format, out)
	if err != nil {
		t.Fatalf("Parse of the edited file: %v\n%s", err, out)
	}
	want := clone(before)
	for _, c := range changes {
		if v := InFormat(format, c.Value); v == nil {
			remove(format, want, c.Path)
		} else if err := set(format, want, c.Path, v); err != nil {
			t.Fatalf("set %s in the expected tree: %v", c.Path, err)
		}
	}
	got, expected := leafMap(format, after), leafMap(format, want)
	for path, v := range expected {
		if !Equal(got[path], v) {
			t.Errorf("after Edit %s = %s, want %s\n%s", path, show(got[path]), show(v), out)
		}
	}
	for path := range got {
		if _, ok := expected[path]; !ok {
			t.Errorf("after Edit %s is there, want it absent\n%s", path, out)
		}
	}
	return out
}

func leafMap(format Format, v *Value) map[string]*Value {
	out := map[string]*Value{}
	for _, l := range Leaves(v) {
		out[canonical(format, l.Path)] = l.Value
	}
	return out
}

func show(v *Value) string {
	if v == nil {
		return "absent"
	}
	out, err := v.MarshalJSON()
	if err != nil {
		return err.Error()
	}
	return string(out)
}

func readFile(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func readChanges(t *testing.T, path string) []Change {
	t.Helper()
	var raw []struct {
		Path  Path            `json:"path"`
		Value json.RawMessage `json:"value"`
	}
	if err := json.Unmarshal(readFile(t, path), &raw); err != nil {
		t.Fatal(err)
	}
	changes := make([]Change, len(raw))
	for i, r := range raw {
		changes[i].Path = r.Path
		if r.Value != nil {
			changes[i].Value = mustJSON(t, string(r.Value))
		}
	}
	return changes
}

func mustJSON(t *testing.T, text string) *Value {
	t.Helper()
	v, err := FromJSON([]byte(text))
	if err != nil {
		t.Fatalf("FromJSON(%s): %v", text, err)
	}
	return v
}

func TestEmptyFileIsAnEmptyObject(t *testing.T) {
	t.Parallel()
	for _, format := range formats(t) {
		v, err := Parse(format, nil)
		if err != nil || v.Kind != Object || len(v.Members) != 0 {
			t.Errorf("Parse(%s, nothing) = %s, %v; want an empty object", format, show(v), err)
		}
	}
}

// refuses checks that Edit fails on a change the format cannot hold.
func refuses(t *testing.T, format Format, data string, change Change) {
	t.Helper()
	if out, err := Edit(format, []byte(data), []Change{change}); err == nil {
		t.Errorf("Edit(%q, %s) wrote %q, want an error", data, change.Path, out)
	}
}

// broken checks that Parse fails on files that do not parse.
func broken(t *testing.T, format Format, inputs ...string) {
	t.Helper()
	for _, input := range inputs {
		if v, err := Parse(format, []byte(input)); err == nil {
			t.Errorf("Parse(%q) = %s, want an error", input, show(v))
		}
	}
}

func text(s string) *Value { return &Value{Kind: String, Text: s} }

// fuzzFormat checks that Edit leaves a file as it was when every change sets what the file
// holds, and that a removal, a new value and a new leaf show in Parse with every other leaf
// unchanged.
func fuzzFormat(f *testing.F, format Format, seeds ...string) {
	f.Helper()
	inputs, err := filepath.Glob(filepath.Join("testdata", string(format), "*."+string(format)))
	if err != nil {
		f.Fatal(err)
	}
	for _, input := range inputs {
		data, err := os.ReadFile(input)
		if err != nil {
			f.Fatal(err)
		}
		f.Add(data)
	}
	for _, seed := range seeds {
		f.Add([]byte(seed))
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		tree, err := Parse(format, data)
		if err != nil {
			return
		}
		all := Leaves(tree)
		same := make([]Change, len(all))
		for i, l := range all {
			same[i] = Change(l)
		}
		if out, err := Edit(format, data, same); err != nil || !bytes.Equal(out, data) {
			t.Fatalf("Edit with every leaf as it is: %v\n%q\nwant\n%q", err, out, data)
		}
		var changes []Change
		if len(all) > 0 {
			changes = append(changes, Change{all[0].Path, nil})
		}
		if len(all) > 1 {
			changes = append(changes, Change{all[len(all)-1].Path, text("fuzz value")})
		}
		if _, state := lookup(format, tree, Path{"zzfuzz", "k"}); state == absent {
			changes = append(changes, Change{Path{"zzfuzz", "k"}, text("new")})
		}
		checkEdit(t, format, data, changes)
	})
}

// TestHeaderWithCommentStays removes the last key under a header that carries a comment, or has
// one on a line under it, and the header stays. A header with no comment goes with its last key,
// and the comment above the next header stays with that header.
func TestHeaderWithCommentStays(t *testing.T) {
	t.Parallel()
	cases := []struct {
		format     Format
		data, want string
	}{
		{TOML, "a = 1\n[prefs] # keep this\nx = 1\n", "a = 1\n[prefs] # keep this\n"},
		{TOML, "a = 1\n[prefs]\n  # keep this\nx = 1\n", "a = 1\n[prefs]\n  # keep this\n"},
		{TOML, "a = 1\n[prefs]\nx = 1\n", "a = 1\n"},
		{TOML, "[prefs]\nx = 1\n# about u\n[u]\nb = 2\n", "# about u\n[u]\nb = 2\n"},
		{TOML, "[prefs]\nx = 1\n\n# about u\n[u]\nb = 2\n", "# about u\n[u]\nb = 2\n"},
	}
	for _, c := range cases {
		if out, err := Edit(c.format, []byte(c.data), []Change{{Path{"prefs", "x"}, nil}}); err != nil || string(out) != c.want {
			t.Errorf("Edit(%s, %q) = %q, %v; want %q", c.format, c.data, out, err, c.want)
		}
	}
}

func TestEditRefusesWhatIsNotALeaf(t *testing.T) {
	t.Parallel()
	for _, format := range formats(t) {
		refuses(t, format, "", Change{Value: &Value{Kind: String, Text: "x"}})
		refuses(t, format, "", Change{Path: Path{"a", "b"}, Value: &Value{Kind: Array, Items: []*Value{nil}}})
	}
}

// fuzzGiveBack sets one leaf of a file to another value and then gives back the value the file
// held, and adds a new leaf and then removes it. Each time the file holds its keys again, a JSON
// file in their order. A TOML edit that changed only the text of a scalar gives the file back byte for byte, and
// no edit adds a bare line feed to a file whose lines end in CRLF.
func fuzzGiveBack(f *testing.F, format Format, seeds ...string) {
	f.Helper()
	inputs, err := filepath.Glob(filepath.Join("testdata", string(format), "*."+string(format)))
	if err != nil {
		f.Fatal(err)
	}
	for _, input := range inputs {
		data, err := os.ReadFile(input)
		if err != nil {
			f.Fatal(err)
		}
		f.Add(data, uint8(0))
	}
	for _, seed := range seeds {
		f.Add([]byte(seed), uint8(1))
	}
	f.Fuzz(func(t *testing.T, data []byte, pick uint8) {
		tree, err := Parse(format, data)
		if err != nil {
			return
		}
		roundTrip := func(name string, there, back []Change) {
			t.Helper()
			changed, err := Edit(format, data, there)
			if err != nil {
				t.Fatalf("%s: Edit: %v", name, err)
			}
			if crlfOnly(data) && !crlfOnly(changed) {
				t.Fatalf("%s: Edit added a bare line feed to a CRLF file\n%q\n%q", name, data, changed)
			}
			given, err := Edit(format, changed, back)
			if err != nil {
				t.Fatalf("%s: give back: %v\n%q", name, err, changed)
			}
			after, err := Parse(format, given)
			if err != nil {
				t.Fatalf("%s: Parse of the file given back: %v\n%q", name, err, given)
			}
			if !Equal(after, tree) || format == JSON && show(after) != show(tree) {
				t.Fatalf("%s: given back holds\n%s\nwant\n%s\n%q", name, show(after), show(tree), given)
			}
			if format == TOML && len(there) == 1 && there[0].Value != nil && back[0].Value != nil &&
				scalarTextOnly(data, changed, back[0].Value) && !bytes.Equal(given, data) {
				t.Fatalf("%s: a changed scalar given back wrote\n%q\nwant\n%q", name, given, data)
			}
		}
		if all := Leaves(tree); len(all) > 0 {
			l := all[int(pick)%len(all)]
			roundTrip("set "+l.Path.String(), []Change{{l.Path, text("fuzz value")}}, []Change{{l.Path, l.Value}})
		}
		if _, state := lookup(format, tree, Path{"zzfuzz", "k"}); state == absent {
			path := Path{"zzfuzz", "k"}
			roundTrip("add", []Change{{path, text("new")}}, []Change{{path, nil}})
		}
	})
}

func crlfOnly(data []byte) bool {
	return bytes.Contains(data, []byte("\r\n")) && bytes.Count(data, []byte("\n")) == bytes.Count(data, []byte("\r\n"))
}

// scalarTextOnly says whether changed differs from data only in one quoted "fuzz value" where data
// holds a number, boolean or date.
func scalarTextOnly(data, changed []byte, was *Value) bool {
	switch was.Kind {
	case Integer, Float, Bool, Datetime:
	case Object, Array, String, Null:
		return false
	}
	prefix := 0
	for prefix < len(data) && prefix < len(changed) && data[prefix] == changed[prefix] {
		prefix++
	}
	suffix := 0
	for suffix < len(data)-prefix && suffix < len(changed)-prefix && data[len(data)-1-suffix] == changed[len(changed)-1-suffix] {
		suffix++
	}
	middle := string(changed[prefix : len(changed)-suffix])
	return strings.Replace(middle, `"fuzz value"`, was.Text, 1) == string(data[prefix:len(data)-suffix])
}

// A file an editor on Windows saved with a byte order mark is read, and an edit keeps the mark.
func TestAByteOrderMarkIsReadAndKept(t *testing.T) {
	t.Parallel()
	cases := map[Format]struct{ data, want string }{
		JSON: {"\uFEFF{\n  \"a\": 1\n}\n", "\uFEFF{\n  \"a\": 1,\n  \"b\": \"x\"\n}\n"},
		TOML: {"\uFEFFa = 1\n", "\uFEFFa = 1\nb = \"x\"\n"},
	}
	for format, c := range cases {
		if v, err := Parse(format, []byte(c.data)); err != nil || len(Leaves(v)) != 1 {
			t.Errorf("Parse(%s, %q) = %s, %v", format, c.data, show(v), err)
		}
		if out, err := Edit(format, []byte(c.data), []Change{{Path{"b"}, text("x")}}); err != nil || string(out) != c.want {
			t.Errorf("Edit(%s, %q) = %q, %v; want %q", format, c.data, out, err, c.want)
		}
	}
}
