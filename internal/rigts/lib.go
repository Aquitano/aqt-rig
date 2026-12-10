package rigts

import (
	"bytes"
	"context"
	"crypto/rand"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
)

// lib is the library a config repo imports as aqt-rig/<module>, such as aqt-rig/agents.
//
//go:embed lib
var lib embed.FS

const libRoot = "lib"

// LibFolder is where the library's modules resolve in the repo, and where it is written for an
// editor and tsc.
const LibFolder = ".rig/lib"

const libHeader = "// Written by aqt-rig %s from the library built into it, for an editor and tsc. Do not edit or\n" +
	"// commit it: rig.ts runs the copy built into aqt-rig. aqt-rig module add %s makes the module the repo's own.\n\n"

var writtenByLib = regexp.MustCompile(`^// Written by aqt-rig \S+ from the library built into it,`)

// libFile says whether file, a slash path below the library's root, is a file of the library.
func libFile(file string) bool {
	if !fs.ValidPath(file) {
		return false
	}
	info, err := fs.Stat(lib, path.Join(libRoot, file))
	return err == nil && !info.IsDir()
}

// libModule is the file an import of aqt-rig/<module> names: the file, the file with .ts, or the
// index.ts of the folder, as tsc finds it through the path tsconfig.json maps aqt-rig/* to.
func libModule(module string) (string, bool) {
	for _, file := range []string{module, module + ".ts", module + "/index.ts"} {
		if libFile(file) {
			return file, true
		}
	}
	return "", false
}

// libModules names the modules of the library, such as agents, which a repo imports as aqt-rig/agents.
func libModules() []string {
	entries, _ := lib.ReadDir(libRoot)
	modules := make([]string, len(entries))
	for i, entry := range entries {
		modules[i] = entry.Name()
	}
	return modules
}

// walkLib calls fn with each file of the library below dir, by its slash path below the root.
func walkLib(dir string, fn func(file string, data []byte) error) error {
	return fs.WalkDir(lib, path.Join(libRoot, dir), func(name string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		data, err := lib.ReadFile(name)
		if err != nil {
			return err
		}
		return fn(strings.TrimPrefix(name, libRoot+"/"), data)
	})
}

// WriteLib writes the library into .rig/lib, each file only when its bytes differ, with a header
// that names the release, and removes a file it wrote there that the library no longer has.
func WriteLib(repo, version string) error {
	if err := insideRepo(repo, filepath.FromSlash(LibFolder)); err != nil {
		return err
	}
	dir := filepath.Join(repo, filepath.FromSlash(LibFolder))
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return err
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	err = walkLib("", func(file string, _ []byte) error {
		if linked := linkOnPath(root, file); linked != "" {
			return fmt.Errorf("%s/%s is a link, and aqt-rig writes %s only into folders of its own", LibFolder, linked, LibFolder)
		}
		return nil
	})
	if err == nil {
		err = walkLib("", func(file string, data []byte) error {
			module, _, _ := strings.Cut(file, "/")
			return writeInRoot(root, file, []byte(fmt.Sprintf(libHeader, version, module)+string(data)), 0o600)
		})
	}
	if err != nil {
		return errors.Join(err, root.Close())
	}
	err = fs.WalkDir(root.FS(), ".", func(file string, d fs.DirEntry, err error) error {
		if err != nil || !d.Type().IsRegular() || libFile(file) {
			return err
		}
		if data, err := root.ReadFile(file); err != nil || !writtenByLib.Match(data) {
			return err
		}
		return root.Remove(file)
	})
	return errors.Join(err, root.Close())
}

// writeInRoot writes data with perm to the slash path name below root when its bytes differ,
// through a temporary file of its own that it renames into place. root follows no link out of its
// folder, so neither does the write.
func writeInRoot(root *os.Root, name string, data []byte, perm fs.FileMode) error {
	if old, err := root.ReadFile(name); err == nil && bytes.Equal(old, data) {
		return nil
	}
	if err := root.MkdirAll(path.Dir(name), 0o750); err != nil {
		return err
	}
	temp, file, err := createTemp(root, name)
	if err != nil {
		return err
	}
	_, err = file.Write(data)
	err = errors.Join(err, file.Close(), root.Chmod(temp, perm))
	if err == nil {
		err = root.Rename(temp, name)
	}
	if err != nil {
		return errors.Join(fmt.Errorf("write %s: %w", name, err), root.Remove(temp))
	}
	return nil
}

// createTemp creates a file beside name that did not exist before, as os.CreateTemp does.
func createTemp(root *os.Root, name string) (string, *os.File, error) {
	for {
		temp := path.Join(path.Dir(name), "."+path.Base(name)+"."+rand.Text())
		file, err := root.OpenFile(temp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if !errors.Is(err, fs.ErrExist) {
			return temp, file, err
		}
	}
}

var libImport = regexp.MustCompile(`["']` + regexp.QuoteMeta(helperName) + `/`)

// UnmappedLibImport names a file of the repo that imports aqt-rig/<module> when the repo's
// tsconfig.json maps no "aqt-rig/*", so tsc cannot find what the build serves, and is "" otherwise.
func UnmappedLibImport(ctx context.Context, repo string) string {
	data, err := os.ReadFile(filepath.Join(repo, "tsconfig.json"))
	if err != nil {
		return ""
	}
	var tsconfig struct {
		CompilerOptions struct {
			Paths map[string]json.RawMessage `json:"paths"`
		} `json:"compilerOptions"`
	}
	if json.Unmarshal(jsonOfJSONC(data), &tsconfig) != nil {
		return ""
	}
	if _, mapped := tsconfig.CompilerOptions.Paths[helperName+"/*"]; mapped {
		return ""
	}
	files, _ := repoFiles(ctx, repo)
	for _, file := range files {
		if !code.MatchString(file) {
			continue
		}
		if data, err := os.ReadFile(filepath.Join(repo, filepath.FromSlash(file))); err == nil && libImport.Match(data) {
			return file
		}
	}
	return ""
}

// jsonOfJSONC is the JSON of a file tsc reads, such as tsconfig.json, without its comments and
// without a comma before a closing bracket, which tsc allows and JSON does not.
func jsonOfJSONC(data []byte) []byte {
	var out []byte
	for i := 0; i < len(data); {
		rest := data[i:]
		var skip int
		switch {
		case rest[0] == '"':
			skip = stringLength(rest)
			out = append(out, rest[:skip]...)
		case bytes.HasPrefix(rest, []byte("//")):
			skip = through(rest, "\n")
		case bytes.HasPrefix(rest, []byte("/*")):
			skip = through(rest, "*/")
		default:
			skip = 1
			out = append(out, rest[0])
		}
		i += skip
	}
	return trailingComma.ReplaceAll(out, []byte("$1"))
}

var trailingComma = regexp.MustCompile(`,(\s*[}\]])`)

// through is the length of text up to and with the first end in it, or of all of text.
func through(text []byte, end string) int {
	if i := bytes.Index(text, []byte(end)); i >= 0 {
		return i + len(end)
	}
	return len(text)
}

// stringLength is the length of the JSON string text starts with, its quotes included.
func stringLength(text []byte) int {
	for i := 1; i < len(text); i++ {
		switch text[i] {
		case '\\':
			i++
		case '"':
			return i + 1
		}
	}
	return len(text)
}
