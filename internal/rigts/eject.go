package rigts

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"maps"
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

// Ejected is what Eject did: the files it wrote or changed, and the places that still name the
// module outside an import or an import() with a plain string, which it left for a person.
type Ejected struct {
	Files     []string
	Untouched []string
}

// Eject copies a module of the library into the repo at lib/<module>, with a header that names the
// release and the module's digest, and points the repo's imports of aqt-rig/<module> at the copy.
// It checks every path it would write before it writes any, and refuses one a link leads to.
func Eject(ctx context.Context, repo, module, version string) (done Ejected, err error) {
	if !slices.Contains(libModules(), module) {
		return Ejected{}, fmt.Errorf("aqt-rig has no module %s; it has %s", module, strings.Join(libModules(), ", "))
	}
	root, err := os.OpenRoot(repo)
	if err != nil {
		return Ejected{}, err
	}
	defer func() { err = errors.Join(err, root.Close()) }()
	into := path.Join(EjectFolder, module)
	if linked := linkOnPath(root, into); linked != "" {
		return Ejected{}, fmt.Errorf("%s is a link, and eject writes only into folders of the repo", linked)
	}
	if _, err := root.Lstat(into); !errors.Is(err, fs.ErrNotExist) {
		return Ejected{}, fmt.Errorf("%s is there already; move it away to eject %s again", into, module)
	}
	rewrites, untouched, err := importRewrites(ctx, root, repo, module)
	if err != nil {
		return Ejected{}, err
	}
	header := fmt.Sprintf("// Copied from aqt-rig %s, module %s %s. This copy is the repo's own now; aqt-rig validate\n// says when the module built into aqt-rig differs from the one it was copied from.\n\n", version, module, moduleDigest(module))
	err = walkLib(module, func(file string, data []byte) error {
		done.Files = append(done.Files, path.Join(EjectFolder, file))
		return writeInRoot(root, path.Join(EjectFolder, file), []byte(header+string(data)), 0o600)
	})
	if err != nil {
		return done, err
	}
	for _, file := range slices.Sorted(maps.Keys(rewrites)) {
		if err := writeInRoot(root, file, rewrites[file].data, rewrites[file].perm); err != nil {
			return done, err
		}
		done.Files = append(done.Files, file)
	}
	done.Untouched = untouched
	return done, nil
}

// importRewrites reads the repo's code and gives, by file, the text with each import of
// aqt-rig/<module> pointed at lib/<module>, and the places that name the module otherwise. It
// fails on a file it would rewrite that a link leads to.
func importRewrites(ctx context.Context, root *os.Root, repo, module string) (map[string]rewrite, []string, error) {
	files, err := repoFiles(ctx, repo)
	if err != nil {
		return nil, nil, fmt.Errorf("list the files of the repo: %w", err)
	}
	name := regexp.QuoteMeta(helperName + "/" + module)
	specifier := regexp.MustCompile(`(\bfrom\s*|\bimport\s*\(\s*|\bimport\s+)("` + name + `(/[^"\s]*)?"|'` + name + `(/[^'\s]*)?')`)
	rewrites := map[string]rewrite{}
	var untouched []string
	for _, file := range files {
		if !code.MatchString(file) || strings.HasPrefix(file, EjectFolder+"/"+module+"/") {
			continue
		}
		linked := linkOnPath(root, file)
		data, err := os.ReadFile(filepath.Join(repo, filepath.FromSlash(file)))
		if err != nil {
			return nil, nil, err
		}
		rewritten := specifier.ReplaceAllStringFunc(string(data), func(match string) string {
			at := strings.IndexAny(match, `"'`)
			quoted := match[at:]
			target, ok := libModule(strings.TrimPrefix(quoted[1:len(quoted)-1], helperName+"/"))
			rel, err := filepath.Rel(path.Dir(file), path.Join(EjectFolder, target))
			if !ok || err != nil {
				return match
			}
			if rel = filepath.ToSlash(rel); !strings.HasPrefix(rel, ".") {
				rel = "./" + rel
			}
			return match[:at] + quoted[:1] + rel + quoted[:1]
		})
		for i, line := range strings.Split(rewritten, "\n") {
			if strings.Contains(line, helperName+"/"+module) {
				untouched = append(untouched, fmt.Sprintf("%s:%d", file, i+1))
			}
		}
		if rewritten == string(data) {
			continue
		}
		if linked != "" {
			return nil, nil, fmt.Errorf("%s imports %s/%s through the link %s; eject rewrites only files of the repo", file, helperName, module, linked)
		}
		info, err := root.Stat(file)
		if err != nil {
			return nil, nil, err
		}
		rewrites[file] = rewrite{[]byte(rewritten), info.Mode().Perm()}
	}
	return rewrites, untouched, nil
}

// rewrite is the new text of a file and the mode it keeps.
type rewrite struct {
	data []byte
	perm fs.FileMode
}

// linkOnPath names the first part of the slash path name below root that is neither a folder nor
// a regular file, such as a link or a junction, or is "".
func linkOnPath(root *os.Root, name string) string {
	parts := strings.Split(name, "/")
	for i := range parts {
		prefix := path.Join(parts[:i+1]...)
		info, err := root.Lstat(prefix)
		if err != nil {
			return ""
		}
		if !info.IsDir() && !info.Mode().IsRegular() {
			return prefix
		}
	}
	return ""
}

// Outdated says, for each module the repo has a copy of at lib/<module> whose module built into
// aqt-rig has changed since, which release the copy came from, in the order of the modules.
func Outdated(repo string) []string {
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
