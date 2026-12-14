package rigts

import (
	"context"
	"io/fs"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/Aquitano/aqt-rig/internal/git"
)

var skippedFolders = []string{".git", ".rig", "node_modules"}

const (
	maxDepth   = 3
	maxSources = 1000
)

// repoFiles lists the files a link may name, as slash paths from the root. In a git checkout the
// user chose they are the files git tracks or would track, since a file it ignores is on this
// machine only. A repo the user did not choose is walked without git, whose config there can start
// programs, so its ignored files are listed too.
func repoFiles(ctx context.Context, repo string, chosen bool) ([]string, error) {
	if chosen && git.InWorkTree(ctx, repo) {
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

// Try fewer levels until the editor needs at most maxSources union members.
func sourceUnion(files []string) string {
	for depth := maxDepth; depth > 0; depth-- {
		if union := sourcesAtDepth(files, depth); union != "" {
			return union
		}
	}
	return "string"
}

func sourcesAtDepth(files []string, depth int) string {
	paths, folders := map[string]bool{}, map[string]bool{}
	for _, file := range files {
		// A name that is not UTF-8 has no exact spelling in a JavaScript string.
		if !utf8.ValidString(file) {
			continue
		}
		remaining := depth
		for i, ch := range file {
			if ch != '/' {
				continue
			}
			paths[file[:i]] = true
			remaining--
			if remaining == 0 {
				folders[file[:i]] = true
				break
			}
		}
		if remaining > 0 {
			paths[file] = true
		}
		if len(paths)+len(folders) > maxSources {
			return ""
		}
	}
	union := stringUnion(slices.Sorted(maps.Keys(paths)))
	if len(folders) != 0 {
		union += " | PathIn<" + stringUnion(slices.Sorted(maps.Keys(folders))) + ">"
	}
	return union
}
