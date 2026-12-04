package config

import (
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

// checkRootDirs reports a tsconfig.json whose rootDirs do not let tsc find ./$rig.ts.
func checkRootDirs(repo string, list *Errors) {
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
