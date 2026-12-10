package rigts

import (
	"cmp"
	"context"
	_ "embed"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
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

// WriteHelper writes .rig/aqt-rig.ts with the value types given, and says whether it changed.
func WriteHelper(ctx context.Context, repo string, types ValueTypes) (bool, error) {
	text, err := Helper(ctx, repo, types)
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

// served is the module the build serves for "aqt-rig": the helper and the types of the status.
// What Helper adds for the repo is types only, which the build removes.
var served = helper + statusType

// Helper is the text of .rig/aqt-rig.ts for the repo: the helper, and the types written from the
// repo: those of its values, RepoPath from its files, SkillName from its skills.
func Helper(ctx context.Context, repo string, types ValueTypes) (string, error) {
	files, err := repoFiles(ctx, repo)
	if err != nil {
		return "", fmt.Errorf("list the files of the repo: %w", err)
	}
	return helperFor(repo, files, types), nil
}

// WriteCommitHelper writes .rig/aqt-rig.ts into dir, a new folder that holds only the build's
// inputs of a commit, so tsc can check them: RepoPath comes from files, the paths of the commit,
// and the values are public text where the commit has .env.schema, since no Varlock runs there.
func WriteCommitHelper(dir string, files []string) error {
	var types ValueTypes
	if slices.Contains(files, secrets.Schema) {
		types.Loose = errors.New("the pre-push hook runs no varlock")
	}
	files = slices.DeleteFunc(slices.Clone(files), func(file string) bool {
		return slices.ContainsFunc(strings.Split(file, "/"), func(part string) bool { return slices.Contains(skippedFolders, part) })
	})
	_, err := writeIfChanged(filepath.Join(dir, filepath.FromSlash(HelperFile)), []byte(helperFor(dir, files, types)))
	return err
}

func helperFor(repo string, files []string, types ValueTypes) string {
	var tail strings.Builder
	tail.WriteString("\n// ---- Written for this repo: from .env.schema, the repo's files and the skills. ----\n")
	tail.WriteString(types.declarations())
	tail.WriteString("\n/** The files and folders of the repo. */\nexport type RepoPath = " + treeOf(files).sources(".") + ";\n")
	tail.WriteString("\n/** The skills in skills.source of rig.yaml. */\nexport type SkillName = " + skillUnion(repo) + ";\n")
	return helperHeader + served + tail.String()
}

const (
	// typesSchema is the schema aqt-rig gives Varlock. It imports .env.schema and asks for its
	// types in typesFile, which auto=false keeps a plain varlock load from writing.
	typesSchema     = ".rig/varlock/.env.schema"
	typesFile       = ".rig/varlock-types.d.ts"
	typesSchemaText = "# Written by aqt-rig, so that varlock codegen --path .rig/varlock/ writes the types of\n" +
		"# .env.schema for .rig/aqt-rig.ts. Do not edit or commit it.\n" +
		"# @import(../../.env.schema)\n" +
		"# @generateTsTypes(path=../varlock-types.d.ts, auto=false)\n" +
		"# ---\n"
)

// ValueTypes are the types of the values .env.schema declares, for the helper. The zero value is a
// repo without values.
type ValueTypes struct {
	// fromVarlock says Varlock wrote typesFile, and public are the names of it that may be shown.
	fromVarlock bool
	public      []string
	// Loose says why Varlock wrote no types, so that the helper allows every name as public text.
	Loose error
}

var (
	publicSchema = regexp.MustCompile(`interface PublicTypedEnvSchema extends Readonly<(Pick<\w+, ([^>]*)>|Record<string, never>)>`)
	quotedName   = regexp.MustCompile(`'([^']+)'`)
)

// GenerateTypes has Varlock write the types of the values .env.schema declares, as Varlock decides
// their type, sensitivity and whether a machine may leave them unset.
func GenerateTypes(ctx context.Context, tools secrets.Tools) ValueTypes {
	if !tools.HasSchema() {
		return ValueTypes{}
	}
	for _, dir := range []string{".rig", path.Dir(typesSchema)} {
		if err := insideRepo(tools.Repo, filepath.FromSlash(dir)); err != nil {
			return ValueTypes{Loose: err}
		}
	}
	generated := filepath.Join(tools.Repo, filepath.FromSlash(typesFile))
	// Gone first, so a failed run leaves no types of an older schema to read.
	if err := os.Remove(generated); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return ValueTypes{Loose: err}
	}
	if _, err := writeIfChanged(filepath.Join(tools.Repo, filepath.FromSlash(typesSchema)), []byte(typesSchemaText)); err != nil {
		return ValueTypes{Loose: err}
	}
	if err := tools.Codegen(ctx, path.Dir(typesSchema)+"/"); err != nil {
		return ValueTypes{Loose: err}
	}
	data, err := os.ReadFile(generated)
	if err != nil {
		return ValueTypes{Loose: fmt.Errorf("varlock codegen wrote no %s: %w", typesFile, err)}
	}
	found := publicSchema.FindStringSubmatch(string(data))
	if found == nil {
		return ValueTypes{Loose: fmt.Errorf("%s holds no PublicTypedEnvSchema, so the version of varlock writes types aqt-rig cannot read", typesFile)}
	}
	types := ValueTypes{fromVarlock: true, public: []string{}}
	for _, name := range quotedName.FindAllStringSubmatch(found[2], -1) {
		types.public = append(types.public, name[1])
	}
	return types
}

// declarations are the TypeScript of the values: the types Varlock wrote, every name as public
// text when it wrote none, and no name without .env.schema.
func (v ValueTypes) declarations() string {
	switch {
	case v.fromVarlock:
		quoted := make([]string, len(v.public))
		for i, name := range v.public {
			quoted[i] = strconv.Quote(name)
		}
		public := cmp.Or(strings.Join(quoted, " | "), "never")
		return "\nimport type { CoercedEnvSchema } from \"./" + path.Base(typesFile) + "\";\n" +
			"/** The values Varlock may show. */\n" +
			"type PublicNames = " + public + ";\n" +
			"type Env = EnvOf<CoercedEnvSchema, PublicNames>;\n"
	case v.Loose != nil:
		return "\n/** Varlock wrote no types for .env.schema, so every name is allowed as public text. */\n" +
			"type Env = { readonly [name: string]: Var<string> & OptionalVar<string> };\n"
	}
	return "\n/** The repo has no .env.schema, so it declares no value. */\ntype Env = {};\n"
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
