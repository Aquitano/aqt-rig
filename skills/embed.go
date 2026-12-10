// Package skills holds the aqt-rig agent skill, which aqt-rig skill prints and installs.
package skills

import (
	"embed"
	"fmt"
	"io/fs"
	"path"
	"slices"
)

// Name is the folder name of the aqt-rig agent skill.
const Name = "aqt-rig"

// Main is the file an agent loads first; the other files are references it points to.
const Main = "SKILL.md"

// Markdown is the embedded skills/aqt-rig/SKILL.md.
//
//go:embed aqt-rig/SKILL.md
var Markdown []byte

//go:embed aqt-rig/*.md
var folder embed.FS

// File is one file of the skill folder.
type File struct {
	Name string
	Data []byte
}

// Files are the files of the skill folder: SKILL.md first, then the references by name.
func Files() ([]File, error) {
	entries, err := fs.ReadDir(folder, Name)
	if err != nil {
		return nil, fmt.Errorf("read the embedded skill: %w", err)
	}
	files := make([]File, 0, len(entries))
	for _, entry := range entries {
		data, err := fs.ReadFile(folder, path.Join(Name, entry.Name()))
		if err != nil {
			return nil, fmt.Errorf("read the embedded skill: %w", err)
		}
		files = append(files, File{Name: entry.Name(), Data: data})
	}
	slices.SortStableFunc(files, func(a, b File) int {
		switch {
		case a.Name == Main:
			return -1
		case b.Name == Main:
			return 1
		}
		return 0
	})
	return files, nil
}
