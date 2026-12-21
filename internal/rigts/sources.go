package rigts

import (
	"context"
	"encoding/json/v2"
	"io/fs"
	"maps"
	"math"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/Aquitano/aqt-rig/internal/config"
	"github.com/Aquitano/aqt-rig/internal/git"
)

var skippedFolders = []string{".git", ".rig", "node_modules"}

const (
	fallbackDepth = 3
	maxSources    = 1000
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

type repository struct {
	Paths   []string            `json:"paths"`
	Folders []string            `json:"folders"`
	Skills  map[string][]string `json:"skills"`
	Limited bool                `json:"limited"`
}

func repositoryTypes(repo string, files []string) string {
	data := sources(files)
	data.Skills = skillFolders(repo, files)
	literal, _ := json.Marshal(data, json.Deterministic(true))
	return "\nexport type Repository = " + string(literal) + ";\n"
}

// Try fewer levels until the editor needs at most maxSources union members.
func sources(files []string) repository {
	if exact, ok := sourcesAtDepth(files, math.MaxInt); ok {
		return exact
	}
	for depth := fallbackDepth; depth > 0; depth-- {
		if data, ok := sourcesAtDepth(files, depth); ok {
			return data
		}
	}
	return repository{Paths: []string{}, Folders: []string{}, Limited: true}
}

func sourcesAtDepth(files []string, depth int) (repository, bool) {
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
			return repository{}, false
		}
	}
	return repository{Paths: slices.Sorted(maps.Keys(paths)), Folders: slices.Sorted(maps.Keys(folders))}, true
}

// skillFolders records the paths a skill can have under each candidate source.
func skillFolders(repo string, files []string) map[string][]string {
	folders := map[string]bool{}
	for _, file := range files {
		if path.Base(file) != config.SkillFile {
			continue
		}
		for _, folder := range []string{path.Dir(path.Dir(file)), path.Dir(path.Dir(path.Dir(file)))} {
			dotted := slices.ContainsFunc(strings.Split(folder, "/"), func(name string) bool { return strings.HasPrefix(name, ".") })
			if folder != "." && !dotted && utf8.ValidString(folder) {
				folders[folder] = true
			}
		}
	}
	out := map[string][]string{}
	for folder := range folders {
		names := config.SkillFolders(filepath.Join(repo, filepath.FromSlash(folder)))
		names = slices.DeleteFunc(names, func(name string) bool { return !utf8.ValidString(name) })
		if len(names) > 0 {
			out[folder] = names
		}
	}
	return out
}
