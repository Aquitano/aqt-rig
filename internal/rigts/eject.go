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
	changed, err := pointImportsAt(ctx, repo, module)
	if err != nil {
		return changed, err
	}
	header := fmt.Sprintf("// Copied from aqt-rig %s, module %s %s. This copy is the repo's own now; aqt-rig validate\n// says when the module built into aqt-rig differs from the one it was copied from.\n\n", version, module, moduleDigest(module))
	err = fs.WalkDir(lib, path.Join(libRoot, module), func(name string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		data, err := lib.ReadFile(name)
		if err != nil {
			return err
		}
		file := path.Join(EjectFolder, strings.TrimPrefix(name, libRoot+"/"))
		target := filepath.Join(repo, filepath.FromSlash(file))
		if err := os.MkdirAll(filepath.Dir(target), 0o750); err != nil {
			return err
		}
		changed = append(changed, file)
		return os.WriteFile(target, []byte(header+string(data)), 0o600)
	})
	return changed, err
}

// pointImportsAt rewrites the imports of aqt-rig/<module> in the repo's code to relative paths of
// lib/<module>, and returns the files it changed.
func pointImportsAt(ctx context.Context, repo, module string) ([]string, error) {
	files, err := repoFiles(ctx, repo)
	if err != nil {
		return nil, fmt.Errorf("list the files of the repo: %w", err)
	}
	var changed []string
	for _, file := range files {
		if !code.MatchString(file) {
			continue
		}
		data, err := os.ReadFile(filepath.Join(repo, filepath.FromSlash(file)))
		if err != nil {
			return changed, err
		}
		rewritten := importOf(module).ReplaceAllStringFunc(string(data), func(spec string) string {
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

// Ejected says, for each module of the library the repo has a copy of at lib/<module>, the
// release it was copied from when the module built into aqt-rig differs from that copy's.
func Ejected(repo string) map[string]string {
	differs := map[string]string{}
	for _, module := range libModules() {
		data, err := os.ReadFile(filepath.Join(repo, EjectFolder, module, "index.ts"))
		if err != nil {
			continue
		}
		if m := ejectedHeader.FindStringSubmatch(string(data)); m != nil && m[2] == module && m[3] != moduleDigest(module) {
			differs[module] = m[1]
		}
	}
	return differs
}

func importOf(module string) *regexp.Regexp {
	return regexp.MustCompile(`["']` + regexp.QuoteMeta(helperName+"/"+module) + `(/[^"'\s]*)?["']`)
}

// moduleDigest names the content of a module of the library: its files' paths and bytes.
func moduleDigest(module string) string {
	sum := sha256.New()
	_ = fs.WalkDir(lib, path.Join(libRoot, module), func(name string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		data, err := lib.ReadFile(name)
		fmt.Fprintf(sum, "%s\x00%d\x00", name, len(data))
		sum.Write(data)
		return err
	})
	return hex.EncodeToString(sum.Sum(nil))[:12]
}
