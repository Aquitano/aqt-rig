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
	"unicode/utf8"

	"github.com/evanw/esbuild/pkg/api"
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
		if err := writeInRoot(root, path.Join(EjectFolder, file), []byte(header+string(data)), 0o600); err != nil {
			return err
		}
		done.Files = append(done.Files, path.Join(EjectFolder, file))
		return nil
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
		rewritten, err := pointSpecifiers(file, string(data), module)
		if err != nil {
			return nil, nil, err
		}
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

// pointSpecifiers rewrites each module specifier of aqt-rig/<module> in the code of file to the
// relative path of its copy in lib/<module>. esbuild finds the specifiers by the syntax of the
// file, as a build reads it, so a string that only holds the name stays. It reports a path once
// per kind of import, so the scan runs again until a pass changes nothing.
func pointSpecifiers(file, text, module string) (string, error) {
	loader := api.LoaderTS
	if ext := path.Ext(file); ext == ".js" || ext == ".mjs" {
		loader = api.LoaderJS
	}
	prefix := helperName + "/" + module
	for {
		found, err := specifiers(file, text, prefix, loader)
		if err != nil {
			return "", err
		}
		pointed := text
		lastStart := len(pointed)
		for i := len(found) - 1; i >= 0; i-- {
			start, end := found[i][0], found[i][1]
			if start < 0 || end < start+2 || end > lastStart {
				return "", fmt.Errorf("%s: could not locate import specifier for %s", file, prefix)
			}
			quoted := pointed[start:end]
			if !isQuotedSpecifier(quoted, prefix) {
				return "", fmt.Errorf("%s: could not locate import specifier for %s (found %q)", file, prefix, quoted)
			}
			lastStart = start
			target, ok := libModule(strings.TrimPrefix(quoted[1:len(quoted)-1], helperName+"/"))
			rel, err := filepath.Rel(path.Dir(file), path.Join(EjectFolder, target))
			if !ok || err != nil {
				continue
			}
			if rel = filepath.ToSlash(rel); !strings.HasPrefix(rel, ".") {
				rel = "./" + rel
			}
			pointed = pointed[:start] + quoted[:1] + rel + quoted[:1] + pointed[end:]
		}
		if pointed == text {
			return text, nil
		}
		text = pointed
	}
}

func isQuotedSpecifier(quoted, prefix string) bool {
	if len(quoted) < 2 {
		return false
	}
	quote := quoted[0]
	if (quote != '"' && quote != '\'' && quote != '`') || quoted[len(quoted)-1] != quote {
		return false
	}
	inner := quoted[1 : len(quoted)-1]
	return inner == prefix || strings.HasPrefix(inner, prefix+"/")
}

// specifiers gives the byte range, quotes included, of each module specifier in text that names
// name or a path below it, in the order of the text.
func specifiers(file, text, name string, loader api.Loader) ([][2]int, error) {
	result := scan(withoutTypeKeyword(text), file, name, loader)
	if len(result.Errors) > 0 {
		result = scan(text, file, name, loader)
	}
	if len(result.Errors) > 0 {
		return nil, fmt.Errorf("%s: %s", file, result.Errors[0].Text)
	}
	starts := lineStarts(text)
	var found [][2]int
	for _, warning := range result.Warnings {
		if warning.PluginName != "eject" {
			continue
		}
		at := warning.Location
		if at == nil || at.Line < 1 || at.Line > len(starts) || at.Column < 0 || at.Length < 0 {
			return nil, fmt.Errorf("%s: could not locate import specifier for %s", file, name)
		}
		start := starts[at.Line-1] + at.Column
		found = append(found, [2]int{start, start + at.Length})
	}
	slices.SortFunc(found, func(a, b [2]int) int {
		if a[0] != b[0] {
			return a[0] - b[0]
		}
		return a[1] - b[1]
	})
	return slices.Compact(found), nil
}

// scan builds text with esbuild, which reports each specifier of name or a path below it that
// the code imports, as a warning at its place.
func scan(text, file, name string, loader api.Loader) api.BuildResult {
	return api.Build(api.BuildOptions{
		Stdin:       &api.StdinOptions{Contents: text, Sourcefile: file, Loader: loader},
		Bundle:      true,
		LogLevel:    api.LogLevelSilent,
		TsconfigRaw: `{"compilerOptions": {"verbatimModuleSyntax": true}}`,
		Plugins: []api.Plugin{{Name: "eject", Setup: func(build api.PluginBuild) {
			build.OnResolve(api.OnResolveOptions{Filter: ".*"}, func(args api.OnResolveArgs) (api.OnResolveResult, error) {
				found := api.OnResolveResult{Path: args.Path, External: true}
				if args.Path == name || strings.HasPrefix(args.Path, name+"/") {
					found.Warnings = []api.Message{{Text: args.Path}}
				}
				return found, nil
			})
		}}},
	})
}

// typeOnly matches an import or export of types alone up to its specifier, with the type keyword
// as its group. Its braces may span lines, and so may the space before the braces and before from.
var typeOnly = regexp.MustCompile(`\b(?:import|export)[ \t]+(type)\b[^;'"=\n{` + "`" + `]*\s*(?:\{[^}]*\}[^;'"=\n` + "`" + `]*)?\s*\bfrom\s*["']`)

// withoutTypeKeyword blanks the type keyword of each import type and export type ... from, which
// esbuild drops before it resolves anything, so esbuild reports their specifiers too. The text
// keeps every position, and esbuild still decides what is code: a match in a string or a comment
// changes nothing it reports.
func withoutTypeKeyword(text string) string {
	blanked := []byte(text)
	for _, m := range typeOnly.FindAllStringSubmatchIndex(text, -1) {
		// import type from "x" and import type, { y } from "x" import a value named type.
		if after := strings.TrimLeft(text[m[3]:], " \t\r\n"); !strings.HasPrefix(after, "from") && !strings.HasPrefix(after, ",") {
			copy(blanked[m[2]:m[3]], "    ")
		}
	}
	return string(blanked)
}

// lineStarts returns the byte offset of each line in text, breaking on the same terminators
// esbuild does: \n, \r\n, a lone \r, U+2028 and U+2029.
func lineStarts(text string) []int {
	starts := []int{0}
	for i := 0; i < len(text); {
		switch text[i] {
		case '\n':
			i++
			starts = append(starts, i)
		case '\r':
			i++
			if i < len(text) && text[i] == '\n' {
				i++
			}
			starts = append(starts, i)
		default:
			r, size := utf8.DecodeRuneInString(text[i:])
			i += size
			if r == '\u2028' || r == '\u2029' {
				starts = append(starts, i)
			}
		}
	}
	return starts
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
