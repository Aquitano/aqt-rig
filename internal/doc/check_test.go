package doc

import (
	"errors"
	"testing"
)

func TestCheck(t *testing.T) {
	t.Parallel()
	cases := []struct {
		format  Format
		desired string
		want    error
	}{
		{Gitconfig, `{"core": {"editor": "vim", "n": 1}, "gpg": {"ssh": {"k": "x"}}, "c": {"h": ["a", ""]}}`, nil},
		{Gitconfig, `{"core": "vim"}`, errGitPath},
		{Gitconfig, `{"a": {"b": {"c": {"d": "x"}}}}`, errGitPath},
		{Gitconfig, `{"credential": {"helper": [{"foo": "bar"}]}}`, errGitValue},
		{INI, `{"registry": "x", "s": {"k": true}}`, nil},
		{INI, `{"s": {"t": {"k": "x"}}}`, errINIDepth},
		{INI, `{"k": ["x"]}`, errINIList},
		{TOML, `{"a": [{"b": 1}], "c": {"d": "x"}}`, nil},
		{TOML, `{"a": [{"b": null}]}`, errTOMLNull},
		{TOML, `{"a": 9223372036854775807, "b": -9223372036854775808}`, nil},
		{TOML, `{"a": {"b": [9223372036854776000]}}`, errTOMLInteger},
		{JSON, `{"a": 9223372036854776000}`, nil},
		{JSON, `{"a": null}`, nil},
	}
	for _, c := range cases {
		if err := Check(c.format, mustJSON(t, c.desired)); !errors.Is(err, c.want) {
			t.Errorf("Check(%s, %s) = %v, want %v", c.format, c.desired, err, c.want)
		}
	}
}

// TestCheckRefusesNamesAFormatCannotWrite: what WriteINI and WriteGitconfig cannot write, Check
// refuses at build. Git takes a section of letters, digits and -, and a variable of those that
// starts with a letter, as git config --file f a_b.c x shows; npm ends a key at the first = and a
// line at a line break.
func TestCheckRefusesNamesAFormatCannotWrite(t *testing.T) {
	t.Parallel()
	cases := []struct {
		format Format
		path   Path
		want   error
	}{
		{INI, Path{"a=b"}, errINIKey},
		{INI, Path{""}, errINIKey},
		{INI, Path{"a\nb"}, errINIKey},
		{INI, Path{"s]", "k"}, errINIKey},
		{INI, Path{"a.b", "k"}, errINIKey},
		{INI, Path{"s", "a=b"}, errINIKey},
		{INI, Path{"a[]"}, errINIKey},
		{Gitconfig, Path{"a_b", "c"}, errGitName},
		{Gitconfig, Path{"a.b", "c"}, errGitName},
		{Gitconfig, Path{"a", "1b"}, errGitName},
		{Gitconfig, Path{"a", "b_c"}, errGitName},
		{Gitconfig, Path{"a", "x\ny", "v"}, errGitName},
	}
	writers := map[Format]func([]Leaf) ([]byte, error){INI: WriteINI, Gitconfig: WriteGitconfig}
	for _, c := range cases {
		desired := newObject()
		if err := set(c.format, desired, c.path, text("v")); err != nil {
			t.Fatal(err)
		}
		if err := Check(c.format, desired); !errors.Is(err, c.want) {
			t.Errorf("Check(%s, %q) = %v, want %v", c.format, c.path, err, c.want)
		}
		if out, err := writers[c.format](Leaves(desired)); err == nil {
			t.Errorf("%s %q wrote %q, which Check refuses", c.format, c.path, out)
		}
	}
}

// FuzzDesired feeds any JSON as the desired and base values of each format through Check, Look
// and Edit. It asserts only that nothing panics.
func FuzzDesired(f *testing.F) {
	f.Add(`{"credential": {"helper": [[]]}}`, `{}`)
	f.Add(`{"x": 1, "a": {"b": [{"c": null}]}}`, `{"x": {"y": 2}, "a": {"b": 1}}`)
	f.Add(`{"r": [{"k": 2}], "s": {"k": {"deep": true}}}`, `{"a": {"b": {"c": "x"}}}`)
	files := map[Format]string{
		JSON: `{"a": {"b": 1}, "x": {}}`,
		TOML: "a = 1\n[x] # c\ny = [1]\n[[r]]\nk = 1\n",
	}
	f.Fuzz(func(t *testing.T, desired, base string) {
		want, err := FromJSON([]byte(desired))
		if err != nil {
			return
		}
		old, err := FromJSON([]byte(base))
		if err != nil {
			old = nil
		}
		for format, data := range files {
			_ = Check(format, want)
			live, err := Parse(format, []byte(data))
			if err != nil {
				t.Fatal(err)
			}
			var changes []Change
			for _, l := range Leaves(old) {
				_, _ = Look(format, live, l.Path)
				changes = append(changes, Change{l.Path, nil})
			}
			for _, l := range Leaves(want) {
				if _, blocked := Look(format, live, l.Path); !blocked {
					changes = append(changes, Change{l.Path, InFormat(format, l.Value)})
				}
			}
			_, _ = Edit(format, []byte(data), changes)
		}
	})
}
