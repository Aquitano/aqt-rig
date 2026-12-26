package rigts

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/aymanbagabas/go-udiff"
	"github.com/evanw/esbuild/pkg/api"

	"github.com/Aquitano/aqt-rig/internal/config"
)

// ModulesFolder is where add copies a module of the library into the repo.
const ModulesFolder = "lib"

// ModulesManifest is the file, as a slash path in the repo, that lists each module add copied.
const ModulesManifest = ModulesFolder + "/modules.json"

// libMeta holds, for each module of the library, the lowest release whose core the module needs
// and what the module does.
//
//go:embed libmeta
var libMeta embed.FS

// CopiedModule is a module of the library the repo holds a copy of: where, the release it was
// copied from, the lowest release it needs, and the hash of its files as they were copied.
type CopiedModule struct {
	Name     string `json:"name"`
	Path     string `json:"path"`
	Version  string `json:"version"`
	Requires string `json:"requires"`
	Hash     string `json:"hash"`
}

// Manifest is lib/modules.json: the modules the repo copied, by name.
type Manifest struct {
	Modules []CopiedModule `json:"modules"`
}

// ReadManifest reads lib/modules.json, and gives an empty one for a repo without it.
func ReadManifest(repo string) (Manifest, error) {
	data, err := os.ReadFile(filepath.Join(repo, filepath.FromSlash(ModulesManifest)))
	if errors.Is(err, fs.ErrNotExist) {
		return Manifest{}, nil
	}
	if err != nil {
		return Manifest{}, err
	}
	var listed struct {
		Modules *[]CopiedModule `json:"modules"`
	}
	if err := json.Unmarshal(data, &listed); err != nil {
		return Manifest{}, fmt.Errorf("%s does not parse: %w", ModulesManifest, err)
	}
	if listed.Modules == nil {
		return Manifest{}, fmt.Errorf("%s has no list of modules", ModulesManifest)
	}
	m := Manifest{Modules: *listed.Modules}
	for i, c := range m.Modules {
		if slices.ContainsFunc(m.Modules[:i], func(before CopiedModule) bool { return before.Name == c.Name }) {
			return Manifest{}, fmt.Errorf("%s lists the module %s twice", ModulesManifest, c.Name)
		}
	}
	return m, nil
}

func (m Manifest) find(name string) (CopiedModule, error) {
	i := slices.IndexFunc(m.Modules, func(c CopiedModule) bool { return c.Name == name })
	if i < 0 {
		return CopiedModule{}, fmt.Errorf("%s lists no module %s", ModulesManifest, name)
	}
	return m.Modules[i], nil
}

// openCopies reads lib/modules.json and opens the repo, which the caller closes.
func openCopies(repo string) (Manifest, *os.Root, error) {
	manifest, err := ReadManifest(repo)
	if err != nil {
		return Manifest{}, nil, err
	}
	root, err := os.OpenRoot(repo)
	if err != nil {
		return Manifest{}, nil, err
	}
	return manifest, root, nil
}

// with is the manifest with c in place of the module of its name, sorted by name.
func (m Manifest) with(c CopiedModule) Manifest {
	modules := slices.DeleteFunc(slices.Clone(m.Modules), func(old CopiedModule) bool { return old.Name == c.Name })
	modules = append(modules, c)
	slices.SortFunc(modules, func(a, b CopiedModule) int { return strings.Compare(a.Name, b.Name) })
	return Manifest{Modules: modules}
}

// bytes is the manifest as add writes it, the same on every machine.
func (m Manifest) bytes() []byte {
	data, _ := json.MarshalIndent(m, "", "  ")
	return append(data, '\n')
}

// ShippedModule is a module of the library, as its file in libmeta describes it.
type ShippedModule struct {
	Name string `json:"name"`
	// Purpose is one line that names the function a profile calls and what it does.
	Purpose string `json:"purpose"`
	// Requires is the lowest release whose core the module needs.
	Requires string `json:"requires"`
}

// Library is every module this aqt-rig ships, sorted by name.
func Library() []ShippedModule {
	shipped := make([]ShippedModule, 0, len(library))
	for _, name := range slices.Sorted(maps.Keys(library)) {
		shipped = append(shipped, shippedModule(name))
	}
	return shipped
}

func shippedModule(name string) ShippedModule {
	m := ShippedModule{Name: name}
	if data, err := libMeta.ReadFile("libmeta/" + name + ".json"); err == nil {
		_ = json.Unmarshal(data, &m)
	}
	return m
}

// shippedFiles are the files of a module of the library, by slash path below its folder.
func shippedFiles(module string) map[string][]byte {
	source, ok := library[module]
	if !ok {
		return nil
	}
	files, _ := moduleFiles(source.root, path.Join(source.dir, module))
	// Release builds include the pins generated from the six worker binaries.
	if module == "argus" && files["release.ts"] == nil {
		files["release.ts"] = []byte("export const release = \"path\";\n")
	}
	return files
}

// A link or other non-regular file must make a local copy count as edited.
func moduleFiles(root fs.FS, dir string) (map[string][]byte, error) {
	files := map[string][]byte{}
	err := fs.WalkDir(root, dir, func(name string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		rel := strings.TrimPrefix(name, dir+"/")
		if !d.Type().IsRegular() {
			files[rel] = []byte("\x00not a regular file")
			return nil
		}
		data, err := fs.ReadFile(root, name)
		files[rel] = data
		return err
	})
	return files, err
}

// hashFiles is the hash lib/modules.json keeps of a module's files: sha256 over each file in the
// order of its path, as the path, a zero byte, the length of its content in decimal, a zero byte
// and the content, with CRLF read as LF so a checkout that converts line endings stays pristine.
func hashFiles(files map[string][]byte) string {
	sum := sha256.New()
	for _, name := range slices.Sorted(maps.Keys(files)) {
		data := bytes.ReplaceAll(files[name], []byte("\r\n"), []byte("\n"))
		_, _ = sum.Write([]byte(name + "\x00" + strconv.Itoa(len(data)) + "\x00"))
		_, _ = sum.Write(data)
	}
	return hex.EncodeToString(sum.Sum(nil))
}

// Added is what Add did: the files it wrote or changed, and the places that still name the module
// outside an import or an import() with a plain string, which it left for a person.
type Added struct {
	Files     []string
	Untouched []string
}

// Add copies a module of the library into the repo at lib/<module>, points the repo's imports of
// aqt-rig/<module> at the copy, and lists it in lib/modules.json with version, the release it
// came from. It checks every path it would write before it writes any, and refuses one a link
// leads to.
func Add(ctx context.Context, repo, module, version string) (done Added, err error) {
	if _, ok := library[module]; !ok {
		return Added{}, fmt.Errorf("aqt-rig has no module %s; it has %s", module, libNames())
	}
	manifest, root, err := openCopies(repo)
	if err != nil {
		return Added{}, err
	}
	defer func() { err = errors.Join(err, root.Close()) }()
	into := path.Join(ModulesFolder, module)
	for _, name := range []string{into, ModulesManifest} {
		if linked := linkOnPath(root, name); linked != "" {
			return Added{}, fmt.Errorf("%s is a link, and add writes only into folders of the repo", linked)
		}
	}
	if _, err := root.Lstat(into); !errors.Is(err, fs.ErrNotExist) {
		return Added{}, thereAlready(manifest, into, module)
	}
	rewrites, untouched, err := importRewrites(ctx, root, repo, module)
	if err != nil {
		return Added{}, err
	}
	files := shippedFiles(module)
	for _, file := range slices.Sorted(maps.Keys(files)) {
		done.Files = append(done.Files, path.Join(into, file))
	}
	defer func() {
		if err != nil {
			err = errors.Join(err, undoAdd(root, manifest, rewrites, done.Files))
			done = Added{}
		}
	}()
	// The copy goes in last: only its folder keeps the next add from starting over after this one
	// was cut off.
	for _, file := range slices.Sorted(maps.Keys(rewrites)) {
		if err := writeInRoot(root, file, rewrites[file].data, rewrites[file].perm); err != nil {
			return done, err
		}
		done.Files = append(done.Files, file)
	}
	copied := CopiedModule{Name: module, Path: into, Version: version, Requires: shippedModule(module).Requires, Hash: hashFiles(files)}
	if err := writeInRoot(root, ModulesManifest, manifest.with(copied).bytes(), 0o600); err != nil {
		return done, err
	}
	done.Files = append(done.Files, ModulesManifest)
	done.Untouched = untouched
	return done, placeCopy(root, into, nil, files)
}

func thereAlready(manifest Manifest, into, module string) error {
	if _, err := manifest.find(module); err != nil {
		return fmt.Errorf("%s is there already and %s does not list it; move it away and add again", into, ModulesManifest)
	}
	return fmt.Errorf("%s is there already; aqt-rig module update %s updates it", into, module)
}

// placeCopy puts a folder with files at into, in place of the folder there, which holds was, or where
// nothing is when was is nil. A folder that appeared there or changed meanwhile stays. The new folder is whole
// before it takes the place, so a run that is cut off leaves the old copy or the new one, or the old
// one beside its place, where FinishCutOff finds it.
func placeCopy(root *os.Root, into string, was, files map[string][]byte) error {
	staged, old := beside(into, "new"), beside(into, "old")
	if err := clearStaged(root, staged, "", files); err != nil {
		return err
	}
	for _, file := range slices.Sorted(maps.Keys(files)) {
		if err := writeInRoot(root, path.Join(staged, file), files[file], 0o600); err != nil {
			return errors.Join(err, root.RemoveAll(staged))
		}
	}
	if was == nil {
		// A folder does not take the place of one that holds something.
		if err := root.Rename(staged, into); err != nil {
			return errors.Join(err, root.RemoveAll(staged))
		}
		return nil
	}
	if err := root.Rename(into, old); err != nil {
		return errors.Join(err, root.RemoveAll(staged))
	}
	now, err := moduleFiles(root.FS(), old)
	if err == nil && hashFiles(now) != hashFiles(was) {
		err = fmt.Errorf("%s changed meanwhile, so it stays as it is", into)
	}
	if err == nil {
		err = root.Rename(staged, into)
	}
	if err == nil {
		return discard(root, old, staged)
	}
	if back := root.Rename(old, into); back != nil {
		err = errors.Join(err, fmt.Errorf("the copy is now at %s: %w", old, back))
	}
	return errors.Join(err, root.RemoveAll(staged))
}

// FinishCutOff puts right what an add or an update that was cut off left beside the copies in repo,
// before the next one looks at them: an old copy goes back when none is in its place, and goes when
// both are as they were copied. What may be someone's own stops it and stays. The caller keeps every
// other add and update out.
func FinishCutOff(repo string) (err error) {
	manifest, root, err := openCopies(repo)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, root.Close()) }()
	for _, c := range manifest.Modules {
		if !fs.ValidPath(c.Path) || linkOnPath(root, c.Path) != "" {
			continue
		}
		if err := finishCopy(root, c); err != nil {
			return err
		}
	}
	return nil
}

func finishCopy(root *os.Root, c CopiedModule) error {
	staged, old := beside(c.Path, "new"), beside(c.Path, "old")
	if err := clearStaged(root, staged, c.Hash, shippedFiles(c.Name)); err != nil {
		return err
	}
	info, err := root.Lstat(old)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return nil
	case err != nil:
		return err
	case !info.IsDir():
		return notLeft(old)
	}
	if _, err := root.Lstat(c.Path); errors.Is(err, fs.ErrNotExist) {
		return root.Rename(old, c.Path)
	}
	files, err := moduleFiles(root.FS(), old)
	if err == nil && hashFiles(files) != c.Hash {
		err = fmt.Errorf("it is not the copy %s lists; move what you need out of it and remove it", ModulesManifest)
	}
	if err != nil {
		return fmt.Errorf("an update that was cut off left your copy at %s: %w", old, err)
	}
	if _, err := pristineCopy(root, c); err != nil {
		return fmt.Errorf("an update that was cut off left your copy at %s, and %s holds something else now; move what you need out of one of them and remove it", old, c.Path)
	}
	return discard(root, old, staged)
}

// clearStaged removes the folder a new copy is written in, or an old one is removed in, once every file
// in it is known: it is the copy of that hash, or part of the module shipped.
func clearStaged(root *os.Root, staged, hash string, shipped map[string][]byte) error {
	info, err := root.Lstat(staged)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil || !info.IsDir() {
		return notLeft(staged)
	}
	files, err := moduleFiles(root.FS(), staged)
	if err != nil {
		return notLeft(staged)
	}
	if hashFiles(files) != hash {
		for file, data := range files {
			text, ships := shipped[file]
			if known := ships && holds(files, file, text) || isStartOf(file, data, shipped); !known {
				return notLeft(staged)
			}
		}
	}
	return root.RemoveAll(staged)
}

func notLeft(path string) error {
	return fmt.Errorf("%s is not what an add or an update of aqt-rig leaves there when it is cut off; move what you need out of it and remove it", path)
}

// temporary is the name of a file that a write which was cut off left, in this program and in Rust.
var temporary = regexp.MustCompile(`^(\..+\.[A-Z2-7]{26}|\.aqt-rig-tmp-.+)$`)

// isStartOf says whether file is a temporary one that holds a file of the module, or its start.
func isStartOf(file string, data []byte, shipped map[string][]byte) bool {
	if !temporary.MatchString(path.Base(file)) {
		return false
	}
	for _, text := range shipped {
		if bytes.HasPrefix(text, data) {
			return true
		}
	}
	return false
}

// discard removes the old copy under the name of a staged one, so the next run does not take what a
// removal that is cut off leaves for the copy to put back.
func discard(root *os.Root, old, staged string) error {
	if err := root.Rename(old, staged); err != nil {
		return err
	}
	return root.RemoveAll(staged)
}

func beside(into, what string) string {
	return path.Join(path.Dir(into), "."+path.Base(into)+".aqt-rig-"+what)
}

// undoAdd puts the repo back as Add found it after a write failed partway, so a second add starts
// over: it writes back the manifest and each import it rewrote.
func undoAdd(root *os.Root, before Manifest, rewrites map[string]rewrite, written []string) error {
	var errs []error
	if before.Modules != nil {
		errs = append(errs, writeInRoot(root, ModulesManifest, before.bytes(), 0o600))
	} else if err := root.Remove(ModulesManifest); !errors.Is(err, fs.ErrNotExist) {
		errs = append(errs, err)
	}
	for _, file := range written {
		if r, ok := rewrites[file]; ok {
			errs = append(errs, writeInRoot(root, file, r.was, r.perm))
		}
	}
	if err := errors.Join(errs...); err != nil {
		return fmt.Errorf("undo the partial add: %w", err)
	}
	return nil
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
		if !code.MatchString(file) || strings.HasPrefix(file, ModulesFolder+"/"+module+"/") {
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
			return nil, nil, fmt.Errorf("%s imports %s/%s through the link %s; add rewrites only files of the repo", file, helperName, module, linked)
		}
		info, err := root.Stat(file)
		if err != nil {
			return nil, nil, err
		}
		rewrites[file] = rewrite{data: []byte(rewritten), was: data, perm: info.Mode().Perm()}
	}
	return rewrites, untouched, nil
}

// pointSpecifiers rewrites each module specifier of aqt-rig/<module> in the code of file to the
// relative path of its copy in lib/<module>. esbuild finds the specifiers by the syntax of the
// file, as a build reads it, so a string that only holds the name stays. It reports a path once
// per kind of import, so the scan runs again until a pass changes nothing.
func pointSpecifiers(file, text, module string) (string, error) {
	prefix := helperName + "/" + module
	for {
		found, err := specifiers(file, text, prefix, loaderOf(file))
		if err != nil {
			return "", err
		}
		pointed := text
		lastStart := len(pointed)
		for i := len(found) - 1; i >= 0; i-- {
			start, end := found[i].start, found[i].end
			if start < 0 || end < start+2 || end > lastStart {
				return "", fmt.Errorf("%s: could not locate import specifier for %s", file, prefix)
			}
			quoted := pointed[start:end]
			if !isQuotedSpecifier(quoted, prefix) {
				return "", fmt.Errorf("%s: could not locate import specifier for %s (found %q)", file, prefix, quoted)
			}
			lastStart = start
			if quoted[1:len(quoted)-1] != found[i].path {
				continue
			}
			target, ok := libModule(strings.TrimPrefix(found[i].path, helperName+"/"))
			rel, err := filepath.Rel(path.Dir(file), path.Join(ModulesFolder, target))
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

func loaderOf(file string) api.Loader {
	if ext := path.Ext(file); ext == ".js" || ext == ".mjs" {
		return api.LoaderJS
	}
	return api.LoaderTS
}

// specifierLine is the line of the first module specifier in the code of file that is exactly
// specifier, or 0 when it has none a build reads, as for a computed import(). An import type is
// gone before the build resolves anything, so it is never that line.
func specifierLine(file, text, specifier string) int {
	found, err := located(file, text, specifier, scan(text, file, specifier, loaderOf(file)))
	if err != nil {
		return 0
	}
	for _, at := range found {
		if text[at.start+1:at.end-1] == specifier {
			return sort.SearchInts(lineStarts(text), at.start+1)
		}
	}
	return 0
}

// specifier is where a module specifier stands in the text, quotes included, and the path esbuild
// resolves, which differs from the quoted text when the import() adds strings to it.
type specifier struct {
	start, end int
	path       string
}

// specifiers gives each module specifier in text that names name or a path below it, in the order
// of the text.
func specifiers(file, text, name string, loader api.Loader) ([]specifier, error) {
	result := scan(withoutTypeKeyword(text), file, name, loader)
	if len(result.Errors) > 0 {
		result = scan(text, file, name, loader)
	}
	return located(file, text, name, result)
}

// located gives each module specifier a scan of text reported, in the order of the text.
func located(file, text, name string, result api.BuildResult) ([]specifier, error) {
	if len(result.Errors) > 0 {
		return nil, fmt.Errorf("%s: %s", file, result.Errors[0].Text)
	}
	starts := lineStarts(text)
	var found []specifier
	for _, warning := range result.Warnings {
		if warning.PluginName != "imports" {
			continue
		}
		at := warning.Location
		if at == nil || at.Line < 1 || at.Line > len(starts) || at.Column < 0 || at.Length < 0 {
			return nil, fmt.Errorf("%s: could not locate import specifier for %s", file, name)
		}
		start := starts[at.Line-1] + at.Column
		found = append(found, specifier{start: start, end: start + at.Length, path: warning.Text})
	}
	slices.SortFunc(found, func(a, b specifier) int {
		return cmp.Or(cmp.Compare(a.start, b.start), cmp.Compare(a.end, b.end), strings.Compare(a.path, b.path))
	})
	return slices.Compact(found), nil
}

// scan builds text with esbuild, which reports each specifier of name or a path below it that
// the code imports, as a warning at its place.
func scan(text, file, name string, loader api.Loader) api.BuildResult {
	return api.Build(api.BuildOptions{
		Stdin:       &api.StdinOptions{Contents: text, Sourcefile: file, Loader: loader},
		Bundle:      true,
		Format:      api.FormatESModule,
		LogLevel:    api.LogLevelSilent,
		TsconfigRaw: `{"compilerOptions": {"verbatimModuleSyntax": true}}`,
		Plugins: []api.Plugin{{Name: "imports", Setup: func(build api.PluginBuild) {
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
	was  []byte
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

// ModuleState is how a copied module stands to the one built into this aqt-rig.
type ModuleState string

const (
	// ModuleCurrent is a copy as it was copied, of the module this aqt-rig ships.
	ModuleCurrent ModuleState = "current"
	// ModuleBehind is a copy as it was copied, of a module this aqt-rig ships otherwise.
	ModuleBehind ModuleState = "behind"
	// ModuleEdited is a copy the repo changed, of the module this aqt-rig ships.
	ModuleEdited ModuleState = "edited"
	// ModuleEditedBehind is a copy the repo changed, of a module this aqt-rig ships otherwise.
	ModuleEditedBehind ModuleState = "edited-and-behind"
	// ModuleUnknown is a copy of a module this aqt-rig does not ship.
	ModuleUnknown ModuleState = "unknown"
)

// ModuleStatus is a module lib/modules.json lists: the release it was copied from, the release
// this aqt-rig is when it ships the module, and how the copy stands to it.
type ModuleStatus struct {
	Name    string      `json:"name"`
	Path    string      `json:"path"`
	Copied  string      `json:"copied"`
	Shipped string      `json:"shipped"`
	State   ModuleState `json:"state"`
}

// Outdated says how each module lib/modules.json lists stands to the one built into this aqt-rig,
// whose release is version. Edited is the hash of the files on disk against the manifest's, and
// behind the hash of the module this aqt-rig ships against it.
func Outdated(repo, version string) ([]ModuleStatus, error) {
	manifest, root, err := openCopies(repo)
	if err != nil {
		return nil, err
	}
	defer func() { _ = root.Close() }()
	statuses := make([]ModuleStatus, 0, len(manifest.Modules))
	for _, c := range manifest.Modules {
		s := ModuleStatus{Name: c.Name, Path: c.Path, Copied: c.Version, State: ModuleUnknown}
		if _, ok := library[c.Name]; ok {
			s.Shipped = version
			s.State = stateOf(edited(root, c), hashFiles(shippedFiles(c.Name)) != c.Hash)
		}
		statuses = append(statuses, s)
	}
	return statuses, nil
}

// ListedModule is a module this aqt-rig ships, or one the repo copied that it does not ship, with
// how the repo's copy stands, or nil when the repo holds none.
type ListedModule struct {
	ShippedModule
	Copy *ModuleStatus `json:"copy"`
}

// List is every module this aqt-rig ships, whose release is version, then each module
// lib/modules.json lists that it does not ship, each with its copy as Outdated gives it. With repo
// "" no module has a copy.
func List(repo, version string) ([]ListedModule, error) {
	listed := make([]ListedModule, 0, len(library))
	for _, m := range Library() {
		listed = append(listed, ListedModule{ShippedModule: m})
	}
	if repo == "" {
		return listed, nil
	}
	copies, err := Outdated(repo, version)
	if err != nil {
		return nil, err
	}
	for _, c := range copies {
		i := slices.IndexFunc(listed, func(m ListedModule) bool { return m.Name == c.Name })
		if i < 0 {
			i = len(listed)
			listed = append(listed, ListedModule{ShippedModule: ShippedModule{Name: c.Name}})
		}
		listed[i].Copy = &c
	}
	return listed, nil
}

func stateOf(edited, behind bool) ModuleState {
	switch {
	case edited && behind:
		return ModuleEditedBehind
	case edited:
		return ModuleEdited
	case behind:
		return ModuleBehind
	}
	return ModuleCurrent
}

// edited says whether the files of the copy are not the ones lib/modules.json hashed, which a
// copy that cannot be read, or lies behind a link, is not either.
func edited(root *os.Root, c CopiedModule) bool {
	_, err := pristineCopy(root, c)
	return err != nil
}

// pristineCopy reads the files of a copy once, and fails for one the repo edited, so what an
// update removes is what it checked. A copy of the module this aqt-rig ships is not edited either,
// whatever the manifest says: an update that was cut off leaves one before it writes the manifest.
func pristineCopy(root *os.Root, c CopiedModule) (map[string][]byte, error) {
	edited := fmt.Errorf("%s is edited, so module update leaves it as it is", c.Path)
	if !fs.ValidPath(c.Path) || linkOnPath(root, c.Path) != "" {
		return nil, edited
	}
	files, err := moduleFiles(root.FS(), c.Path)
	if err != nil {
		return nil, edited
	}
	hash := hashFiles(files)
	_, ships := library[c.Name]
	if hash != c.Hash && (!ships || hash != hashFiles(shippedFiles(c.Name))) {
		return nil, edited
	}
	return files, nil
}

// Updated is what Update did to one module: the files it wrote or removed.
type Updated struct {
	Name  string
	Files []string
}

// Update replaces the files of each copied module named, which must be one the repo has not
// edited, with those of the module this aqt-rig ships, whose release is version, removes a file
// the module no longer has, and records it in lib/modules.json.
func Update(repo string, names []string, version string) (done []Updated, err error) {
	manifest, root, err := openCopies(repo)
	if err != nil {
		return nil, err
	}
	defer func() { err = errors.Join(err, root.Close()) }()
	if linked := linkOnPath(root, ModulesManifest); linked != "" {
		return nil, fmt.Errorf("%s is a link, and update writes only into folders of the repo", linked)
	}
	for _, name := range names {
		c, err := manifest.find(name)
		if err != nil {
			return done, err
		}
		old, err := pristineCopy(root, c)
		if err != nil {
			return done, err
		}
		files := shippedFiles(name)
		updated := Updated{Name: name}
		for _, file := range slices.Sorted(maps.Keys(files)) {
			if holds(old, file, files[file]) {
				continue
			}
			updated.Files = append(updated.Files, path.Join(c.Path, file))
		}
		for _, file := range slices.Sorted(maps.Keys(old)) {
			if _, kept := files[file]; kept {
				continue
			}
			updated.Files = append(updated.Files, path.Join(c.Path, file))
		}
		if len(updated.Files) > 0 {
			if err := placeCopy(root, c.Path, old, files); err != nil {
				return done, err
			}
		}
		c.Version, c.Requires, c.Hash = version, shippedModule(name).Requires, hashFiles(files)
		manifest = manifest.with(c)
		if err := writeInRoot(root, ModulesManifest, manifest.bytes(), 0o600); err != nil {
			return done, err
		}
		updated.Files = append(updated.Files, ModulesManifest)
		done = append(done, updated)
	}
	return done, nil
}

// holds says whether a copy's files have file with the content shipped, with CRLF read as LF.
func holds(files map[string][]byte, file string, shipped []byte) bool {
	data, ok := files[file]
	return ok && bytes.Equal(bytes.ReplaceAll(data, []byte("\r\n"), []byte("\n")), shipped)
}

// EditedDiff is a unified diff of the copy of a module lib/modules.json lists against the module
// built into this aqt-rig, file by file, with the copy's CRLF read as LF.
func EditedDiff(repo, name string) (string, error) {
	manifest, root, err := openCopies(repo)
	if err != nil {
		return "", err
	}
	defer func() { _ = root.Close() }()
	c, err := manifest.find(name)
	if err != nil {
		return "", err
	}
	var local map[string][]byte
	if fs.ValidPath(c.Path) && linkOnPath(root, c.Path) == "" {
		if local, err = moduleFiles(root.FS(), c.Path); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return "", err
		}
	}
	shipped := shippedFiles(name)
	names := slices.Concat(slices.Collect(maps.Keys(local)), slices.Collect(maps.Keys(shipped)))
	slices.Sort(names)
	var diff strings.Builder
	for _, file := range slices.Compact(names) {
		mine := string(bytes.ReplaceAll(local[file], []byte("\r\n"), []byte("\n")))
		from, to := path.Join(c.Path, file), path.Join(helperName, name, file)
		text := udiff.Unified(from, to, mine, string(shipped[file]))
		_, inCopy := local[file]
		_, isShipped := shipped[file]
		switch {
		case text != "" || inCopy == isShipped:
		case inCopy:
			text = "--- " + from + "\n+++ /dev/null\n"
		default:
			text = "--- /dev/null\n+++ " + to + "\n"
		}
		diff.WriteString(text)
	}
	return diff.String(), nil
}

// CheckModules lists the problems of lib/modules.json: one that does not parse or lists a module
// without its folder, with its folder behind a link, or that needs a release the pin of rig.yaml
// does not reach.
func CheckModules(repo string, pin config.Pin) config.Errors {
	file := filepath.Join(repo, filepath.FromSlash(ModulesManifest))
	manifest, root, err := openCopies(repo)
	if err != nil {
		return config.Errors{{Path: file, Message: strings.TrimPrefix(err.Error(), ModulesManifest+" ")}}
	}
	defer func() { _ = root.Close() }()
	data, _ := root.ReadFile(ModulesManifest)
	var list config.Errors
	for _, c := range manifest.Modules {
		problem := func(format string, args ...any) {
			list = append(list, &config.Error{Path: file, Line: lineOf(data, `"name": `+strconv.Quote(c.Name)), Message: "module " + c.Name + ": " + fmt.Sprintf(format, args...)})
		}
		switch {
		case !fs.ValidPath(c.Path) || c.Path == ".":
			problem("path %q is no folder of the repo", c.Path)
			continue
		case linkOnPath(root, c.Path) != "":
			problem("%s is behind the link %s, and aqt-rig reads a copy only from folders of the repo", c.Path, linkOnPath(root, c.Path))
			continue
		}
		if info, err := root.Stat(c.Path); err != nil || !info.IsDir() {
			into := path.Join(ModulesFolder, c.Name)
			if _, err := root.Lstat(into); err == nil && into != c.Path {
				problem("%s is missing; put the copy back there, or set its path to %s if that is the copy", c.Path, into)
			} else {
				problem("%s is missing; aqt-rig module add %s copies it again", c.Path, c.Name)
			}
		}
		if _, err := config.ParsePin(c.Requires); err != nil || c.Requires != config.Pin(c.Requires).Release() {
			problem("requires %q is not one release, such as 0.6.1", c.Requires)
			continue
		}
		if floor := pin.Release(); floor != "" && !config.MinimumPin(config.Pin(c.Requires)).Allows(floor) {
			problem("needs aqt-rig %s or later, and rig.yaml lets %s apply the repo; pin %s or a later release, as aqt-rig pin --min %[1]s does", c.Requires, floor, c.Requires)
		}
	}
	return list
}

// lineOf is the line of text that holds want first, or 0.
func lineOf(text []byte, want string) int {
	i := bytes.Index(text, []byte(want))
	if i < 0 {
		return 0
	}
	return bytes.Count(text[:i], []byte("\n")) + 1
}
