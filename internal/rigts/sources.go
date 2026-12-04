package rigts

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

// FolderHelper is the file a module imports module() from to have its sources checked: tsc finds
// it under TypesDir through the rootDirs of tsconfig.json, and the loader serves the helpers for it.
const FolderHelper = "$rig.ts"

// TypesDir holds a FolderHelper for each folder of the repo that holds TypeScript.
const TypesDir = ".rig/types"

const folderHelperHeader = "// Written by aqt-rig for an editor and tsc: the files and folders a module in this folder may\n" +
	"// link or generate from. Do not edit or commit it; aqt-rig build writes it again.\n\n"

// A folder's sources list paths up to maxDepth below it, and fewer levels when that would be more
// than maxSources, so a large tree costs tsc a bounded union per folder.
const (
	maxDepth   = 3
	maxSources = 1000
)

var skipped = []string{".git", ".rig", "node_modules"}

// writeFolderHelpers writes a FolderHelper for each folder that holds TypeScript and removes the
// ones whose folder no longer does.
func writeFolderHelpers(repo string) (bool, error) {
	tree, err := readTree(repo)
	if err != nil {
		return false, err
	}
	if err := insideRepo(repo, filepath.FromSlash(TypesDir)); err != nil {
		return false, err
	}
	want := map[string][]byte{}
	for _, dir := range tree.typeScriptFolders() {
		want[filepath.Join(repo, filepath.FromSlash(TypesDir), filepath.FromSlash(dir), FolderHelper)] = folderHelper(dir, tree.sources(dir))
	}
	changed := false
	for file, text := range want {
		wrote, err := writeIfChanged(file, text)
		if err != nil {
			return changed, err
		}
		changed = changed || wrote
	}
	removed, err := removeStale(filepath.Join(repo, filepath.FromSlash(TypesDir)), want)
	return changed || removed, err
}

// tree is every folder of the repo, by slash path from the root, with the names in it.
type tree map[string][]entry

type entry struct {
	name   string
	folder bool
}

func readTree(repo string) (tree, error) {
	t := tree{}
	err := filepath.WalkDir(repo, func(file string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if file == repo {
			return nil
		}
		if d.IsDir() && slices.Contains(skipped, d.Name()) {
			return filepath.SkipDir
		}
		rel, err := filepath.Rel(repo, file)
		if err != nil {
			return err
		}
		parent := path.Dir(filepath.ToSlash(rel))
		t[parent] = append(t[parent], entry{name: d.Name(), folder: d.IsDir()})
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("list the files a module may link: %w", err)
	}
	return t, nil
}

func (t tree) typeScriptFolders() []string {
	var dirs []string
	for dir, entries := range t {
		if slices.ContainsFunc(entries, func(e entry) bool {
			return !e.folder && (strings.HasSuffix(e.name, ".ts") || strings.HasSuffix(e.name, ".mts"))
		}) {
			dirs = append(dirs, dir)
		}
	}
	slices.Sort(dirs)
	return dirs
}

// sources is the TypeScript union of what a module in dir may name as a source: every file and
// folder below it to some depth, and any path inside a folder at that depth.
func (t tree) sources(dir string) string {
	for depth := maxDepth; depth > 0; depth-- {
		if members := t.below(dir, "", depth); len(members) <= maxSources {
			return strings.Join(members, " | ")
		}
	}
	return "string"
}

func (t tree) below(dir, prefix string, depth int) []string {
	var members []string
	for _, e := range t[dir] {
		name := prefix + e.name
		members = append(members, strconv.Quote(name))
		if !e.folder || len(t[path.Join(dir, e.name)]) == 0 {
			continue
		}
		if depth == 1 {
			members = append(members, "`"+templateText(name)+"/${string}`")
			continue
		}
		members = append(members, t.below(path.Join(dir, e.name), name+"/", depth-1)...)
	}
	return members
}

func templateText(s string) string {
	return strings.NewReplacer(`\`, `\\`, "`", "\\`", "${", `\${`).Replace(s)
}

func folderHelper(dir, sources string) []byte {
	up := strings.Repeat("../", strings.Count(TypesDir, "/"))
	if dir != "." {
		up += strings.Repeat("../", strings.Count(dir, "/")+1)
	}
	helper := strconv.Quote(up + path.Base(HelperFile))
	return []byte(folderHelperHeader +
		"import type { Module, ModuleSpec } from " + helper + ";\n" +
		"export * from " + helper + ";\n\n" +
		"/** A file or folder in " + strconv.Quote(dir) + ", where this module's paths start. */\n" +
		"export type Source = " + sources + ";\n\n" +
		"/** Declares a module. Pass import.meta, so its paths are relative to this file's folder. */\n" +
		"export declare function module(meta: ImportMeta, spec: ModuleSpec<Source>): Module;\n")
}

// removeStale deletes each FolderHelper under dir that want does not hold, and the folders that
// leaves empty.
func removeStale(dir string, want map[string][]byte) (bool, error) {
	var stale, folders []string
	err := filepath.WalkDir(dir, func(file string, d fs.DirEntry, err error) error {
		switch {
		case errors.Is(err, fs.ErrNotExist) && file == dir:
			return filepath.SkipAll
		case err != nil:
			return err
		case d.IsDir():
			folders = append(folders, file)
		case want[file] == nil:
			stale = append(stale, file)
		}
		return nil
	})
	if err != nil {
		return false, err
	}
	for _, file := range stale {
		if err := os.Remove(file); err != nil {
			return false, err
		}
	}
	slices.Reverse(folders)
	for _, folder := range folders[:max(len(folders)-1, 0)] {
		if entries, err := os.ReadDir(folder); err == nil && len(entries) == 0 {
			if err := os.Remove(folder); err != nil {
				return false, err
			}
		}
	}
	return len(stale) > 0, nil
}
