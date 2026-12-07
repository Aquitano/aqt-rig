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

// knownFiles types the files aqt-rig knows, such as ~/.claude/settings.json.
//
//go:embed files.ts
var knownFiles string

// HelperFile is the module rig.ts and its modules import rig() and module() from.
const HelperFile = ".rig/aqt-rig.ts"

const helperHeader = "// Written by aqt-rig for an editor and tsc from aqt-rig's own helpers and .env.schema. Do not\n" +
	"// edit or commit it: rig.ts runs with the helpers built into aqt-rig.\n\n"

// WriteHelper writes .rig/aqt-rig.ts and says whether it changed.
func WriteHelper(ctx context.Context, repo string) (bool, error) {
	text, err := Helper(ctx, repo)
	if err != nil {
		return false, err
	}
	if err := insideRepo(repo, filepath.Dir(filepath.FromSlash(HelperFile))); err != nil {
		return false, err
	}
	return writeIfChanged(filepath.Join(repo, filepath.FromSlash(HelperFile)), []byte(text))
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
		return fmt.Errorf("%s leads outside the repo, to %s; aqt-rig writes %s only inside the repo", filepath.ToSlash(dir), resolved, HelperFile)
	}
	return nil
}

// served is the module the build serves for "aqt-rig": the helper, the types of the status and of
// the files aqt-rig knows. What Helper adds for the repo is types only, which the build removes.
var served = helper + statusType + knownFiles

// Helper is the text of .rig/aqt-rig.ts for the repo: the helper, and the types written from the
// repo: Vars and Secrets from .env.schema, RepoPath from its files, SkillName from its skills.
func Helper(ctx context.Context, repo string) (string, error) {
	data, err := os.ReadFile(filepath.Join(repo, secrets.Schema))
	if err != nil && !os.IsNotExist(err) {
		return "", err
	}
	files, err := repoFiles(ctx, repo)
	if err != nil {
		return "", fmt.Errorf("list the files of the repo: %w", err)
	}
	var tail strings.Builder
	tail.WriteString("\n// ---- Written for this repo: from .env.schema, the repo's files and the skills. ----\n")
	schema := readSchema(string(data))
	writeValues(&tail, "The public values .env.schema declares. One that may be unset is optional.", "Vars", schema, false)
	writeValues(&tail, "The sensitive values .env.schema declares.", "Secrets", schema, true)
	tail.WriteString("\n/** The files and folders of the repo. */\nexport type RepoPath = " + treeOf(files).sources(".") + ";\n")
	tail.WriteString("\n/** The skills in skills.source of rig.yaml. */\nexport type SkillName = " + skillUnion(repo) + ";\n")
	return helperHeader + served + tail.String(), nil
}

func writeValues(out *strings.Builder, doc, name string, schema []schemaItem, sensitive bool) {
	fmt.Fprintf(out, "\n/** %s */\nexport interface %s {\n", doc, name)
	for _, item := range schema {
		if item.sensitive != sensitive {
			continue
		}
		if item.description != "" {
			fmt.Fprintf(out, "  /** %s */\n", strings.ReplaceAll(item.description, "*/", `*\/`))
		}
		optional := ""
		if item.optional {
			optional = "?"
		}
		fmt.Fprintf(out, "  readonly %s%s: %s;\n", item.name, optional, item.tsType)
	}
	out.WriteString("}\n")
}

type schemaItem struct {
	name, description, tsType string
	sensitive, optional       bool
}

var (
	itemLine     = regexp.MustCompile(`^(?:export\s+)?([A-Za-z_][A-Za-z0-9_]*)\s*=\s*(.*)$`)
	typeWord     = regexp.MustCompile(`@type=([a-zA-Z]+)(?:\(([^)]*)\))?`)
	decoratorArg = regexp.MustCompile(`@([A-Za-z]+)(?:=([A-Za-z]+))?`)
)

// readSchema reads the names .env.schema declares, with the description, type, sensitivity and
// whether a machine may leave each unset, as Varlock 1.25.0 decides them: every value is sensitive
// and required unless its decorators, or the header's @defaultSensitive and @defaultRequired,
// say otherwise, and @defaultRequired=infer requires a value only where the schema gives one.
func readSchema(schema string) []schemaItem {
	var items []schemaItem
	defaultSensitive, defaultRequired := "true", "true"
	var description, tsType string
	decorators := map[string]string{}
	reset := func() { description, tsType, decorators = "", "", map[string]string{} }
	for _, line := range strings.Split(strings.ReplaceAll(schema, "\r\n", "\n"), "\n") {
		trimmed := strings.TrimSpace(line)
		switch {
		case trimmed == "# ---":
			defaultSensitive = or(decorators["defaultSensitive"], defaultSensitive)
			defaultRequired = or(decorators["defaultRequired"], defaultRequired)
			reset()
		case trimmed == "":
			reset()
		case strings.HasPrefix(trimmed, "#"):
			comment := strings.TrimSpace(strings.TrimPrefix(trimmed, "#"))
			if m := typeWord.FindStringSubmatch(comment); m != nil {
				tsType = tsTypeOf(m[1], m[2])
			}
			for _, m := range decoratorArg.FindAllStringSubmatch(comment, -1) {
				decorators[m[1]] = or(m[2], "true")
			}
			if !strings.HasPrefix(comment, "@") && description == "" {
				description = comment
			}
		default:
			if m := itemLine.FindStringSubmatch(trimmed); m != nil {
				hasValue := m[2] != "" && !strings.HasPrefix(m[2], "#")
				items = append(items, schemaItem{
					name: m[1], description: description, tsType: or(tsType, "string"),
					sensitive: or(decorators["sensitive"], defaultSensitive) == "true",
					optional:  !required(decorators, defaultRequired, hasValue),
				})
			}
			reset()
		}
	}
	return items
}

// required says whether a machine must set an item, from its decorators and the header's
// @defaultRequired.
func required(decorators map[string]string, defaultRequired string, hasValue bool) bool {
	switch {
	case decorators["optional"] == "true":
		return false
	case decorators["required"] != "":
		return decorators["required"] == "true"
	case defaultRequired == "infer":
		return hasValue
	}
	return defaultRequired == "true"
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
