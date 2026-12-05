package template_test

import (
	"errors"
	"reflect"
	"slices"
	"testing"

	"github.com/Aquitano/aqt-rig/internal/template"
)

const branches = `always
{{ if os == "linux" }}
linux
{{ elif os == "mac" }}
mac
{{ if os == "linux" }}
never
{{ end }}
{{ else }}
other
{{ end }}
`

func TestKeepsTheBranchForTheOS(t *testing.T) {
	for os, kept := range map[string]string{"linux": "linux", "mac": "mac", "windows": "other"} {
		text, missing, err := template.Render(branches, map[string]string{"os": os}, nil)
		if err != nil || text != "always\n"+kept+"\n" || missing != nil {
			t.Errorf("%s: %q, %v, %v", os, text, missing, err)
		}
	}
}

func TestAnUnavailableValueIgnoresItsDefault(t *testing.T) {
	text, missing, err := template.Render("{{ token|none }} {{ other|x }}\n", nil, []string{"token"})
	if err != nil || text != "{{ token|none }} x\n" || !reflect.DeepEqual(missing, []string{"token"}) {
		t.Errorf("text %q, missing %v: %v", text, missing, err)
	}
}

func TestDefaultsAndMissingValues(t *testing.T) {
	text, missing, err := template.Render("{{ a }} {{ b|x }} {{c| y }} {{ d }} {{ d }}\n", map[string]string{"a": "1"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if text != "1 x y {{ d }} {{ d }}\n" {
		t.Errorf("text = %q", text)
	}
	if !reflect.DeepEqual(missing, []string{"d"}) {
		t.Errorf("missing = %v, want [d]", missing)
	}
}

func TestValuesInAnInactiveBranchAreNotMissing(t *testing.T) {
	_, missing, err := template.Render("{{ if os == \"mac\" }}\n{{ key }}\n{{ end }}\n", map[string]string{"os": "linux"}, nil)
	if err != nil || missing != nil {
		t.Errorf("missing = %v, %v; want none", missing, err)
	}
}

func TestKeepsALastLineWithoutNewline(t *testing.T) {
	text, _, _ := template.Render("a\nb", nil, nil)
	if text != "a\nb" {
		t.Errorf("text = %q", text)
	}
}

func TestRejectsUnbalancedBlocks(t *testing.T) {
	for _, text := range []string{"{{ if os == \"mac\" }}\n", "{{ end }}\n", "{{ else }}\n", "{{ elif os == \"mac\" }}\n"} {
		if _, _, err := template.Render(text, nil, nil); !errors.Is(err, template.ErrSyntax) {
			t.Errorf("%q: error = %v, want ErrSyntax", text, err)
		}
	}
}

func TestNormalizesNewlinesLikePython(t *testing.T) {
	if got := template.NormalizeNewlines("a\r\nb\rc\n"); got != "a\nb\nc\n" {
		t.Errorf("got %q", got)
	}
}

func TestNamesReadsLineByLineAsRenderDoes(t *testing.T) {
	text := "{{ a|\n{{ secret }}\n"
	_, missing, err := template.Render(text, nil, nil)
	if names := template.Names(text); err != nil || !slices.Contains(names, "secret") || !slices.Contains(missing, "secret") {
		t.Errorf("Names = %v, missing = %v, %v; a default left open must not hide the next line's variable", names, missing, err)
	}
}

func TestNamesAndLineIgnoreBlockDirectives(t *testing.T) {
	const input = "{{ if os == \"linux\" }}\n{{ a }}\n{{ else }}\n{{ b }}\n{{ end }}\n"
	if got := template.Names(input); !slices.Equal(got, []string{"a", "b"}) {
		t.Errorf("Names = %q; want [a b]", got)
	}
	if line := template.Line(input, "else"); line != 0 {
		t.Errorf("Line(else) = %d; want 0", line)
	}
	if line := template.Line(input, "end"); line != 0 {
		t.Errorf("Line(end) = %d; want 0", line)
	}
	const inline = input + "x={{ else }}\n"
	if got := template.Names(inline); !slices.Equal(got, []string{"a", "b", "else"}) {
		t.Errorf("Names with inline variable = %q; want [a b else]", got)
	}
	if line := template.Line(inline, "else"); line != 6 {
		t.Errorf("Line(else) with inline variable = %d; want 6", line)
	}
}
