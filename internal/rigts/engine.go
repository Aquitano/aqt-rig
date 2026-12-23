package rigts

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"reflect"
	"regexp"
	"runtime"
	"strings"
	"unicode/utf8"

	"github.com/evanw/esbuild/pkg/api"
	"github.com/grafana/sobek"
	"github.com/grafana/sobek/parser"

	"github.com/Aquitano/aqt-rig/internal/config"
	"github.com/Aquitano/aqt-rig/internal/rigdata"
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
	// helperName is the bare name every file imports the helper from.
	helperName = "aqt-rig"
	legacyLib  = ".rig/lib/"
	// ownScript starts the names of aqt-rig's own scripts with a slash, which no module name of
	// the repo has, so a repo file named prelude.js is never taken for one.
	ownScript = "/aqt-rig/"
	code      = regexp.MustCompile(`\.(ts|mts|js|mjs)$`)
)

// evaluated is what a run of rig.ts gives: the bytes of each file of the repo it loaded, by
// slash path, as they ran, the files of the repo it tried to import and did not find, and the
// config its default export describes.
type evaluated struct {
	Files   map[string][]byte `json:"files"`
	Missing []string          `json:"missing"`
	Config  json.RawMessage   `json:"config"`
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
	// own holds the module names of the repo's files, the only frames a problem may point at, so
	// aqt-rig's own scripts and the helper never stand in for a line of the repo.
	own        map[string]bool
	missing    []string
	jobs       []func()
	rejections map[*sobek.Object]error
}

// evaluate runs the rig.ts of repo, an absolute path without links: esbuild removes the types
// of each file, sobek runs the modules, and every import resolves here. What rig.ts prints goes
// to printed.
func evaluate(repo string, printed io.Writer) (result evaluated, err error) {
	defer func() {
		if failure := recover(); failure != nil {
			err = fmt.Errorf("the JavaScript engine failed: %v", failure)
		}
	}()
	g := &graph{
		repo: repoURL(repo), helper: served, vm: sobek.New(), print: printed,
		records: map[string]sobek.ModuleRecord{}, urls: map[sobek.ModuleRecord]string{}, loaded: map[string][]byte{},
		own: map[string]bool{}, rejections: map[*sobek.Object]error{},
	}
	described, err := g.run()
	if err != nil {
		return evaluated{}, err
	}
	files := map[string][]byte{}
	for wanted, data := range g.loaded {
		files[g.relative(wanted)] = data
	}
	return evaluated{Files: files, Missing: g.missing, Config: described}, nil
}

func (g *graph) run() (json.RawMessage, error) {
	vm := g.vm
	vm.SetMaxCallStackSize(maxCallDepth)
	// eval and Function would read a source map that a comment names from anywhere on disk.
	vm.SetParserOptions(parser.WithDisableSourceMaps)
	setup, err := vm.RunScript(ownScript+"prelude.js", prelude)
	if err != nil {
		return nil, err
	}
	start, _ := sobek.AssertFunction(setup)
	say := func(call sobek.FunctionCall) sobek.Value {
		fmt.Fprintln(g.print, call.Argument(0).String())
		return sobek.Undefined()
	}
	if _, err := start(sobek.Undefined(), vm.ToValue(say), vm.ToValue(g.sites)); err != nil {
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
		// The frame that called import() is gone by the time its job runs.
		_, line := g.sourcePosition(vm.CaptureCallStack(0, nil))
		g.jobs = append(g.jobs, func() {
			m, err := g.loadAt(referrer, specifier.String(), line)
			if err != nil {
				rejected := g.jsError(err)
				if object, ok := rejected.(*sobek.Object); ok {
					g.rejections[object] = err
				}
				vm.FinishLoadingImportModule(referrer, specifier, capability, nil, rejected)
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
		return nil, g.uncaught(err)
	}
	if err := g.runJobs(); err != nil {
		return nil, err
	}
	switch done.State() {
	case sobek.PromiseStateRejected:
		if refusal := g.refusal(done.Result()); refusal != nil {
			return nil, refusal
		}
		if err, ok := done.Result().Export().(error); ok {
			return nil, g.uncaught(err)
		}
		return nil, errors.New(thrown(done.Result()))
	case sobek.PromiseStatePending:
		return nil, fmt.Errorf("%s waits for something that never happens", config.EntryFile)
	case sobek.PromiseStateFulfilled:
	}
	return g.describe(entry)
}

// describe runs describe.js on rig.ts's default export, which runs each profile and returns the
// plan.
func (g *graph) describe(entry sobek.ModuleRecord) (json.RawMessage, error) {
	vm := g.vm
	// describe.js is one function expression, so it adds no global the profiles could see.
	script, err := vm.RunScript(ownScript+"describe.js", describeScript)
	if err != nil {
		return nil, err
	}
	describeRig, _ := sobek.AssertFunction(script)
	described, err := describeRig(sobek.Undefined(), vm.NamespaceObjectFor(entry), vm.ToValue(g.sites))
	if err != nil {
		return nil, g.uncaught(err)
	}
	if err := g.runJobs(); err != nil {
		return nil, err
	}
	plan, ok := sobek.AssertFunction(described)
	if !ok {
		return nil, errors.New("aqt-rig: rig.ts must export default rig({ profiles: ... })")
	}
	result, err := plan(sobek.Undefined())
	if err != nil {
		return nil, g.uncaught(err)
	}
	stringify, _ := sobek.AssertFunction(vm.Get("JSON").ToObject(vm).Get("stringify"))
	text, err := stringify(sobek.Undefined(), result)
	if err != nil {
		return nil, err
	}
	return json.RawMessage(text.String()), nil
}

// sites names where rig.ts stands, innermost first, as file:line:column of the TypeScript source
// of the repo's own files.
func (g *graph) sites(sobek.FunctionCall) sobek.Value {
	var sites []any
	for _, frame := range g.vm.CaptureCallStack(0, nil) {
		name := frame.SrcName()
		if !g.own[name] {
			continue
		}
		at := frame.Position()
		sites = append(sites, fmt.Sprintf("%s:%d:%d", name, at.Line, at.Column))
	}
	return g.vm.NewArray(sites...)
}

// runJobs loads the modules that import() asked for, until no job is left.
func (g *graph) runJobs() error {
	for len(g.jobs) > 0 {
		job := g.jobs[0]
		g.jobs = g.jobs[1:]
		if err := g.call(job); err != nil {
			return g.uncaught(err)
		}
	}
	return nil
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

// uncaught names an error the engine throws past every catch at the line of the repo it was
// thrown on: the refusal of an import() that rig.ts let through as it was keeps the file and line
// of what it refused, and one that aqt-rig's own code throws names the place in the repo that
// called it.
func (g *graph) uncaught(err error) error {
	var overflow *sobek.StackOverflowError
	if errors.As(err, &overflow) {
		return fmt.Errorf("RangeError: Maximum call stack size exceeded, at %d calls\n%w", maxCallDepth, err)
	}
	var exception *sobek.Exception
	if !errors.As(err, &exception) {
		return err
	}
	if refusal := g.refusal(exception.Value()); refusal != nil {
		return refusal
	}
	stack := exception.Stack()
	err = g.said(exception, stack, err)
	if name, line := g.sourcePosition(stack); name != "" {
		return locatedBuildError{err, &config.Error{Path: name, Line: line}}
	}
	return err
}

func (g *graph) refusal(rejected sobek.Value) error {
	object, ok := rejected.(*sobek.Object)
	if !ok {
		return nil
	}
	// When linking a dynamic import, sobek rejects with the dependency's Go error directly.
	switch object.ExportType() {
	case reflect.TypeFor[locatedBuildError](), reflect.TypeFor[*config.Error]():
		err, _ := object.Export().(error)
		return err
	}
	return g.rejections[object]
}

// said is what an uncaught exception says: its own text, or, when aqt-rig's own code threw it,
// its value and the place in the repo that called that code.
func (g *graph) said(exception *sobek.Exception, stack []sobek.StackFrame, err error) error {
	if len(stack) == 0 || stack[0].SrcName() == "" || g.own[stack[0].SrcName()] {
		return err
	}
	for _, frame := range stack[1:] {
		if g.own[frame.SrcName()] {
			var at bytes.Buffer
			frame.Write(&at)
			return fmt.Errorf("%s at %s", exception.Value(), at.String())
		}
	}
	return errors.New(exception.Value().String())
}

func (g *graph) sourcePosition(stack []sobek.StackFrame) (string, int) {
	for _, frame := range stack {
		if name := frame.SrcName(); g.own[name] {
			return name, frame.Position().Line
		}
	}
	return "", 0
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
	return g.loadAt(referrer, specifier, 0)
}

func (g *graph) loadAt(referrer any, specifier string, line int) (sobek.ModuleRecord, error) {
	from := g.repo
	if m, ok := referrer.(sobek.ModuleRecord); ok {
		from = g.urls[m]
	}
	wanted, err := g.resolve(from, specifier)
	if err != nil {
		name := g.relative(from)
		if !g.own[name] {
			return nil, err
		}
		if line == 0 {
			line = specifierLine(name, string(g.loaded[from]), specifier)
		}
		var problem *config.Error
		if errors.As(err, &problem) {
			problem.Line = line
			return nil, err
		}
		return nil, locatedBuildError{err, &config.Error{Path: name, Line: line}}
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

func (g *graph) unreadable(from, wanted string) error {
	if module, ok := strings.CutPrefix(g.relative(wanted), legacyLib); ok {
		module, _, _ = strings.Cut(module, "/")
		return fmt.Errorf("aqt-rig: %s imports %s, which an earlier aqt-rig wrote and this one no longer reads; import the repo's own copy from %s, which aqt-rig module add %s makes", g.relative(from), g.relative(wanted), path.Join(ModulesFolder, module), module)
	}
	if strings.HasPrefix(g.relative(wanted), ".rig/") {
		return fmt.Errorf("aqt-rig: %s is generated for the editor and cannot be imported by rig.ts", g.relative(wanted))
	}
	return nil
}

// resolve applies the import rules: only code and data files of the repo, outside
// node_modules, by their path, and not through a link, and the helper aqt-rig serves.
func (g *graph) resolve(from, specifier string) (string, error) {
	if specifier == helperName {
		return g.repo + HelperFile, nil
	}
	if module, ok := strings.CutPrefix(specifier, helperName+"/"); ok {
		return "", g.libraryImport(from, specifier, module)
	}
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
	if g.served(wanted) {
		return wanted, nil
	}
	if err := g.unreadable(from, wanted); err != nil {
		return "", err
	}
	if !g.inside(wanted) {
		return "", g.refused(wanted)
	}
	onDisk, err := filepath.EvalSymlinks(filePath(wanted))
	if absent(err) {
		g.missing = append(g.missing, g.relative(wanted))
		return "", g.notFound(from, wanted)
	}
	if err != nil {
		return "", fmt.Errorf("resolve %s: %w", g.relative(wanted), err)
	}
	if resolved := fileURL(onDisk); resolved != wanted {
		if !g.inside(resolved) {
			return "", g.refused(resolved)
		}
		return "", fmt.Errorf("aqt-rig: rig.ts may not import through a link, as %s does", g.relative(wanted))
	}
	return wanted, nil
}

// libraryImport is why rig.ts may not import aqt-rig/<module>: a module of the library is the
// repo's own copy, which aqt-rig module add makes.
func (g *graph) libraryImport(from, specifier, module string) error {
	name := g.relative(from)
	module, _, _ = strings.Cut(module, "/")
	message := fmt.Sprintf("imports %q, but aqt-rig serves only %q; aqt-rig module add %s copies the module into %s and points the import at the copy", specifier, helperName, module, path.Join(ModulesFolder, module))
	if _, ok := library[module]; !ok {
		message = fmt.Sprintf("imports %q, but aqt-rig serves only %q, and its library has no module %s; it has %s", specifier, helperName, module, libNames())
	}
	return &config.Error{Path: name, Message: message}
}

// served says whether wanted, a file URL, is the helper's path in the repo, which aqt-rig serves.
func (g *graph) served(wanted string) bool {
	return wanted == g.repo+HelperFile
}

func (g *graph) inside(wanted string) bool {
	name := "/" + g.relative(wanted)
	return strings.HasPrefix(wanted, g.repo) && !strings.Contains(name, "/node_modules/") &&
		!strings.Contains(name, "/.git/") && (code.MatchString(wanted) || rigdata.Supported(wanted))
}

func (g *graph) refused(wanted string) error {
	return fmt.Errorf("aqt-rig: rig.ts may import only .ts, .mts, .js, .mjs, .toml, .yaml, .yml and .json files inside the repo, not %s", filePath(wanted))
}

// source is the JavaScript of a module: a file of the repo without its types, or the helper.
func (g *graph) source(wanted, name string) (string, error) {
	if g.served(wanted) {
		return strip(g.helper, name, api.LoaderTS)
	}
	data, err := os.ReadFile(filePath(wanted))
	if err != nil {
		return "", err
	}
	g.loaded[wanted] = data
	g.own[name] = true
	if !utf8.Valid(data) {
		return "", &config.Error{Path: name, Message: "is not UTF-8, so its text would reach the machine changed; save it as UTF-8"}
	}
	if rigdata.Supported(name) {
		literal, err := rigdata.Parse(name, data)
		if err != nil {
			return "", &config.Error{Path: name, Line: rigdata.Line(err), Message: "RIG1: " + err.Error(), Cause: err}
		}
		// JSON.parse keeps "__proto__" an ordinary data key. Its reviver sees children first.
		quoted, _ := json.Marshal(string(literal))
		return "export default JSON.parse(" + string(quoted) + ", (_, value) => Object.freeze(value));", nil
	}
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
	err := errors.New(strings.Join(lines, "\n"))
	if at := result.Errors[0].Location; at != nil && name != HelperFile {
		return "", locatedBuildError{err, &config.Error{Path: name, Line: at.Line}}
	}
	return "", err
}

func (g *graph) notFound(from, wanted string) error {
	if from == g.repo {
		return fmt.Errorf("cannot find %s at the root of the repo", g.relative(wanted))
	}
	older := ""
	if filepath.Base(filePath(wanted)) == "$rig.ts" {
		older = `; aqt-rig 0.3 wrote that file. This version imports from "aqt-rig", and a profile is profile(os, (m) => { ... })`
	}
	return fmt.Errorf("cannot find %s, which %s imports%s", g.relative(wanted), g.relative(from), older)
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
