package rigts

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/Aquitano/aqt-rig/internal/config"
)

// CheckExtensions lists each file of code under extensions/ that imports or re-exports the bare
// name "aqt-rig", on the line of the import. tsc finds the name through the paths of
// tsconfig.json, but Node, which runs an extension, does not, so the extension fails on every run.
func CheckExtensions(repo string) (config.Errors, error) {
	root, err := os.OpenRoot(repo)
	if err != nil {
		return nil, fmt.Errorf("read the extensions: %w", err)
	}
	defer func() { _ = root.Close() }()
	var list config.Errors
	err = fs.WalkDir(root.FS(), config.ExtensionsDir, func(name string, d fs.DirEntry, err error) error {
		switch {
		case name == config.ExtensionsDir && errors.Is(err, fs.ErrNotExist):
			return nil
		case err != nil:
			return err
		case d.IsDir() && slices.Contains(skippedFolders, d.Name()):
			return fs.SkipDir
		case !d.Type().IsRegular() || !code.MatchString(name):
			return nil
		case strings.HasSuffix(name, ".d.ts") || strings.HasSuffix(name, ".d.mts"):
			// Node never loads a declaration file, which may augment the module "aqt-rig".
			return nil
		}
		data, err := root.ReadFile(name)
		if err != nil {
			return err
		}
		if line := specifierLine(name, string(data), helperName); line > 0 {
			helper := strings.Repeat("../", strings.Count(name, "/")) + HelperFile
			list = append(list, &config.Error{Path: filepath.Join(repo, filepath.FromSlash(name)), Line: line, Message: fmt.Sprintf("imports %q, which tsc finds through the paths of tsconfig.json and Node does not, so the extension fails on every run; import %q instead", helperName, helper)})
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("read the extensions: %w", err)
	}
	return list, nil
}
