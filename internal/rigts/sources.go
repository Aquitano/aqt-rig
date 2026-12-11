package rigts

import (
	"context"
	"fmt"
	"io/fs"
	"maps"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/Aquitano/aqt-rig/internal/git"
)

// RepoPath lists paths up to maxDepth below the root, and fewer levels when that would be more
// than maxSources, so a large tree costs tsc a bounded union.
// skippedFolders hold nothing rig.ts may name.
var skippedFolders = []string{".git", ".rig", "node_modules"}

const (
	maxDepth   = 3
	maxSources = 1000
)

// repoFiles lists the files a link may name, as slash paths from the root. In a git checkout
// they are the files git tracks or would track, since a file it ignores is on this machine only.
func repoFiles(ctx context.Context, repo string) ([]string, error) {
	if git.InWorkTree(ctx, repo) {
		files, err := git.Repo{Dir: repo}.Files(ctx)
		return slices.DeleteFunc(files, func(file string) bool {
			return slices.ContainsFunc(strings.Split(file, "/"), func(part string) bool { return slices.Contains(skippedFolders, part) })
		}), err
	}
	var files []string
	err := filepath.WalkDir(repo, func(file string, d fs.DirEntry, err error) error {
		switch {
		case err != nil:
			return err
		case d.IsDir() && slices.Contains(skippedFolders, d.Name()):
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

// sources is the TypeScript union of the paths below dir: every file and folder to some depth,
// and any path inside a folder at that depth.
func (t tree) sources(dir string) string {
	if len(t[dir]) == 0 {
		return "never"
	}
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
