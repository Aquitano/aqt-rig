package rigdata

import (
	"bytes"
	"encoding/json/v2"
	"fmt"
	"os"
	"path/filepath"
	"slices"
)

const (
	Argument = "__map-rig-data"
	Package  = "./.rig/mapper"
	Index    = ".rig/mapper/repo.aqt"
	Once     = "AQT_RIG_MAPPER_ONCE"
)

// Manifest points the editor at the same executable that generated the helper.
func Manifest() ([]byte, error) {
	self, err := os.Executable()
	if err != nil {
		return nil, fmt.Errorf("find aqt-rig for the TypeScript content mapper: %w", err)
	}
	return json.Marshal(map[string]any{
		"name": "aqt-rig-data", "version": "1.0.0",
		"typescript": map[string]any{"contentMapper": map[string]any{
			"exec": []string{self, Argument}, "dynamicConfig": true, "extensions": append(mapped, ".aqt"), "compilerOptions": []string{},
		}},
	}, json.Deterministic(true))
}

// --runExternalCode allows every mapper the project names to start a program.
// Enable it only for a standalone project with a single registration of our own mapper.
func UsesMapper(repo string, required ...string) bool {
	var project struct {
		Extends    any   `json:"extends"`
		References []any `json:"references"`
		Mappers    []struct {
			Package    string   `json:"package"`
			Extensions []string `json:"extensions"`
		} `json:"contentMappers"`
	}
	config, err := os.ReadFile(filepath.Join(repo, "tsconfig.json"))
	if err != nil || json.Unmarshal(config, &project) != nil || project.Extends != nil || len(project.References) > 0 {
		return false
	}
	if len(project.Mappers) != 1 || project.Mappers[0].Package != Package {
		return false
	}
	extensions := project.Mappers[0].Extensions
	if extensions == nil {
		return true
	}
	for _, extension := range required {
		if !slices.Contains(extensions, extension) {
			return false
		}
	}
	return slices.Contains(extensions, ".aqt")
}

func MapperReady(repo string) bool {
	if !UsesMapper(repo) {
		return false
	}
	want, err := Manifest()
	if err != nil {
		return false
	}
	for _, name := range []string{".rig", Package, filepath.Join(Package, "package.json")} {
		info, err := os.Lstat(filepath.Join(repo, name))
		if err != nil || info.Mode()&os.ModeSymlink != 0 {
			return false
		}
	}
	got, err := os.ReadFile(filepath.Join(repo, Package, "package.json"))
	return err == nil && bytes.Equal(got, want)
}
