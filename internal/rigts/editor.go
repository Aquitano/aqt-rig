package rigts

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/Aquitano/aqt-rig/internal/config"
	"github.com/Aquitano/aqt-rig/internal/git"
	"github.com/Aquitano/aqt-rig/internal/rigdata"
	"github.com/Aquitano/aqt-rig/internal/secrets"
)

// editorProject supplies only the facts of this checkout. The TypeScript server
// opens it again on a watched change, and the engine never imports its output.
func editorProject(repo string) rigdata.Project {
	ctx, cancel := context.WithTimeout(context.Background(), secrets.TypeCheckTimeout)
	defer cancel()
	index := ""
	if git.InWorkTree(ctx, repo) {
		index, _ = git.Repo{Dir: repo}.IndexFile(ctx)
	}
	project := rigdata.Project{Watched: watchedFiles(repo, index, nil, false)}
	files, closeProject, err := editorFiles(ctx, repo)
	if err != nil {
		project.Err = fmt.Errorf("list the files of the repo: %w", err)
		return project
	}
	project.Close = closeProject
	project.Watched = watchedFiles(repo, index, files, closeProject != nil)
	home := os.Getenv("AQT_RIG_HOME")
	if home == "" {
		home, err = os.UserHomeDir()
		if err != nil {
			project.Err = err
			return project
		}
	}
	tools := secrets.Tools{Repo: repo, Home: home, Getenv: os.Getenv, Environ: os.Environ()}
	schema := "export type CoercedEnvSchema = {}; export type PublicCoercedEnvSchema = {};\n"
	if tools.HasSchema() {
		schema, err = editorSchema(ctx, tools)
		if err != nil {
			project.Err = err
			return project
		}
	}
	project.Text = schema + repositoryTypes(repo, files)
	agentSchemaTypes(&project, home, files)
	// validate checks saved assignments in Go, even without TypeScript.
	if os.Getenv(rigdata.Once) != "1" && rigdata.UsesMapper(repo, ".yaml") {
		machines := filepath.Join(repo, config.MachinesFile)
		if info, err := os.Lstat(machines); err == nil && info.Mode().IsRegular() {
			project.Machines = filepath.ToSlash(machines)
			project.Text += "import type {} from \"../../machines.yaml\";\n"
		}
	}
	return project
}

// watchedFiles are the files that make TypeScript open the project again when they change. The
// directory watcher reports files that come and go, so only contents matter while it runs. index is
// the absolute path of git's index, or "" outside a checkout.
func watchedFiles(repo, index string, files []string, watcher bool) []string {
	names := []string{rigdata.Index, secrets.Schema, ".gitignore"}
	if !watcher {
		names = append(names, config.MachinesFile)
	}
	for _, name := range files {
		if !watcher || watchContents(name) {
			names = append(names, name)
		}
	}
	slices.Sort(names)
	names = slices.Compact(names)
	for i, name := range names {
		names[i] = filepath.ToSlash(filepath.Join(repo, filepath.FromSlash(name)))
	}
	if index != "" {
		names = append(names, filepath.ToSlash(index))
	}
	return names
}

// removeOldTypes removes the folders of mappers that were stopped while Varlock ran, as an editor
// stops one when it closes. One that is newer than Varlock may run belongs to another mapper.
func removeOldTypes(repo string) {
	parent := filepath.Join(repo, ".rig")
	if info, err := os.Lstat(parent); err != nil || !info.IsDir() {
		return
	}
	entries, _ := os.ReadDir(parent)
	for _, entry := range entries {
		if !strings.HasPrefix(entry.Name(), "types-") {
			continue
		}
		if info, err := entry.Info(); err == nil && info.IsDir() && time.Since(info.ModTime()) > 2*secrets.TypeCheckTimeout {
			_ = os.RemoveAll(filepath.Join(parent, entry.Name()))
		}
	}
}

func watchContents(name string) bool {
	base := filepath.Base(name)
	return base == config.SkillFile || base == ".gitignore" || base == ".env" || strings.HasPrefix(base, ".env.")
}

// Varlock writes only to a private scratch directory while producing the schema.
// The same relative import as the legacy helper keeps schema imports repo-relative.
func editorSchema(ctx context.Context, tools secrets.Tools) (string, error) {
	removeOldTypes(tools.Repo)
	dir, err := os.MkdirTemp(filepath.Join(tools.Repo, ".rig"), "types-")
	if err != nil {
		return "", err
	}
	defer func() { _ = os.RemoveAll(dir) }()
	return codegen(ctx, tools, ".rig/"+filepath.Base(dir), "varlock-types.ts")
}
