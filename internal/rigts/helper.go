package rigts

import (
	_ "embed"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/Aquitano/aqt-rig/internal/secrets"
)

//go:embed helper.ts
var helper string

// HelperFile is the module rig.ts and its modules import rig() and module() from.
const HelperFile = ".rig/aqt-rig.ts"

const helperHeader = "// Written by aqt-rig build from aqt-rig's own types and .env.schema. Do not edit.\n\n"

// WriteHelper writes .rig/aqt-rig.ts and says whether it changed.
func WriteHelper(repo string) (bool, error) {
	text, err := Helper(repo)
	if err != nil {
		return false, err
	}
	return writeIfChanged(filepath.Join(repo, filepath.FromSlash(HelperFile)), []byte(text))
}

// Helper is the text of .rig/aqt-rig.ts for the repo: the helpers, and Vars, which allows the
// names .env.schema declares with their types.
func Helper(repo string) (string, error) {
	data, err := os.ReadFile(filepath.Join(repo, secrets.Schema))
	if err != nil && !os.IsNotExist(err) {
		return "", err
	}
	var vars strings.Builder
	vars.WriteString("\n/** Values for templates. A profile's vars win over .env.local on its machines. */\nexport interface Vars {\n")
	declared := schemaItems(string(data))
	if data == nil {
		vars.WriteString("  readonly [name: string]: string | number | boolean;\n")
	}
	for _, item := range declared {
		if item.description != "" {
			fmt.Fprintf(&vars, "  /** %s */\n", strings.ReplaceAll(item.description, "*/", `*\/`))
		}
		fmt.Fprintf(&vars, "  readonly %s?: %s;\n", item.name, item.tsType)
	}
	vars.WriteString("}\n")
	return helperHeader + helper + vars.String(), nil
}

type schemaItem struct {
	name, description, tsType string
}

var (
	itemLine = regexp.MustCompile(`^(?:export\s+)?([A-Za-z_][A-Za-z0-9_]*)\s*=`)
	typeWord = regexp.MustCompile(`@type=([a-zA-Z]+)(?:\(([^)]*)\))?`)
)

// schemaItems reads the names .env.schema declares, with the description and type of the
// comment block above each. It reads the subset of @env-spec the TypeScript types need.
func schemaItems(schema string) []schemaItem {
	var items []schemaItem
	var description, tsType string
	for _, line := range strings.Split(strings.ReplaceAll(schema, "\r\n", "\n"), "\n") {
		trimmed := strings.TrimSpace(line)
		switch {
		case trimmed == "" || trimmed == "# ---":
			description, tsType = "", ""
		case strings.HasPrefix(trimmed, "#"):
			comment := strings.TrimSpace(strings.TrimPrefix(trimmed, "#"))
			if m := typeWord.FindStringSubmatch(comment); m != nil {
				tsType = tsTypeOf(m[1], m[2])
			}
			if !strings.HasPrefix(comment, "@") && description == "" {
				description = comment
			}
		default:
			if m := itemLine.FindStringSubmatch(trimmed); m != nil {
				items = append(items, schemaItem{name: m[1], description: description, tsType: or(tsType, "string")})
			}
			description, tsType = "", ""
		}
	}
	return items
}

func tsTypeOf(name, args string) string {
	switch name {
	case "number", "port":
		return "number"
	case "boolean":
		return "boolean"
	case "enum":
		var options []string
		for _, option := range strings.Split(args, ",") {
			options = append(options, strconv.Quote(strings.Trim(strings.TrimSpace(option), `"'`)))
		}
		return strings.Join(options, " | ")
	}
	return "string"
}

func or(value, fallback string) string {
	if value == "" {
		return fallback
	}
	return value
}
