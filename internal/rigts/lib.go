package rigts

import (
	"bytes"
	"crypto/rand"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"strings"
)

// lib is the library of modules, such as agents, that aqt-rig module add copies into a repo.
//
//go:embed lib
var lib embed.FS

const libRoot = "lib"

// libFile says whether file, a slash path below the library's root, is a file of the library.
func libFile(file string) bool {
	if !fs.ValidPath(file) {
		return false
	}
	info, err := fs.Stat(lib, path.Join(libRoot, file))
	return err == nil && !info.IsDir()
}

// libModule is the file aqt-rig/<module> named in an import before add pointed it at the copy:
// the file, the file with .ts, or the index.ts of the folder, as tsc finds it.
func libModule(module string) (string, bool) {
	for _, file := range []string{module, module + ".ts", module + "/index.ts"} {
		if libFile(file) {
			return file, true
		}
	}
	return "", false
}

// libModules names the modules of the library, such as agents.
func libModules() []string {
	entries, _ := lib.ReadDir(libRoot)
	modules := make([]string, len(entries))
	for i, entry := range entries {
		modules[i] = entry.Name()
	}
	return modules
}

// walkLib calls fn with each file of the library below dir, by its slash path below the root.
func walkLib(dir string, fn func(file string, data []byte) error) error {
	return fs.WalkDir(lib, path.Join(libRoot, dir), func(name string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		data, err := lib.ReadFile(name)
		if err != nil {
			return err
		}
		return fn(strings.TrimPrefix(name, libRoot+"/"), data)
	})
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
