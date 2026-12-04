package rigts

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/Aquitano/aqt-rig/internal/config"
	"github.com/Aquitano/aqt-rig/internal/git"
)

// FolderHelper is the file a module imports module() from to have its sources checked: tsc finds
// it under config.TypesDir through the rootDirs of tsconfig.json, and the loader serves the helpers for it.
const FolderHelper = "$rig.ts"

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
func writeFolderHelpers(ctx context.Context, repo string) (bool, error) {
	files, err := repoFiles(ctx, repo)
	if err != nil {
		return false, fmt.Errorf("list the files a module may link: %w", err)
	}
	tree := treeOf(files)
	if err := insideRepo(repo, filepath.FromSlash(config.TypesDir)); err != nil {
		return false, err
	}
	types := filepath.Join(repo, filepath.FromSlash(config.TypesDir))
	want := map[string][]byte{}
	for _, dir := range tree.typeScriptFolders() {
		if err := plainFolders(types, dir); err != nil {
			return false, err
		}
		want[filepath.Join(types, filepath.FromSlash(dir), FolderHelper)] = folderHelper(dir, tree.sources(dir))
	}
	// Stale helpers go first: on a file system that ignores case, a folder renamed only in case
	// still has its old spelling under types, and the new helper would be written into it.
	changed, err := removeStale(types, want)
	if err != nil {
		return changed, err
	}
	for file, text := range want {
		wrote, err := writeIfChanged(file, text)
		if err != nil {
			return changed, err
		}
		changed = changed || wrote
	}
	return changed, nil
}

// plainFolders fails when a folder between root and dir, a slash path below it, is a link or not
// a folder, since a helper written through a link could land outside the repo.
func plainFolders(root, dir string) error {
	at, rel := root, config.TypesDir
	for _, part := range strings.Split(dir, "/") {
		if part == "." {
			continue
		}
		at, rel = filepath.Join(at, part), path.Join(rel, part)
		info, err := os.Lstat(at)
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		if info.Mode().Type() != fs.ModeDir {
			return fmt.Errorf("%s is a link or a file, not a folder; aqt-rig build writes %s only into folders of its own inside the repo", rel, FolderHelper)
		}
	}
	return nil
}

// repoFiles lists the files a link may name, as slash paths from the root. In a git checkout
// they are the files git tracks or would track, since a file it ignores is on this machine only.
func repoFiles(ctx context.Context, repo string) ([]string, error) {
	if git.InWorkTree(ctx, repo) {
		files, err := git.Repo{Dir: repo}.Files(ctx)
		return slices.DeleteFunc(files, func(file string) bool {
			return slices.ContainsFunc(strings.Split(file, "/"), func(part string) bool { return slices.Contains(skipped, part) })
		}), err
	}
	var files []string
	err := filepath.WalkDir(repo, func(file string, d fs.DirEntry, err error) error {
		switch {
		case err != nil:
			return err
		case d.IsDir() && slices.Contains(skipped, d.Name()):
			return filepath.SkipDir
		case d.IsDir():
			return nil
		}
		rel, err := filepath.Rel(repo, file)
		files = append(files, filepath.ToSlash(rel))
		return err
	})
	return files, err
}

// tree is every folder that holds a listed file, by slash path from the root, with the names in
// it and whether each is a folder.
type tree map[string]map[string]bool

func treeOf(files []string) tree {
	t := tree{}
	for _, file := range files {
		// A JavaScript string holds UTF-16, so a name that is not UTF-8 has no exact spelling in it.
		if !utf8.ValidString(file) {
			continue
		}
		for child, folder := file, false; child != "."; child, folder = path.Dir(child), true {
			parent := path.Dir(child)
			if t[parent] == nil {
				t[parent] = map[string]bool{}
			}
			t[parent][path.Base(child)] = folder
		}
	}
	return t
}

func (t tree) typeScriptFolders() []string {
	var dirs []string
	for dir, names := range t {
		for name, folder := range names {
			if !folder && (strings.HasSuffix(name, ".ts") || strings.HasSuffix(name, ".mts")) {
				dirs = append(dirs, dir)
				break
			}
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
	for _, child := range slices.Sorted(maps.Keys(t[dir])) {
		name := prefix + child
		members = append(members, `"`+jsText(name, '"')+`"`)
		if !t[dir][child] {
			continue
		}
		if depth == 1 {
			members = append(members, "`"+jsText(name, '`')+"/${string}`")
			continue
		}
		members = append(members, t.below(path.Join(dir, child), name+"/", depth-1)...)
	}
	return members
}

// jsText escapes s for a JavaScript literal that quote encloses. A template literal reads a raw
// carriage return as a line feed, so every control character is an escape.
func jsText(s string, quote rune) string {
	var text strings.Builder
	for i, r := range s {
		switch {
		case r == '\\' || r == quote || quote == '`' && strings.HasPrefix(s[i:], "${"):
			text.WriteString(`\` + string(r))
		case r < 0x20 || r == '\u2028' || r == '\u2029':
			fmt.Fprintf(&text, `\u%04x`, r)
		default:
			text.WriteRune(r)
		}
	}
	return text.String()
}

func folderHelper(dir, sources string) []byte {
	up := strings.Repeat("../", strings.Count(config.TypesDir, "/"))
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

// removeStale deletes each FolderHelper under dir that aqt-rig wrote and want does not hold, and
// the folders that leaves empty.
func removeStale(dir string, want map[string][]byte) (bool, error) {
	root, err := os.OpenRoot(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	defer func() { _ = root.Close() }()
	var stale []string
	err = fs.WalkDir(root.FS(), ".", func(file string, d fs.DirEntry, err error) error {
		if err != nil || !d.Type().IsRegular() || d.Name() != FolderHelper || want[filepath.Join(dir, filepath.FromSlash(file))] != nil {
			return err
		}
		data, err := fs.ReadFile(root.FS(), file)
		if err == nil && bytes.HasPrefix(data, []byte(folderHelperHeader)) {
			stale = append(stale, file)
		}
		return err
	})
	if err != nil {
		return false, err
	}
	for _, file := range stale {
		if err := root.Remove(filepath.FromSlash(file)); err != nil {
			return false, err
		}
		if err := removeEmpty(root, path.Dir(file)); err != nil {
			return false, err
		}
	}
	return len(stale) > 0, nil
}

// removeEmpty removes folder, a slash path in root, and then each folder above it, while it is empty.
func removeEmpty(root *os.Root, folder string) error {
	for ; folder != "."; folder = path.Dir(folder) {
		if entries, err := fs.ReadDir(root.FS(), folder); err != nil || len(entries) > 0 {
			return nil //nolint:nilerr // A folder it cannot read is not one it emptied.
		}
		if err := root.Remove(filepath.FromSlash(folder)); err != nil {
			return err
		}
	}
	return nil
}
