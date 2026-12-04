package config

import (
	"bytes"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/tailscale/hujson"
)

// TypesDir holds, for each folder of a TypeScript repo that holds TypeScript, the $rig.ts that
// types the sources of that folder. tsconfig.json finds it through rootDirs.
const TypesDir = ".rig/types"

const tsconfigFile = "tsconfig.json"

// SkippedFolders hold no TypeScript of the repo's own and no source a module may name.
var SkippedFolders = []string{".git", ".rig", "node_modules"}

// checkRootDirs reports a tsconfig.json whose rootDirs do not let tsc find ./$rig.ts, in a repo
// that imports it.
func checkRootDirs(repo string, list *Errors) {
	if !importsFolderHelper(repo) {
		return
	}
	file := filepath.Join(repo, tsconfigFile)
	data, err := os.ReadFile(file)
	if errors.Is(err, fs.ErrNotExist) {
		return
	}
	var tsconfig struct {
		CompilerOptions struct {
			RootDirs []string `json:"rootDirs"`
		} `json:"compilerOptions"`
	}
	if err == nil {
		data, err = hujson.Standardize(data)
	}
	if err == nil {
		err = json.Unmarshal(data, &tsconfig)
	}
	if err != nil {
		*list = append(*list, &Error{Path: file, Message: "cannot be read: " + err.Error()})
		return
	}
	dirs := make([]string, 0, len(tsconfig.CompilerOptions.RootDirs))
	for _, dir := range tsconfig.CompilerOptions.RootDirs {
		dirs = append(dirs, path.Clean(strings.ReplaceAll(dir, `\`, "/")))
	}
	if slices.Contains(dirs, ".") && slices.Contains(dirs, TypesDir) {
		return
	}
	*list = append(*list, &Error{Path: file, Message: `compilerOptions has no "rootDirs": [".", "` + TypesDir + `"], ` +
		"so tsc cannot find ./$rig.ts and checks no link or generate source; add that line to compilerOptions"})
}

// importsFolderHelper says whether a .ts or .mts file of the repo holds "./$rig.ts" or './$rig.ts',
// as each import of it does. A file it cannot read imports nothing.
func importsFolderHelper(repo string) bool {
	root, err := os.OpenRoot(repo)
	if err != nil {
		return false
	}
	defer func() { _ = root.Close() }()
	found := false
	_ = fs.WalkDir(root.FS(), ".", func(file string, d fs.DirEntry, err error) error {
		switch {
		case err != nil:
			return nil //nolint:nilerr // A folder it cannot read imports nothing.
		case d.IsDir() && file != "." && slices.Contains(SkippedFolders, d.Name()):
			return fs.SkipDir
		case !d.Type().IsRegular() || !strings.HasSuffix(file, ".ts") && !strings.HasSuffix(file, ".mts"):
			return nil
		}
		data, err := fs.ReadFile(root.FS(), file)
		found = err == nil && (bytes.Contains(data, []byte(`"./$rig.ts"`)) || bytes.Contains(data, []byte(`'./$rig.ts'`)))
		if found {
			return fs.SkipAll
		}
		return nil
	})
	return found
}
