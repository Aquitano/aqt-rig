package rigts

import (
	"context"
	_ "embed"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/Aquitano/aqt-rig/internal/config"
	"github.com/Aquitano/aqt-rig/internal/secrets"
)

//go:embed helper.ts
var helper string

// statusType is the Status type of status --json, which a test generates from the Go types.
//
//go:embed status.ts
var statusType string

// HelperFile is the module rig.ts and its modules import rig() and module() from.
const HelperFile = ".rig/aqt-rig.ts"

const helperHeader = "// Written by aqt-rig for an editor and tsc from aqt-rig's own helpers and .env.schema. Do not\n" +
	"// edit or commit it: rig.ts runs with the helpers built into aqt-rig.\n\n"

// WriteHelper writes .rig/aqt-rig.ts and the folder helpers, and says whether one changed.
func WriteHelper(ctx context.Context, repo string) (bool, error) {
	text, err := Helper(repo)
	if err != nil {
		return false, err
	}
	if err := insideRepo(repo, filepath.Dir(filepath.FromSlash(HelperFile))); err != nil {
		return false, err
	}
	changed, err := writeIfChanged(filepath.Join(repo, filepath.FromSlash(HelperFile)), []byte(text))
	if err != nil {
		return changed, err
	}
	folders, err := writeFolderHelpers(ctx, repo)
	return changed || folders, err
}

// insideRepo fails when dir, a folder of the repo, is a link that leads out of it.
func insideRepo(repo, dir string) error {
	root, err := filepath.EvalSymlinks(repo)
	if err != nil {
		return err
	}
	resolved, err := filepath.EvalSymlinks(filepath.Join(repo, dir))
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if rel, err := filepath.Rel(root, resolved); err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return fmt.Errorf("%s leads outside the repo, to %s; aqt-rig build writes %s only inside the repo", filepath.ToSlash(dir), resolved, HelperFile)
	}
	return nil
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
	vars.WriteString("\n/** The skills in skills.source of rig.yaml. */\nexport type SkillName = " + skillUnion(repo) + ";\n")
	return helperHeader + helper + statusType + vars.String(), nil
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

// skillUnion is the union of the skill names found where a skills source may be, or string when
// there is none.
func skillUnion(repo string) string {
	source := config.DefaultSkillSource
	if rig, err := config.LoadRig(repo); err == nil {
		source = rig.SkillSource
	}
	names := config.SkillNames(filepath.Join(repo, filepath.FromSlash(source)))
	if len(names) == 0 {
		return "string"
	}
	quoted := make([]string, len(names))
	for i, name := range names {
		quoted[i] = strconv.Quote(name)
	}
	return strings.Join(quoted, " | ")
}
