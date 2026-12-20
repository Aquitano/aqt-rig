package rigts

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/Aquitano/aqt-rig/internal/config"
	"github.com/Aquitano/aqt-rig/internal/rigdata"
	"github.com/Aquitano/aqt-rig/internal/secrets"
)

// editorProject supplies only the facts of this checkout. The TypeScript server
// opens it again on a watched change, and the engine never imports its output.
func editorProject(repo string) rigdata.Project {
	ctx, cancel := context.WithTimeout(context.Background(), secrets.TypeCheckTimeout)
	defer cancel()
	machines := filepath.Join(repo, config.MachinesFile)
	project := rigdata.Project{Watched: []string{
		filepath.Join(repo, rigdata.Index),
		machines,
		filepath.Join(repo, secrets.Schema),
		filepath.Join(repo, ".git", "index"),
		filepath.Join(repo, ".gitignore"),
	}}
	files, closeProject, err := editorFiles(ctx, repo)
	if err != nil {
		project.Err = fmt.Errorf("list the files of the repo: %w", err)
		return project
	}
	project.Close = closeProject
	for _, name := range files {
		switch name {
		case secrets.Schema, ".gitignore", config.MachinesFile:
			continue
		}
		if project.Close == nil || watchContents(name) {
			project.Watched = append(project.Watched, filepath.Join(repo, filepath.FromSlash(name)))
		}
	}
	for i, name := range project.Watched {
		project.Watched[i] = filepath.ToSlash(name)
	}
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
	// validate checks saved assignments in Go, even without TypeScript.
	if os.Getenv(rigdata.Once) != "1" && rigdata.UsesMapper(repo, ".yaml") {
		if info, err := os.Lstat(machines); err == nil && info.Mode().IsRegular() {
			project.Machines = filepath.ToSlash(machines)
			project.Text += "import type {} from \"../../machines.yaml\";\n"
		}
	}
	return project
}

func watchContents(name string) bool {
	base := filepath.Base(name)
	return base == config.SkillFile || base == ".gitignore" || base == ".env" || strings.HasPrefix(base, ".env.")
}

// Varlock writes only to a private scratch directory while producing the schema.
// The same relative import as the legacy helper keeps schema imports repo-relative.
func editorSchema(ctx context.Context, tools secrets.Tools) (string, error) {
	dir, err := os.MkdirTemp(filepath.Join(tools.Repo, ".rig"), "types-")
	if err != nil {
		return "", err
	}
	defer func() { _ = os.RemoveAll(dir) }()
	return codegen(ctx, tools, ".rig/"+filepath.Base(dir), "varlock-types.ts")
}
