package config

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
)

// CopiedSkills reads the manifest of skills copied from other repos and returns their names.
// A missing manifest lists none.
func CopiedSkills(repo string, rig Rig) (map[string]bool, error) {
	path := filepath.Join(repo, filepath.FromSlash(rig.Sync.Manifest))
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return map[string]bool{}, nil
	}
	if err != nil {
		return nil, err
	}
	return ParseCopiedSkills(path, data)
}

// ParseCopiedSkills reads the names of copied skills from a manifest's content. Path names the
// manifest in errors.
func ParseCopiedSkills(path string, data []byte) (map[string]bool, error) {
	var manifest struct {
		Sources []struct {
			Skills map[string]string `json:"skills"`
		} `json:"sources"`
	}
	if err := json.Unmarshal(data, &manifest); err != nil {
		return nil, &Error{path, err}
	}
	names := map[string]bool{}
	for _, source := range manifest.Sources {
		for name := range source.Skills {
			names[name] = true
		}
	}
	return names, nil
}
