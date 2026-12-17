package rigts

import (
	"bytes"
	"crypto/rand"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path"
	"slices"
	"strings"

	"github.com/Aquitano/aqt-rig/examples"
)

//go:embed lib/argus lib/cliproxy lib/git lib/t3code
var modules embed.FS

// The example must work as a checkout, so its agents module is the copy we ship.
var library = map[string]struct {
	root fs.FS
	dir  string
}{
	"agents":   {examples.ConfigRepo, "config-repo/lib"},
	"argus":    {modules, "lib"},
	"cliproxy": {modules, "lib"},
	"git":      {modules, "lib"},
	"t3code":   {modules, "lib"},
}

func libNames() string {
	return strings.Join(slices.Sorted(maps.Keys(library)), ", ")
}

// Resolve an old aqt-rig/<module> import as tsc would before pointing it at the local copy.
func libModule(specifier string) (string, bool) {
	name, _, _ := strings.Cut(specifier, "/")
	source, ok := library[name]
	if !ok || !fs.ValidPath(specifier) {
		return "", false
	}
	for _, file := range []string{specifier, specifier + ".ts", specifier + "/index.ts"} {
		if info, err := fs.Stat(source.root, path.Join(source.dir, file)); err == nil && !info.IsDir() {
			return file, true
		}
	}
	return "", false
}

// writeInRoot writes data with perm to the slash path name below root when its bytes differ,
// through a temporary file of its own that it renames into place. root follows no link out of its
// folder, so neither does the write.
func writeInRoot(root *os.Root, name string, data []byte, perm fs.FileMode) error {
	if old, err := root.ReadFile(name); err == nil && bytes.Equal(old, data) {
		return nil
	}
	if err := root.MkdirAll(path.Dir(name), 0o750); err != nil {
		return err
	}
	temp, file, err := createTemp(root, name)
	if err != nil {
		return err
	}
	_, err = file.Write(data)
	err = errors.Join(err, file.Close(), root.Chmod(temp, perm))
	if err == nil {
		err = root.Rename(temp, name)
	}
	if err != nil {
		return errors.Join(fmt.Errorf("write %s: %w", name, err), root.Remove(temp))
	}
	return nil
}

// createTemp creates a file beside name that did not exist before, as os.CreateTemp does.
func createTemp(root *os.Root, name string) (string, *os.File, error) {
	for {
		temp := path.Join(path.Dir(name), "."+path.Base(name)+"."+rand.Text())
		file, err := root.OpenFile(temp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if !errors.Is(err, fs.ErrExist) {
			return temp, file, err
		}
	}
}
