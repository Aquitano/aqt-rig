package rigts

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

// EjectFolder is where eject copies a module of the library into the repo.
const EjectFolder = "lib"

var ejectedHeader = regexp.MustCompile(`^// Copied from aqt-rig (\S+), module (\S+) ([0-9a-f]+)\.`)

// Eject copies a module of the library into the repo at lib/<module>, with a header that names the
// release and the module's digest, and points the repo's imports of aqt-rig/<module> at the copy.
// It returns the files it wrote or changed, as slash paths in the repo.
func Eject(ctx context.Context, repo, module, version string) ([]string, error) {
	if !slices.Contains(libModules(), module) {
		return nil, fmt.Errorf("aqt-rig has no module %s; it has %s", module, strings.Join(libModules(), ", "))
	}
	into := path.Join(EjectFolder, module)
	if _, err := os.Lstat(filepath.Join(repo, filepath.FromSlash(into))); !errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("%s is there already; move it away to eject %s again", into, module)
	}
	header := fmt.Sprintf("// Copied from aqt-rig %s, module %s %s. This copy is the repo's own now; aqt-rig validate\n// says when the module built into aqt-rig differs from the one it was copied from.\n\n", version, module, moduleDigest(module))
	var copied []string
	err := walkLib(module, func(file string, data []byte) error {
		copied = append(copied, path.Join(EjectFolder, file))
		_, err := writeIfChanged(filepath.Join(repo, EjectFolder, filepath.FromSlash(file)), []byte(header+string(data)))
		return err
	})
	if err != nil {
		return copied, err
	}
	pointed, err := pointImportsAt(ctx, repo, module)
	return append(pointed, copied...), err
}

// pointImportsAt rewrites the imports of aqt-rig/<module> in the repo's code to relative paths of
// lib/<module>, and returns the files it changed.
func pointImportsAt(ctx context.Context, repo, module string) ([]string, error) {
	files, err := repoFiles(ctx, repo)
	if err != nil {
		return nil, fmt.Errorf("list the files of the repo: %w", err)
	}
	imports := regexp.MustCompile(`["']` + regexp.QuoteMeta(helperName+"/"+module) + `(/[^"'\s]*)?["']`)
	var changed []string
	for _, file := range files {
		if !code.MatchString(file) || strings.HasPrefix(file, EjectFolder+"/"+module+"/") {
			continue
		}
		data, err := os.ReadFile(filepath.Join(repo, filepath.FromSlash(file)))
		if err != nil {
			return changed, err
		}
		rewritten := imports.ReplaceAllStringFunc(string(data), func(spec string) string {
			quote, name := spec[:1], spec[1:len(spec)-1]
			target, ok := libModule(strings.TrimPrefix(name, helperName+"/"))
			if !ok {
				return spec
			}
			rel, err := filepath.Rel(path.Dir(file), path.Join(EjectFolder, target))
			if err != nil {
				return spec
			}
			if rel = filepath.ToSlash(rel); !strings.HasPrefix(rel, ".") {
				rel = "./" + rel
			}
			return quote + rel + quote
		})
		if rewritten == string(data) {
			continue
		}
		if err := os.WriteFile(filepath.Join(repo, filepath.FromSlash(file)), []byte(rewritten), 0o600); err != nil {
			return changed, err
		}
		changed = append(changed, file)
	}
	return changed, nil
}

// Ejected says, for each module the repo has a copy of at lib/<module> whose module built into
// aqt-rig has changed since, which release the copy came from, in the order of the modules.
func Ejected(repo string) []string {
	var differs []string
	for _, module := range libModules() {
		data, err := os.ReadFile(filepath.Join(repo, EjectFolder, module, "index.ts"))
		if err != nil {
			continue
		}
		if m := ejectedHeader.FindStringSubmatch(string(data)); m != nil && m[2] == module && m[3] != moduleDigest(module) {
			differs = append(differs, fmt.Sprintf("%s/%s came from aqt-rig %s, and the %s module built into this aqt-rig differs from it", EjectFolder, module, m[1], module))
		}
	}
	return differs
}

// moduleDigest names the content of a module of the library: its files' paths and bytes.
func moduleDigest(module string) string {
	sum := sha256.New()
	_ = walkLib(module, func(file string, data []byte) error {
		fmt.Fprintf(sum, "%s\x00%d\x00", path.Join(libRoot, file), len(data))
		_, err := sum.Write(data)
		return err
	})
	return hex.EncodeToString(sum.Sum(nil))[:12]
}
