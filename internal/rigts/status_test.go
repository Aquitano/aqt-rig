package rigts_test

import (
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

	"github.com/Aquitano/aqt-rig/internal/status"
)

var update = flag.Bool("update", false, "write status.ts from the Go types in internal/status")

// The Status type an extension reads is generated from the Go types status --json marshals, so
// the two cannot drift.
func TestTheStatusTypeMatchesTheGoTypes(t *testing.T) {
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
	for field := range t.Fields() {
		tag := field.Tag.Get("json")
		name, options, _ := strings.Cut(tag, ",")
		if !field.IsExported() || name == "-" {
			continue
		}
		if field.Anonymous || name == "" {
			w.t.Fatalf("%s.%s has no json name", t, field.Name)
		}
		typ := w.of(field.Type, indent+"  ")
		if strings.Contains(","+options+",", ",omitempty,") && field.Type.Kind() != reflect.Struct {
			name += "?"
			typ = strings.TrimSuffix(typ, " | null")
		}
		fmt.Fprintf(&b, "%s  readonly %s: %s;\n", indent, name, typ)
	}
	return b.String() + indent + "}"
}

// constants are the quoted values of the string constants declared with type t, in the order
// its package declares them.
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
					values = append(values, strconv.Quote(text))
				}
			}
		}
	}
	return values
}
