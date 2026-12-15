package rigts

import (
	"cmp"
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/Aquitano/aqt-rig/internal/config"
	"github.com/Aquitano/aqt-rig/internal/secrets"
)

//go:embed helper.ts
var helper string

// statusType is the Status type of status --json, which a test generates from the Go types.
//
//go:embed status.ts
var statusType string

//go:embed plan.ts
var planTypes string

// HelperFile is the module rig.ts and its modules import rig(), profile() and the rest of the helper from.
const HelperFile = ".rig/aqt-rig.ts"

const helperHeader = "// Written by aqt-rig for an editor and tsc from aqt-rig's own helpers and .env.schema. Do not\n" +
	"// edit or commit it: rig.ts runs with the helpers built into aqt-rig.\n\n"

// WriteHelper writes .rig/aqt-rig.ts with the value types given.
func WriteHelper(ctx context.Context, repo string, types ValueTypes) error {
	text, err := Helper(ctx, repo, types)
	if err != nil {
		return err
	}
	if err := insideRepo(repo, filepath.Dir(filepath.FromSlash(HelperFile))); err != nil {
		return err
	}
	return writeInFolder(repo, HelperFile, []byte(text))
}

// writeInFolder writes data to the slash path name of the repo as writeInRoot does, in its folder,
// which insideRepo has allowed.
func writeInFolder(repo, name string, data []byte) (err error) {
	dir := filepath.Join(repo, filepath.FromSlash(path.Dir(name)))
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return err
	}
	// Opened at the folder, since a root refuses an absolute link on its way, even one that stays
	// inside the repo.
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, root.Close()) }()
	if err := writeInRoot(root, path.Base(name), data, 0o600); err != nil {
		return fmt.Errorf("in %s: %w", path.Dir(name), err)
	}
	return nil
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

// served is the module the build serves for "aqt-rig": the helper and the status and plan types.
// What Helper adds for the repo is types only, which the build removes.
var served = helper + statusType + planTypes

// Helper is the text of .rig/aqt-rig.ts for the repo: the helper, and the types written from the
// repo: those of its values, RepoPath from its files, SkillFolders from its folders of skills.
func Helper(ctx context.Context, repo string, types ValueTypes) (string, error) {
	files, err := repoFiles(ctx, repo)
	if err != nil {
		return "", fmt.Errorf("list the files of the repo: %w", err)
	}
	var tail strings.Builder
	tail.WriteString("\n// ---- Written for this repo: from .env.schema, the repo's files and the skills. ----\n")
	tail.WriteString(types.declarations())
	tail.WriteString("\n/** The files and folders of the repo. */\nexport type RepoPath = " + sourceUnion(files) + ";\n")
	tail.WriteString("\n/** The folders of the repo that hold skills, each with the names of its skills. */\nexport type SkillFolders = " + skillFolders(repo, files) + ";\n")
	return helperHeader + served + tail.String(), nil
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
	// publicNames is a TypeScript union, "never" for a schema with no public names.
	publicNames string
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
	if err := writeInFolder(tools.Repo, typesSchema, []byte(typesSchemaText)); err != nil {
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
	var public []string
	for _, name := range quotedName.FindAllStringSubmatch(found[2], -1) {
		public = append(public, name[1])
	}
	return ValueTypes{publicNames: stringUnion(public)}
}

// declarations are the TypeScript of the values: the types Varlock wrote, every name as public
// text when it wrote none, and no name without .env.schema.
func (v ValueTypes) declarations() string {
	switch {
	case v.publicNames != "":
		return "\nimport type { CoercedEnvSchema } from \"./" + path.Base(typesFile) + "\";\n" +
			"/** The values Varlock may show. */\n" +
			"type PublicNames = " + v.publicNames + ";\n" +
			"type Env = EnvOf<CoercedEnvSchema, PublicNames>;\n"
	case v.Loose != nil:
		return "\n/** Varlock wrote no types for .env.schema, so every name is allowed as public text. */\n" +
			"type Env = { readonly [name: string]: Var<string> & OptionalVar<string> };\n"
	}
	return "\n/** The repo has no .env.schema, so it declares no value. */\ntype Env = {};\n"
}

// skillFolders maps each folder of the repo with a skill directly in it, and each sync.commit
// folder of rig.yaml, which m.skills may name before it holds a skill, to the union of the names
// of its skills, never for none. It maps any folder to any name when there is no such folder. A
// folder in a dot folder is found only as a sync.commit folder, and no folder repoFiles skips is.
func skillFolders(repo string, files []string) string {
	folders := map[string]bool{}
	for _, file := range files {
		folder := path.Dir(path.Dir(file))
		dotted := slices.ContainsFunc(strings.Split(folder, "/"), func(name string) bool { return strings.HasPrefix(name, ".") })
		if path.Base(file) == config.SkillFile && folder != "." && !dotted && utf8.ValidString(folder) {
			folders[folder] = true
		}
	}
	rig, err := config.LoadRig(repo)
	if err != nil {
		rig = config.DefaultRig()
	}
	for _, commit := range rig.Sync.Commit {
		if folder := path.Clean(strings.Trim(commit, "/")); filepath.IsLocal(filepath.FromSlash(folder)) && utf8.ValidString(folder) {
			folders[folder] = true
		}
	}
	var entries strings.Builder
	for _, folder := range slices.Sorted(maps.Keys(folders)) {
		key, _ := json.Marshal(folder)
		fmt.Fprintf(&entries, "  readonly %s: %s;\n", key, stringUnion(config.SkillNames(filepath.Join(repo, filepath.FromSlash(folder)))))
	}
	if entries.Len() == 0 {
		return "{ readonly [folder: string]: string }"
	}
	return "{\n" + entries.String() + "}"
}

func stringUnion(names []string) string {
	quoted := make([]string, len(names))
	for i, name := range names {
		literal, _ := json.Marshal(name)
		quoted[i] = string(literal)
	}
	return cmp.Or(strings.Join(quoted, " | "), "never")
}
