package rigts

import (
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"

	"github.com/evanw/esbuild/pkg/api"
	"github.com/grafana/sobek"
	"github.com/grafana/sobek/parser"

	"github.com/Aquitano/aqt-rig/internal/config"
)

//go:embed prelude.js
var prelude string

//go:embed describe.js
var describeScript string

// maxCallDepth turns a recursion that never ends into a RangeError, as in Node, before the stack
// takes the process down.
const maxCallDepth = 10000

var (
	importable = regexp.MustCompile(`^(\.{0,2}/|file:)`)
	code       = regexp.MustCompile(`\.(ts|mts|js|mjs)$`)
)

// evaluated is what a run of rig.ts gives: the bytes of each file of the repo it loaded, by
// slash path, as they ran, and the config its default export describes.
type evaluated struct {
	Files  map[string][]byte `json:"files"`
	Config json.RawMessage   `json:"config"`
}

// graph is one run of rig.ts: the modules it parsed, by file URL, and the bytes of each file of
// the repo it loaded.
type graph struct {
	repo    string // the repo's file URL, with a slash at the end
	helper  string
	vm      *sobek.Runtime
	print   io.Writer
	records map[string]sobek.ModuleRecord
	urls    map[sobek.ModuleRecord]string
	loaded  map[string][]byte
	jobs    []func()
}

// evaluate runs the rig.ts of repo, an absolute path without links: esbuild removes the types
// of each file, sobek runs the modules, and every import resolves here. What rig.ts prints goes
// to printed.
func evaluate(repo string, printed io.Writer) (result evaluated, err error) {
	helperText, err := Helper(repo)
	if err != nil {
		return evaluated{}, err
	}
	defer func() {
		if failure := recover(); failure != nil {
			err = fmt.Errorf("the JavaScript engine failed: %v", failure)
		}
	}()
	g := &graph{
		repo: repoURL(repo), helper: helperText, vm: sobek.New(), print: printed,
		records: map[string]sobek.ModuleRecord{}, urls: map[sobek.ModuleRecord]string{}, loaded: map[string][]byte{},
	}
	described, err := g.run()
	if err != nil {
		return evaluated{}, err
	}
	files := map[string][]byte{}
	for wanted, data := range g.loaded {
		files[g.relative(wanted)] = data
	}
	return evaluated{Files: files, Config: described}, nil
}

func (g *graph) run() (json.RawMessage, error) {
	vm := g.vm
	vm.SetMaxCallStackSize(maxCallDepth)
	// eval and Function would read a source map that a comment names from anywhere on disk.
	vm.SetParserOptions(parser.WithDisableSourceMaps)
	setup, err := vm.RunScript("prelude.js", prelude)
	if err != nil {
		return nil, err
	}
	start, _ := sobek.AssertFunction(setup)
	say := func(call sobek.FunctionCall) sobek.Value {
		fmt.Fprintln(g.print, call.Argument(0).String())
		return sobek.Undefined()
	}
	if _, err := start(sobek.Undefined(), vm.ToValue(say)); err != nil {
		return nil, err
	}
	vm.SetGetImportMetaProperties(func(m sobek.ModuleRecord) []sobek.MetaProperty {
		file := filePath(g.urls[m])
		return []sobek.MetaProperty{
			{Key: "url", Value: vm.ToValue(g.urls[m])},
			{Key: "filename", Value: vm.ToValue(file)},
			{Key: "dirname", Value: vm.ToValue(filepath.Dir(file))},
		}
	})
	vm.SetImportModuleDynamically(func(referrer any, specifier sobek.Value, capability any) {
		g.jobs = append(g.jobs, func() {
			m, err := g.load(referrer, specifier.String())
			if err != nil {
				vm.FinishLoadingImportModule(referrer, specifier, capability, nil, g.jsError(err))
				return
			}
			vm.FinishLoadingImportModule(referrer, specifier, capability, m, nil)
		})
	})

	entry, err := g.load(nil, "./"+config.EntryFile)
	if err != nil {
		return nil, err
	}
	if err := entry.Link(); err != nil {
		return nil, err
	}
	var done *sobek.Promise
	if err := g.call(func() { done = entry.Evaluate(vm) }); err != nil {
		return nil, uncaught(err)
	}
	for len(g.jobs) > 0 {
		job := g.jobs[0]
		g.jobs = g.jobs[1:]
		if err := g.call(job); err != nil {
			return nil, uncaught(err)
		}
	}
	switch done.State() {
	case sobek.PromiseStateRejected:
		if err, ok := done.Result().Export().(error); ok {
			return nil, uncaught(err)
		}
		return nil, errors.New(thrown(done.Result()))
	case sobek.PromiseStatePending:
		return nil, fmt.Errorf("%s waits for something that never happens", config.EntryFile)
	case sobek.PromiseStateFulfilled:
	}
	return g.describe(entry)
}

// describe runs describe.js on rig.ts's default export and on the exports of every module that
// parsed, to name the modules.
func (g *graph) describe(entry sobek.ModuleRecord) (json.RawMessage, error) {
	vm := g.vm
	if _, err := vm.RunScript("describe.js", describeScript); err != nil {
		return nil, err
	}
	describeRig, _ := sobek.AssertFunction(vm.Get("describeRig"))
	var exported []any
	for _, wanted := range slices.Sorted(maps.Keys(g.loaded)) {
		if m, ok := g.records[wanted]; ok && code.MatchString(wanted) && g.instantiated(m, map[sobek.ModuleRecord]bool{}) {
			exported = append(exported, vm.NewArray(wanted, vm.NamespaceObjectFor(m)))
		}
	}
	relativeURL := func(call sobek.FunctionCall) sobek.Value { return vm.ToValue(g.relative(call.Argument(0).String())) }
	result, err := describeRig(sobek.Undefined(), vm.NamespaceObjectFor(entry), vm.NewArray(exported...), vm.ToValue(relativeURL))
	if err != nil {
		return nil, err
	}
	stringify, _ := sobek.AssertFunction(vm.Get("JSON").ToObject(vm).Get("stringify"))
	text, err := stringify(sobek.Undefined(), result)
	if err != nil {
		return nil, err
	}
	return json.RawMessage(text.String()), nil
}

// instantiated says whether the exports of m can be read: m and every module it imports have an
// instance. One that failed to import, or that an earlier import that threw kept from running, has
// none, and the engine fails on a namespace that reaches it.
func (g *graph) instantiated(m sobek.ModuleRecord, seen map[sobek.ModuleRecord]bool) bool {
	if seen[m] {
		return true
	}
	seen[m] = true
	if g.vm.GetModuleInstance(m) == nil {
		return false
	}
	cyclic, ok := m.(sobek.CyclicModuleRecord)
	if !ok {
		return true
	}
	for _, specifier := range cyclic.RequestedModules() {
		wanted, err := g.resolve(g.urls[m], specifier)
		if err != nil {
			return false
		}
		if required, ok := g.records[wanted]; !ok || !g.instantiated(required, seen) {
			return false
		}
	}
	return true
}

// call calls f as the engine calls a function, so the promise jobs it queues run before it
// returns.
func (g *graph) call(f func()) error {
	wrapped, _ := sobek.AssertFunction(g.vm.ToValue(func(sobek.FunctionCall) sobek.Value {
		f()
		return sobek.Undefined()
	}))
	_, err := wrapped(sobek.Undefined())
	return err
}

func (g *graph) jsError(err error) sobek.Value {
	value, failed := g.vm.New(g.vm.Get("Error"), g.vm.ToValue(err.Error()))
	if failed != nil {
		return g.vm.ToValue(err.Error())
	}
	return value
}

// uncaught names an error the engine throws past every catch, which says only its stack.
func uncaught(err error) error {
	var overflow *sobek.StackOverflowError
	if errors.As(err, &overflow) {
		return fmt.Errorf("RangeError: Maximum call stack size exceeded, at %d calls\n%w", maxCallDepth, err)
	}
	return err
}

// thrown is what an uncaught value says, with the stack of an error.
func thrown(value sobek.Value) string {
	if object, ok := value.(*sobek.Object); ok {
		if stack := object.Get("stack"); stack != nil && !sobek.IsUndefined(stack) {
			return stack.String()
		}
	}
	return value.String()
}

// load parses the module specifier names, once per file, from the module referrer or from the
// repo root.
func (g *graph) load(referrer any, specifier string) (sobek.ModuleRecord, error) {
	from := g.repo
	if m, ok := referrer.(sobek.ModuleRecord); ok {
		from = g.urls[m]
	}
	wanted, err := g.resolve(from, specifier)
	if err != nil {
		return nil, err
	}
	if m, ok := g.records[wanted]; ok {
		return m, nil
	}
	name := g.relative(wanted)
	source, err := g.source(wanted, name)
	if err != nil {
		return nil, err
	}
	// sobek reads a source map a comment names from disk, even outside the repo; esbuild's own is
	// inline, and no other may be read.
	m, err := sobek.ParseModule(name, source, g.load, parser.WithSourceMapLoader(func(path string) ([]byte, error) {
		return nil, fmt.Errorf("%s: a source map must be inline, not %s", name, path)
	}))
	if err != nil {
		return nil, err
	}
	g.records[wanted] = m
	g.urls[m] = wanted
	return m, nil
}

// resolve applies the import rules: only TypeScript and JavaScript files of the repo, outside
// node_modules, by their path, and not through a link.
func (g *graph) resolve(from, specifier string) (string, error) {
	if !importable.MatchString(specifier) {
		return "", fmt.Errorf("aqt-rig: rig.ts may import only files inside the repo, not %s", specifier)
	}
	if strings.ContainsAny(specifier, "?#") {
		return "", fmt.Errorf("aqt-rig: rig.ts may import a file only by its path, without a query or fragment, not %s", specifier)
	}
	base, err := url.Parse(from)
	if err != nil {
		return "", err
	}
	u, err := base.Parse(specifier)
	if err != nil {
		return "", fmt.Errorf("aqt-rig: %s is not a path: %w", specifier, err)
	}
	wanted := u.String()
	if wanted == g.repo+HelperFile {
		return wanted, nil
	}
	if strings.HasSuffix(u.Path, "/"+FolderHelper) && strings.HasPrefix(wanted, g.repo) {
		return wanted, g.folderHelper(u, from, specifier)
	}
	if path.Ext(u.Path) == ".json" {
		return "", fmt.Errorf("aqt-rig: rig.ts cannot import JSON, as %s does with %s; export the data from a .ts file instead", g.relative(from), specifier)
	}
	if !g.inside(wanted) {
		return "", g.refused(wanted)
	}
	onDisk, err := filepath.EvalSymlinks(filePath(wanted))
	if err != nil {
		return "", fmt.Errorf("cannot find %s, which %s imports", g.relative(wanted), g.relative(from))
	}
	if resolved := fileURL(onDisk); resolved != wanted {
		if !g.inside(resolved) {
			return "", g.refused(resolved)
		}
		return "", fmt.Errorf("aqt-rig: rig.ts may not import through a link, as %s does", g.relative(wanted))
	}
	return wanted, nil
}

// folderHelper checks an import of ./$rig.ts: only from its own folder, and never where the repo
// has a file of that name, which tsc would find first.
func (g *graph) folderHelper(u *url.URL, from, specifier string) error {
	parent, _ := url.Parse(from)
	if path.Dir(u.Path) != path.Dir(parent.Path) {
		return fmt.Errorf("aqt-rig: import $rig.ts only from the folder it is in, as ./$rig.ts, not %s from %s", specifier, g.relative(from))
	}
	for _, name := range []string{"$rig.ts", "$rig.tsx", "$rig.d.ts"} {
		file := u.JoinPath("..", name).String()
		if _, err := os.Stat(filePath(file)); err == nil {
			return fmt.Errorf("aqt-rig: %s is a file of the repo, but %s is aqt-rig's name for the helpers of a folder; rename the file", g.relative(file), name)
		}
	}
	return nil
}

func (g *graph) inside(wanted string) bool {
	return strings.HasPrefix(wanted, g.repo) && !strings.Contains(wanted, "/node_modules/") && code.MatchString(wanted)
}

func (g *graph) refused(wanted string) error {
	return fmt.Errorf("aqt-rig: rig.ts may import only .ts, .mts, .js and .mjs files inside the repo, not %s", filePath(wanted))
}

// source is the JavaScript of a module: a file of the repo without its types, or the helpers.
func (g *graph) source(wanted, name string) (string, error) {
	switch {
	case wanted == g.repo+HelperFile:
		return strip(g.helper, name, api.LoaderTS)
	case strings.HasSuffix(wanted, "/"+FolderHelper):
		quoted, err := json.Marshal(g.repo + HelperFile)
		return "export * from " + string(quoted) + ";\n", err
	}
	data, err := os.ReadFile(filePath(wanted))
	if err != nil {
		return "", err
	}
	g.loaded[wanted] = data
	if ext := path.Ext(name); ext == ".ts" || ext == ".mts" {
		return strip(string(data), name, api.LoaderTS)
	}
	return strip(string(data), name, api.LoaderJS)
}

// strip removes the types of a file and keeps its imports as written, so a type imported without
// type fails as tsc's verbatimModuleSyntax says it would. It lowers the syntax sobek cannot run,
// and adds a source map, so errors point into the file as it is on disk.
func strip(source, name string, loader api.Loader) (string, error) {
	result := api.Transform(source, api.TransformOptions{
		Loader: loader,
		// sobek resolves the source map's file against the module's name, which holds the folder.
		Sourcefile:     path.Base(name),
		Supported:      map[string]bool{"async-generator": false, "for-await": false, "using": false, "import-attributes": false},
		Sourcemap:      api.SourceMapInline,
		SourcesContent: api.SourcesContentExclude,
		TsconfigRaw:    `{"compilerOptions": {"verbatimModuleSyntax": true}}`,
	})
	if len(result.Errors) == 0 {
		return string(result.Code), nil
	}
	var lines []string
	for _, message := range result.Errors {
		at := name
		if message.Location != nil {
			at = fmt.Sprintf("%s:%d:%d", name, message.Location.Line, message.Location.Column+1)
		}
		lines = append(lines, at+": "+message.Text)
	}
	return "", errors.New(strings.Join(lines, "\n"))
}

// relative is a file URL of the repo as a slash path relative to the repo.
func (g *graph) relative(wanted string) string {
	rest := strings.TrimPrefix(wanted, g.repo)
	if decoded, err := url.PathUnescape(rest); err == nil {
		return decoded
	}
	return rest
}

func fileURL(file string) string {
	slashed := filepath.ToSlash(file)
	if runtime.GOOS == "windows" {
		slashed = "/" + slashed
	}
	return (&url.URL{Scheme: "file", Path: slashed}).String()
}

func filePath(fileURL string) string {
	u, err := url.Parse(fileURL)
	if err != nil {
		return ""
	}
	if runtime.GOOS == "windows" {
		return filepath.FromSlash(strings.TrimPrefix(u.Path, "/"))
	}
	return filepath.FromSlash(u.Path)
}
