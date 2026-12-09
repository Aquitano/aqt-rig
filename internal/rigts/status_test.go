package rigts_test

import (
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/evanw/esbuild/pkg/api"

	"github.com/Aquitano/aqt-rig/internal/status"
)

var update = flag.Bool("update", false, "write helper.js, status.ts and docs/report.schema.json from their sources")

// helper.js is helper.ts + status.ts + files.ts with its types removed by esbuild, so every run
// of rig.ts skips stripping it.
func TestTheHelperRuntimeMatchesHelperTS(t *testing.T) {
	t.Parallel()
	var source strings.Builder
	for _, name := range []string{"helper.ts", "status.ts", "files.ts"} {
		data, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		source.Write(data)
	}
	result := api.Transform(source.String(), api.TransformOptions{
		Loader:      api.LoaderTS,
		Supported:   map[string]bool{"async-generator": false, "for-await": false, "using": false, "import-attributes": false},
		Sourcemap:   api.SourceMapNone,
		TsconfigRaw: `{"compilerOptions": {"verbatimModuleSyntax": true}}`,
	})
	if len(result.Errors) > 0 {
		t.Fatalf("strip helper.ts: %v", result.Errors)
	}
	if *update {
		if err := os.WriteFile("helper.js", result.Code, 0o600); err != nil {
			t.Fatal(err)
		}
		return
	}
	if got, err := os.ReadFile("helper.js"); err != nil || !bytes.Equal(got, result.Code) {
		t.Errorf("internal/rigts/helper.js is not what helper.ts, status.ts and files.ts give; run mise exec -- go test ./internal/rigts -run %s -update", t.Name())
	}
}

// The Status type an extension reads is generated from the Go types status --json marshals, so
// the two cannot drift.
func TestTheStatusTypeMatchesTheGoTypes(t *testing.T) {
	t.Parallel()
	root := reflect.TypeFor[status.Status]()
	ts := tsTypes{t: t, module: strings.TrimSuffix(root.PkgPath(), "/internal/status")}
	want := "\n/** What aqt-rig status --json prints. Generated from the Go types in internal/status. */\nexport interface Status " + ts.object(root, "") + "\n"
	if *update {
		if err := os.WriteFile("status.ts", []byte(want), 0o600); err != nil {
			t.Fatal(err)
		}
		return
	}
	if got, err := os.ReadFile("status.ts"); err != nil || string(got) != want {
		t.Errorf("internal/rigts/status.ts is not what the Go types in internal/status give; run mise exec -- go test ./internal/rigts -run %s -update\nwant:\n%s", t.Name(), want)
	}
}

// tsTypes writes a Go type as the TypeScript type of its JSON: a pointer, slice or map may be
// null, an omitempty field is optional, and a string type with constants is their union.
type tsTypes struct {
	t      *testing.T
	module string
}

func (w tsTypes) of(t reflect.Type, indent string) string {
	if t == reflect.TypeFor[time.Time]() {
		return "string"
	}
	switch t.Kind() {
	case reflect.Pointer:
		return w.of(t.Elem(), indent) + " | null"
	case reflect.Slice:
		elem := w.of(t.Elem(), indent)
		if strings.Contains(elem, " | ") && !strings.HasPrefix(elem, "{") {
			elem = "(" + elem + ")"
		}
		return "readonly " + elem + "[] | null"
	case reflect.Map:
		return "{ readonly [key: string]: " + w.of(t.Elem(), indent) + " } | null"
	case reflect.Struct:
		return w.object(t, indent)
	case reflect.String:
		if values := w.constants(t); len(values) > 0 {
			for i, value := range values {
				values[i] = strconv.Quote(value)
			}
			return strings.Join(values, " | ")
		}
		return "string"
	case reflect.Bool:
		return "boolean"
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64, reflect.Uint, reflect.Uint8, reflect.Uint16,
		reflect.Uint32, reflect.Uint64, reflect.Float32, reflect.Float64:
		return "number"
	case reflect.Invalid, reflect.Uintptr, reflect.Complex64, reflect.Complex128, reflect.Array, reflect.Chan, reflect.Func,
		reflect.Interface, reflect.UnsafePointer:
	}
	w.t.Fatalf("the status holds %s, a %s the generator cannot write", t, t.Kind())
	return ""
}

func (w tsTypes) object(t reflect.Type, indent string) string {
	var b strings.Builder
	b.WriteString("{\n")
	for _, key := range w.keys(t) {
		name, typ := key.name, w.of(key.field.Type, indent+"  ")
		if key.optional {
			name += "?"
			typ = strings.TrimSuffix(typ, " | null")
		}
		fmt.Fprintf(&b, "%s  readonly %s: %s;\n", indent, name, typ)
	}
	return b.String() + indent + "}"
}

// key is a key of a struct's JSON. An optional one is left out when empty and is never null.
type key struct {
	name     string
	field    reflect.StructField
	optional bool
}

func (w tsTypes) keys(t reflect.Type) []key {
	var keys []key
	for field := range t.Fields() {
		name, options, _ := strings.Cut(field.Tag.Get("json"), ",")
		if !field.IsExported() || name == "-" {
			continue
		}
		if field.Anonymous || name == "" {
			w.t.Fatalf("%s.%s has no json name", t, field.Name)
		}
		options = "," + options + ","
		if strings.Contains(options, ",omitzero,") {
			w.t.Fatalf("%s.%s is omitzero, which the generator cannot write", t, field.Name)
		}
		keys = append(keys, key{name, field, strings.Contains(options, ",omitempty,") && field.Type.Kind() != reflect.Struct})
	}
	return keys
}

// constants are the values of the string constants declared with type t, in the order its
// package declares them.
func (w tsTypes) constants(t reflect.Type) []string {
	if t.PkgPath() == "" {
		return nil
	}
	dir := filepath.Join("..", "..", filepath.FromSlash(strings.TrimPrefix(t.PkgPath(), w.module+"/")))
	entries, err := os.ReadDir(dir)
	if err != nil {
		w.t.Fatal(err)
	}
	var values []string
	for _, entry := range entries {
		if !strings.HasSuffix(entry.Name(), ".go") || strings.HasSuffix(entry.Name(), "_test.go") {
			continue
		}
		file, err := parser.ParseFile(token.NewFileSet(), filepath.Join(dir, entry.Name()), nil, 0)
		if err != nil {
			w.t.Fatal(err)
		}
		for _, decl := range file.Decls {
			gen, ok := decl.(*ast.GenDecl)
			if !ok || gen.Tok != token.CONST {
				continue
			}
			for _, spec := range gen.Specs {
				value := spec.(*ast.ValueSpec)
				if ident, ok := value.Type.(*ast.Ident); !ok || ident.Name != t.Name() {
					continue
				}
				for _, v := range value.Values {
					lit, ok := v.(*ast.BasicLit)
					if !ok || lit.Kind != token.STRING {
						w.t.Fatalf("a constant of %s is not a string literal", t)
					}
					text, _ := strconv.Unquote(lit.Value)
					values = append(values, text)
				}
			}
		}
	}
	return values
}

// A hub in another repository cannot import the Go types, so the schema of what a report sends
// is generated from them and shipped with every release.
func TestTheReportSchemaMatchesTheGoTypes(t *testing.T) {
	t.Parallel()
	root := reflect.TypeFor[status.Status]()
	schema := reportSchema{tsTypes{t: t, module: strings.TrimSuffix(root.PkgPath(), "/internal/status")}, map[string]any{}, map[string]reflect.Type{}}
	uncollected := reflect.TypeFor[status.Uncollected]()
	bodies := []any{schema.of(root, false), schema.of(uncollected, false)}
	// Closed, the short body never fits a status that gains a key named error, so a body fits
	// one of the two at most.
	schema.defs[uncollected.Name()].(map[string]any)["additionalProperties"] = false
	var want bytes.Buffer
	encoder := json.NewEncoder(&want)
	encoder.SetEscapeHTML(false)
	encoder.SetIndent("", "  ")
	if err := encoder.Encode(struct {
		Schema      string         `json:"$schema"`
		Title       string         `json:"title"`
		Description string         `json:"description"`
		OneOf       []any          `json:"oneOf"`
		Defs        map[string]any `json:"$defs"`
	}{
		Schema:      "https://json-schema.org/draft/2020-12/schema",
		Title:       "aqt-rig report",
		Description: "The body of a report, generated from the Go types in internal/status: what aqt-rig status --json prints, or, when the status could not be collected, who sends it and why, in exactly three keys. A status may hold keys this schema does not name, since adding a key does not change schema_version.",
		OneOf:       bodies,
		Defs:        schema.defs,
	}); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join("..", "..", "docs", "report.schema.json")
	if *update {
		if err := os.WriteFile(file, want.Bytes(), 0o600); err != nil {
			t.Fatal(err)
		}
		return
	}
	if got, err := os.ReadFile(file); err != nil || !bytes.Equal(got, want.Bytes()) {
		t.Errorf("docs/report.schema.json is not what the Go types in internal/status give; run mise exec -- go test ./internal/rigts -run %s -update", t.Name())
	}
}

// reportSchema writes a Go type as the JSON Schema of its JSON, by the rules of tsTypes. A struct
// and a string type with constants go to defs under their Go name, so a program that generates
// types from the schema gets those names.
type reportSchema struct {
	tsTypes
	defs map[string]any
	from map[string]reflect.Type
}

func (w reportSchema) of(t reflect.Type, null bool) map[string]any {
	orNull := func(kind string, schema map[string]any) map[string]any {
		if null {
			schema["type"] = []string{kind, "null"}
		}
		return schema
	}
	if t == reflect.TypeFor[time.Time]() {
		return map[string]any{"type": "string", "format": "date-time"}
	}
	switch t.Kind() {
	case reflect.Pointer:
		elem := w.of(t.Elem(), false)
		kind, simple := elem["type"].(string)
		switch {
		case !null:
			return elem
		case simple:
			return orNull(kind, elem)
		}
		// A reference takes no type beside it.
		return map[string]any{"anyOf": []any{elem, map[string]any{"type": "null"}}}
	case reflect.Slice:
		return orNull("array", map[string]any{"type": "array", "items": w.of(t.Elem(), true)})
	case reflect.Map:
		return orNull("object", map[string]any{"type": "object", "additionalProperties": w.of(t.Elem(), true)})
	case reflect.Struct:
		return w.named(t, func() map[string]any { return w.object(t) })
	case reflect.String:
		if values := w.constants(t); len(values) > 0 {
			return w.named(t, func() map[string]any { return map[string]any{"type": "string", "enum": values} })
		}
		return map[string]any{"type": "string"}
	case reflect.Bool:
		return map[string]any{"type": "boolean"}
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64, reflect.Uint, reflect.Uint8, reflect.Uint16,
		reflect.Uint32, reflect.Uint64:
		return map[string]any{"type": "integer"}
	case reflect.Float32, reflect.Float64:
		return map[string]any{"type": "number"}
	case reflect.Invalid, reflect.Uintptr, reflect.Complex64, reflect.Complex128, reflect.Array, reflect.Chan, reflect.Func,
		reflect.Interface, reflect.UnsafePointer:
	}
	w.t.Fatalf("the report holds %s, a %s the generator cannot write", t, t.Kind())
	return nil
}

// named puts the schema of t into defs once and gives a reference to it.
func (w reportSchema) named(t reflect.Type, schema func() map[string]any) map[string]any {
	name := t.Name()
	switch from, seen := w.from[name]; {
	case name == "":
		w.t.Fatalf("the report holds %s, which has no name to put it in $defs under", t)
	case seen && from != t:
		w.t.Fatalf("the report holds two types named %s: %s and %s", name, from, t)
	case !seen:
		w.from[name] = t
		w.defs[name] = schema()
	}
	return map[string]any{"$ref": "#/$defs/" + name}
}

func (w reportSchema) object(t reflect.Type) map[string]any {
	properties := map[string]any{}
	var required []string
	for _, key := range w.keys(t) {
		properties[key.name] = w.of(key.field.Type, !key.optional)
		if key.name == "schema_version" {
			properties[key.name] = map[string]any{"const": status.SchemaVersion}
		}
		if !key.optional {
			required = append(required, key.name)
		}
	}
	schema := map[string]any{"type": "object", "properties": properties}
	if len(required) > 0 {
		schema["required"] = required
	}
	return schema
}
