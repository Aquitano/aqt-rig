package rigts

import (
	"context"
	_ "embed"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/Aquitano/aqt-rig/internal/rigdata"
	"github.com/Aquitano/aqt-rig/internal/secrets"
)

//go:embed editor.ts
var liveTypes string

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

// WriteHelper installs the editor files. Projects without a mapper get a snapshot.
func WriteHelper(ctx context.Context, repo string, types ValueTypes) error {
	text := helperHeader + served + liveTypes
	if !types.live {
		var err error
		text, err = Helper(ctx, repo, types)
		if err != nil {
			return err
		}
	}
	if err := insideRepo(repo, filepath.Dir(filepath.FromSlash(HelperFile))); err != nil {
		return err
	}
	if !types.live {
		return writeInFolder(repo, HelperFile, []byte(text))
	}
	manifest, err := rigdata.Manifest()
	if err != nil {
		return err
	}
	root, err := os.OpenRoot(repo)
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()
	name := path.Join(rigdata.Package, "package.json")
	for _, file := range []string{name, rigdata.Index} {
		if link := linkOnPath(root, file); link != "" {
			return fmt.Errorf("cannot write the TypeScript mapper through the link %s", link)
		}
	}
	if err := writeInFolder(repo, HelperFile, []byte(text)); err != nil {
		return err
	}
	if err := writeInRoot(root, name, manifest, 0o600); err != nil {
		return err
	}
	return writeInRoot(root, rigdata.Index, []byte("// TypeScript asks aqt-rig for the current repo types here.\n"), 0o600)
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
	return helperHeader + served + types.declarations() + repositoryTypes(repo, files), nil
}

const (
	// typesSchema is the schema aqt-rig gives Varlock. It imports .env.schema and asks for its
	// types in typesFile, which auto=false keeps a plain varlock load from writing.
	typesSchema     = ".rig/varlock/.env.schema"
	typesFile       = ".rig/varlock-types.ts"
	typesSchemaText = "# Written by aqt-rig for Varlock. Do not edit or commit it.\n" +
		"# @import(../../.env.schema)\n" +
		"# @generateTsTypes(path=%s, auto=false, exposeEnv=local, processEnv=strict, importMetaEnv=strict)\n" +
		"# ---\n"
)

// ValueTypes are the types of the values .env.schema declares, for the helper. The zero value is a
// repo without values.
type ValueTypes struct {
	live      bool
	generated bool
	// Loose says why Varlock wrote no types, so that the helper allows every name as public text.
	Loose error
}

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
	_, err := codegen(ctx, tools, path.Dir(typesSchema), "../varlock-types.ts")
	return ValueTypes{generated: err == nil, Loose: err}
}

func codegen(ctx context.Context, tools secrets.Tools, dir, output string) (string, error) {
	// A link here leads into a folder of the owner's, whose .env.schema this one would replace.
	if info, err := os.Lstat(filepath.Join(tools.Repo, filepath.FromSlash(dir))); err == nil && !info.IsDir() {
		return "", fmt.Errorf("%s is no folder but a link or a file; remove it, since aqt-rig writes a schema of its own there", dir)
	}
	schema := fmt.Sprintf(typesSchemaText, output)
	if err := writeInFolder(tools.Repo, path.Join(dir, ".env.schema"), []byte(schema)); err != nil {
		return "", err
	}
	if err := tools.Codegen(ctx, dir+"/"); err != nil {
		return "", err
	}
	data, err := os.ReadFile(filepath.Join(tools.Repo, dir, output))
	if err != nil {
		return "", fmt.Errorf("varlock codegen wrote no %s: %w", output, err)
	}
	return string(data), nil
}

// declarations are the TypeScript of the values: the types Varlock wrote, every name as public
// text when it wrote none, and no name without .env.schema.
func (v ValueTypes) declarations() string {
	switch {
	case v.generated:
		return "\nimport type { CoercedEnvSchema, PublicCoercedEnvSchema as Public } from \"./" + path.Base(typesFile) + "\";\ntype Env = EnvOf<CoercedEnvSchema, Public>;\n"
	case v.Loose != nil:
		return "\n/** Varlock wrote no types for .env.schema, so every name is allowed as public text. */\n" +
			"type Env = { readonly [name: string]: OptionalVar<string> };\n"
	}
	return "\n/** The repo has no .env.schema, so it declares no value. */\ntype Env = {};\n"
}
