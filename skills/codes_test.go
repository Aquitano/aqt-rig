package skills_test

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"

	"github.com/Aquitano/aqt-rig/internal/apply"
	"github.com/Aquitano/aqt-rig/internal/cli"
	"github.com/Aquitano/aqt-rig/internal/config"
	"github.com/Aquitano/aqt-rig/internal/rigts"
	"github.com/Aquitano/aqt-rig/internal/state"
	"github.com/Aquitano/aqt-rig/internal/status"
	"github.com/Aquitano/aqt-rig/internal/sync"
)

const module = "github.com/Aquitano/aqt-rig/"

// A value the Go code adds to a closed set fails this test until codes.md has a row for it in
// that set's section.
func TestTheCodesFileHasARowForEveryValue(t *testing.T) {
	t.Parallel()
	data, err := os.ReadFile(filepath.Join("aqt-rig", "codes.md"))
	if err != nil {
		t.Fatal(err)
	}
	sections := map[string]string{}
	for _, part := range strings.Split(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n## ")[1:] {
		heading, body, _ := strings.Cut(part, "\n")
		sections[heading] = body
	}

	exitCodes := constants(t, module+"internal/cli", func(spec *ast.ValueSpec) bool {
		return spec.Type == nil && strings.HasPrefix(spec.Names[0].Name, "Exit")
	})
	hasRows(t, sections, "Exit codes", exitCodes, "| %s |")
	documents[status.Verdict](t, sections, "`health.verdict`")
	documents[status.FindingCode](t, sections, "`health.findings[].code`")
	documents[state.SyncState](t, sections, "`sync.state`")
	documents[state.ReasonCode](t, sections, "`sync.reason.code`")
	documents[state.WaitReason](t, sections, "`waiting.files[].why`")
	documents[status.ApplyState](t, sections, "`apply.state`")
	documents[status.Difference](t, sections, "`files.differ[].difference`")
	documents[status.NotLinkedReason](t, sections, "`skills.agents[].not_linked[].why`")
	documents[status.TimerState](t, sections, "`timer.state`")
	documents[status.UpgradeState](t, sections, "`upgrade.state`")
	documents[config.PinVerdict](t, sections, "`machine.aqt_rig_pin_verdict`")
	documents[rigts.ModuleState](t, sections, "`aqt-rig module outdated` state")
	documents[sync.ApplyReason](t, sections, "`sync` `apply_reason`")
	documents[cli.ErrorCode](t, sections, "`error_code`")
	documents[apply.ItemKind](t, sections, "`apply` `items[].kind`")
	documents[apply.Action](t, sections, "`apply` `items[].action`")
	documents[apply.Reason](t, sections, "`apply` `items[].reason`")
	documents[apply.KeyOutcome](t, sections, "`apply` `items[].keys[].outcome`")
	documents[apply.Gap](t, sections, "`apply` `incomplete[]`")
}

// documents checks that the section has a row for each string constant of type T.
func documents[T ~string](t *testing.T, sections map[string]string, heading string) {
	t.Helper()
	typ := reflect.TypeFor[T]()
	values := constants(t, typ.PkgPath(), func(spec *ast.ValueSpec) bool {
		ident, ok := spec.Type.(*ast.Ident)
		return ok && ident.Name == typ.Name()
	})
	hasRows(t, sections, heading, values, "| `%s` |")
}

func hasRows(t *testing.T, sections map[string]string, heading string, values []string, row string) {
	t.Helper()
	if len(values) == 0 {
		t.Errorf("found no values for the section %s", heading)
	}
	for _, value := range values {
		if !strings.Contains(sections[heading], strings.Replace(row, "%s", value, 1)) {
			t.Errorf("skills/aqt-rig/codes.md has no row for %s in the section %s", value, heading)
		}
	}
}

// constants are the values of the constants the package at pkgPath declares that match.
func constants(t *testing.T, pkgPath string, match func(*ast.ValueSpec) bool) []string {
	t.Helper()
	dir := filepath.Join("..", filepath.FromSlash(strings.TrimPrefix(pkgPath, module)))
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var values []string
	for _, entry := range entries {
		if !strings.HasSuffix(entry.Name(), ".go") || strings.HasSuffix(entry.Name(), "_test.go") {
			continue
		}
		file, err := parser.ParseFile(token.NewFileSet(), filepath.Join(dir, entry.Name()), nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, decl := range file.Decls {
			gen, ok := decl.(*ast.GenDecl)
			if !ok || gen.Tok != token.CONST {
				continue
			}
			for _, spec := range gen.Specs {
				value := spec.(*ast.ValueSpec)
				if !match(value) {
					continue
				}
				for _, v := range value.Values {
					lit, ok := v.(*ast.BasicLit)
					if !ok {
						t.Fatalf("a constant in %s is not a literal", pkgPath)
					}
					text := lit.Value
					if lit.Kind == token.STRING {
						if text, err = strconv.Unquote(lit.Value); err != nil {
							t.Fatal(err)
						}
					}
					values = append(values, text)
				}
			}
		}
	}
	return values
}
