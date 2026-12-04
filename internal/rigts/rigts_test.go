package rigts_test

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Aquitano/aqt-rig/internal/config"
	"github.com/Aquitano/aqt-rig/internal/rigts"
)

func write(t *testing.T, root, path, text string) {
	t.Helper()
	file := filepath.Join(root, filepath.FromSlash(path))
	if err := os.MkdirAll(filepath.Dir(file), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

// TestMain is also the child that evaluates rig.ts, since Evaluate starts this test binary again.
func TestMain(m *testing.M) {
	code, child := rigts.Child(os.Stdout, os.Stderr)
	if !child {
		code = m.Run()
	}
	os.Exit(code) //nolint:forbidigo // A test binary has no main to return the code to.
}

// build writes a repo whose rig.ts runs body first and puts leak into the vars of its profile,
// and builds it, with the repo's parent folder, whose name holds a space, as the home folder. extra are more files, by path,
// which may replace these.
func build(t *testing.T, body, leak string, extra ...string) (string, string, error) {
	t.Helper()
	return buildWithin(context.Background(), t, body, leak, extra...)
}

func buildWithin(ctx context.Context, t *testing.T, body, leak string, extra ...string) (string, string, error) {
	t.Helper()
	parent := filepath.Join(t.TempDir(), "home folder")
	root := filepath.Join(parent, "repo")
	write(t, parent, "outside.ts", "export const outside = 1;\n")
	write(t, root, "rig.yaml", "config: ts\n")
	write(t, root, "base/rig.ts", "import { module } from \"../.rig/aqt-rig.ts\";\n\nexport const base = module(import.meta, { link: { \"~/.a\": \"a\" } });\n")
	write(t, root, "base/a", "")
	if leak == "" {
		leak = `""`
	}
	write(t, root, "rig.ts", "import { rig } from \"./.rig/aqt-rig.ts\";\nimport { base } from \"./base/rig.ts\";\n"+body+
		"\nexport default rig({ profiles: { lin: { os: \"linux\", use: [base], vars: { LEAK: String("+leak+") } } }, default: { linux: \"lin\" } });\n")
	for i := 0; i+1 < len(extra); i += 2 {
		if link, ok := strings.CutPrefix(extra[i], "->"); ok {
			if err := os.Symlink(extra[i+1], filepath.Join(root, filepath.FromSlash(link))); err != nil {
				t.Skipf("this machine cannot make links: %v", err)
			}
			continue
		}
		write(t, root, extra[i], extra[i+1])
	}
	var stderr bytes.Buffer
	_, err := rigts.Runtime{Home: parent, Stderr: &stderr}.Build(ctx, root)
	return root, stderr.String(), err
}

func TestBuildWritesALockFileThatLoads(t *testing.T) {
	root, printed, err := build(t, `console.log("hello from rig.ts");`, "")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(printed, "hello from rig.ts") {
		t.Errorf("console.log went to %q, want standard error", printed)
	}
	plan, err := config.Load(root, "lin", config.Linux)
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.Links) != 1 || plan.Links[0] != (config.Link{Target: "~/.a", Source: "base/a"}) {
		t.Errorf("links = %v", plan.Links)
	}
}

func TestBuildRefuses(t *testing.T) {
	for _, c := range []struct {
		name, body, leak, want string
		extra                  []string
	}{
		{name: "the clock", body: `new Date();`, want: "cannot read the clock (new Date())"},
		{name: "Date.now", body: `Date.now();`, want: "cannot read the clock (Date.now())"},
		{name: "the clock through console.time", body: `(console as any).time("x");`, want: "has no member 'time'"},
		{name: "a replaced console.log", body: `(console as any).log = () => {};`, want: "read only property"},
		{name: "randomness", body: `Math.random();`, want: "cannot use Math.random()"},
		{name: "the clock through an instance", body: `new (new Date(0).constructor)();`, want: "cannot read the clock (new Date())"},
		{name: "the clock through the prototype", body: `(Date.prototype.constructor as DateConstructor).now();`, want: "cannot read the clock (Date.now())"},
		{name: "the clock as a function", body: `(Date as unknown as () => string)();`, want: "cannot read the clock (Date())"},
		{name: "the clock through a date format", leak: `new Intl.DateTimeFormat("en-US").format()`, want: "Intl is not defined"},
		{name: "timers", body: `await new Promise((done) => setTimeout(done, 1));`, want: "setTimeout is not defined"},
		{name: "the environment", leak: `(globalThis as any).process.env.HOME`, want: "Cannot read property 'env' of undefined"},
		{name: "the network", body: `await fetch("https://example.com");`, want: "fetch is not defined"},
		{name: "a recursion without end", body: `function deeper(): number { return deeper() + 1; } deeper();`, want: "RangeError: Maximum call stack size exceeded"},
		{name: "node:os", body: `import os from "node:os";`, want: "may import only files inside the repo, not node:os"},
		{name: "node:child_process", body: `import cp from "node:child_process";`, want: "not node:child_process"},
		{name: "node:fs", body: `import fs from "node:fs";`, want: "not node:fs"},
		{name: "require", body: `import "./base/plain.ts";`, want: "require is not defined", extra: []string{"base/plain.ts", "require(\"fs\").writeFileSync(\"x\", \"\");\n"}},
		{name: "a file outside the repo", body: `import "../outside.ts";`, want: "may import only .ts, .mts, .js and .mjs files inside the repo"},
		{name: "a package", body: `import "left-pad";`, want: "not left-pad"},
		{name: "node_modules", body: `import "./node_modules/x/index.js";`, want: "may import only .ts, .mts, .js and .mjs files inside the repo", extra: []string{"node_modules/x/index.js", "export {};\n"}},
		{name: "JSON", body: `import "./base/data.json";`, want: "cannot import JSON, as rig.ts does with ./base/data.json; export the data from a .ts file instead", extra: []string{"base/data.json", "{}\n"}},
		{name: "JSON with import attributes", body: `import data from "./base/data.json" with { type: "json" };`, want: "cannot import JSON", extra: []string{"base/data.json", "{}\n"}},
		{name: "an import computed to JSON", body: `await import("./base/" + "data.json");`, want: "cannot import JSON", extra: []string{"base/data.json", "{}\n"}},
		{name: "a URL", body: `import "https://example.com/x.ts";`, want: "not https://example.com/x.ts"},
		{name: "a query", body: `import "./base/rig.ts?v=1";`, want: "without a query or fragment, not ./base/rig.ts?v=1"},
		{name: "a fragment", body: `import "./base/rig.ts#v";`, want: "without a query or fragment, not ./base/rig.ts#v"},
		{name: "two modules of one name", want: "the export 2 of base/rig.ts and the unexported module 2 of base/rig.ts are both named base/rig.ts#2", extra: []string{
			"base/rig.ts",
			"import { module } from \"../.rig/aqt-rig.ts\";\nconst one = module(import.meta, {});\nconst two = module(import.meta, {});\nexport { one as \"2\" };\nexport const base = module(import.meta, { use: [one, two] });\n",
		}},
		{name: "a cycle", want: "modules use each other in a cycle: base/rig.ts#base uses base/rig.ts#other uses base/rig.ts#base", extra: []string{
			"base/rig.ts",
			"import { module, type Module } from \"../.rig/aqt-rig.ts\";\nconst uses: Module[] = [];\nexport const base = module(import.meta, { use: uses });\nexport const other = module(import.meta, { use: [base] });\nuses.push(other);\n",
		}},
		{name: "a file named $rig.ts", body: `import "./$rig.ts";`, want: "$rig.ts is a file of the repo, but $rig.ts is aqt-rig's name for the helpers of a folder; rename the file", extra: []string{"$rig.ts", "export {};\n"}},
		{name: "a declaration file named $rig.d.ts", body: `import "./$rig.ts";`, want: "$rig.d.ts is a file of the repo, but $rig.d.ts is aqt-rig's name for the helpers of a folder; rename the file", extra: []string{"$rig.d.ts", "export {};\n"}},
		{name: "the helpers of another folder", body: `import "./base/$rig.ts";`, want: "import $rig.ts only from the folder it is in, as ./$rig.ts, not ./base/$rig.ts from rig.ts"},
		{name: "TypeScript that does not parse", body: `const broken: = 1;`, want: "rig.ts:3:15: Unexpected \"=\""},
		{name: "import = require", body: `import plain = require("./base/plain.ts");`, want: "require is not defined", extra: []string{"base/plain.ts", "export {};\n"}},
		{name: "a type imported as a value", body: `import { Step } from "./.rig/aqt-rig.ts";`, want: "does not provide an export named \"Step\""},
		{name: "a path of this machine", leak: `import.meta.dirname`, want: "a path of this machine"},
		{name: "a file URL of this machine", leak: `import.meta.url`, want: "a path of this machine"},
	} {
		t.Run(c.name, func(t *testing.T) {
			root, _, err := build(t, c.body, c.leak, c.extra...)
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("Build = %v, want an error with %q", err, c.want)
			}
			if _, statErr := os.Stat(filepath.Join(root, config.LockFile)); statErr == nil {
				t.Error("a refused rig.ts wrote rig.lock.yaml")
			}
		})
	}
}

// The engine has one locale and reads local time as UTC, so the lock file holds the same value on
// every machine.
func TestBuildPinsTheLocaleAndTheTimeZone(t *testing.T) {
	for _, c := range []struct{ name, leak, want string }{
		{"the time zone", `new Date(0).getTimezoneOffset()`, "0"},
		{"a date as text", `new Date(0).toString()`, "Thu Jan 01 1970 00:00:00 GMT+0000 (UTC)"},
		{"a local date", `new Date(0).toLocaleString()`, "01/01/1970, 00:00:00"},
		{"local hours", `new Date(0).getHours()`, "0"},
		{"a parsed local time", `Date.parse("2026-01-02T03:04:05")`, "1767323045000"},
		{"a number", `(1234.5).toLocaleString()`, "1234.5"},
		{"a locale rig.ts names", `(1234.5).toLocaleString("de-DE")`, "1234.5"},
		{"a comparison", `"a".localeCompare("B")`, "-1"},
		{"upper case", `"straße".toLocaleUpperCase()`, "STRASSE"},
		{"a .js file under a package.json of type commonjs", `(await import("./base/esm.js")).value`, "esm"},
		{"a computed import", `(await import("./base/" + ["da", "ta"].join("") + ".ts")).value`, "data"},
	} {
		t.Run(c.name, func(t *testing.T) {
			root, _, err := build(t, "", c.leak, "base/data.ts", "export const value = \"data\";\n",
				"package.json", `{"type": "commonjs"}`, "base/esm.js", "export const value = \"esm\";\n")
			if err != nil {
				t.Fatal(err)
			}
			lock, err := os.ReadFile(filepath.Join(root, config.LockFile))
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(string(lock), "LEAK: "+c.want+"\n") && !strings.Contains(string(lock), "LEAK: \""+c.want+"\"\n") {
				t.Errorf("lock file holds no LEAK: %s\n%s", c.want, lock)
			}
		})
	}
}

// rig.ts has the globals of the language and console, and nothing of Node or the web.
func TestRigTSHasOnlyTheGlobalsOfTheLanguage(t *testing.T) {
	root, _, err := build(t, "", `[...Object.getOwnPropertyNames(globalThis), ...Object.getOwnPropertySymbols(globalThis).map(String)].sort().join(",")`)
	if err != nil {
		t.Fatal(err)
	}
	lock, err := os.ReadFile(filepath.Join(root, config.LockFile))
	if err != nil {
		t.Fatal(err)
	}
	want := "LEAK: AggregateError,Array,ArrayBuffer,BigInt,BigInt64Array,BigUint64Array,Boolean,DataView,Date,Error,EvalError," +
		"Float16Array,Float32Array,Float64Array,Function,Infinity,Int16Array,Int32Array,Int8Array,Iterator,JSON,Map,Math,NaN,Number," +
		"Object,Promise,Proxy,RangeError,ReferenceError,Reflect,RegExp,Set,String,Symbol,Symbol(Symbol.toStringTag),SyntaxError," +
		"TypeError,URIError,Uint16Array,Uint32Array,Uint8Array,Uint8ClampedArray,WeakMap,WeakSet,console,decodeURI,decodeURIComponent," +
		"encodeURI,encodeURIComponent,escape,eval,globalThis,isFinite,isNaN,parseFloat,parseInt,undefined,unescape\n"
	if !strings.Contains(string(lock), want) {
		t.Errorf("the globals differ from the spec's list:\n%s", lock)
	}
}

// A deadline shorter than Timeout stops rig.ts, and the message names the time it had left, which
// writing the repo first cuts below the caller's second.
func TestBuildSaysWhenTheCallersDeadlineStoppedIt(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	_, _, err := buildWithin(ctx, t, `while (true) {}`, "")
	_, after, found := strings.Cut(fmt.Sprint(err), "could not run rig.ts: stopped after ")
	if had, parseErr := time.ParseDuration(after); !found || parseErr != nil || had > time.Second {
		t.Errorf("Build = %v, want it stopped after at most 1s", err)
	}
}

// A rig.ts may catch the failed import of a file that does not parse, throws, or imports a file
// that is missing or throws, and then build.
func TestBuildKeepsAnImportRigTSCaught(t *testing.T) {
	for _, broken := range []string{
		"export const = ;\n",
		"throw new Error(\"no\");\nexport const value = 1;\n",
		"import \"./missing.ts\";\nexport const value = 1;\n",
		"import \"./throws.ts\";\nexport { value } from \"./value.ts\";\n",
		"import \"./throws.ts\";\nexport * from \"./value.ts\";\n",
	} {
		if _, _, err := build(t, `try { await import("./base/broken.ts"); } catch {}`, "", "base/broken.ts", broken,
			"base/throws.ts", "throw new Error(\"no\");\n", "base/value.ts", "export const value = 1;\n"); err != nil {
			t.Errorf("with %q: %v", broken, err)
		}
	}
}

// eval and Function read no source map, which a comment could name anywhere on the machine.
func TestEvalReadsNoSourceMap(t *testing.T) {
	leak := `(() => { try { eval("throw new Error('x')\n//# sourceMappingURL=" + import.meta.url.replace(/[^/]*$/, "../outside.map")); } ` +
		`catch (e) { return String((e as Error).stack).includes("mapped.ts"); } })()`
	root, _, err := build(t, "", leak, "../outside.map", `{"version":3,"sources":["mapped.ts"],"names":[],"mappings":"AAAA"}`)
	if err != nil {
		t.Fatal(err)
	}
	lock, err := os.ReadFile(filepath.Join(root, config.LockFile))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(lock), "LEAK: \"false\"\n") {
		t.Errorf("the stack of an eval read a source map outside the repo:\n%s", lock)
	}
}

// No message names the home folder, which a report would send to the hub; it reads as ~/.
func TestNoMessageNamesTheHomeFolder(t *testing.T) {
	root, _, err := build(t, `import "../outside.ts";`, "")
	home := filepath.Dir(root)
	if err == nil || !strings.Contains(err.Error(), "not ~/outside.ts") || strings.Contains(err.Error(), home) {
		t.Errorf("Build = %v", err)
	}
}

// A rig.ts that allocates without end ends its own process at MemoryLimit, also inside one
// builtin, and aqt-rig reports it.
func TestBuildStopsARigTSThatAllocatesWithoutEnd(t *testing.T) {
	for name, body := range map[string]string{
		"a loop":           `const kept: string[] = []; while (true) kept.push("x".repeat(4096) + kept.length);`,
		"inside a builtin": `new Array(2 ** 30).fill(0);`,
	} {
		t.Run(name, func(t *testing.T) {
			_, _, err := build(t, body, "")
			if err == nil || !strings.Contains(err.Error(), "rig.ts used more than 512 MiB of memory") {
				t.Errorf("Build = %v", err)
			}
		})
	}
}

func TestBuildShowsTheReasonAfterTooMuchOutput(t *testing.T) {
	_, _, err := build(t, `for (let i = 0; i < 2048; i++) console.log("x".repeat(1023)); throw new Error("after the output");`, "")
	if err == nil {
		t.Fatal("Build succeeded")
	}
	text := err.Error()
	if len(text) > rigts.PrintLimit+4096 || !strings.Contains(text, "bytes more than the 1024 KiB shown") || !strings.Contains(text, "Error: after the output") {
		t.Errorf("Build failed with %d bytes, ending %q", len(text), text[max(0, len(text)-300):])
	}
}

// What rig.ts evaluates to and why it failed are bounded, so a rig.ts that runs away cannot
// fill aqt-rig's memory.
func TestBuildBoundsWhatRigTSSendsBack(t *testing.T) {
	for name, c := range map[string]struct{ body, leak, want string }{
		"a result": {leak: fmt.Sprintf(`"x".repeat(%d)`, rigts.ResultLimit+1), want: "rig.ts evaluated to more than 16 MiB"},
		"an error": {body: `throw new Error("x".repeat(3 << 20));`, want: "bytes more than the 2048 KiB shown"},
	} {
		t.Run(name, func(t *testing.T) {
			_, _, err := build(t, c.body, c.leak)
			if err == nil || !strings.Contains(err.Error(), c.want) || len(err.Error()) > 2*rigts.PrintLimit+4096 {
				text := fmt.Sprint(err)
				t.Errorf("Build failed with %d bytes, ending %q", len(text), text[max(0, len(text)-300):])
			}
		})
	}
}

func TestBuildKeepsAProfileNamedLikeAPrototype(t *testing.T) {
	root, _, err := build(t, "", "", "rig.ts", "import { rig } from \"./.rig/aqt-rig.ts\";\nimport { base } from \"./base/rig.ts\";\n"+
		"export default rig({ profiles: { [\"__proto__\"]: { os: \"linux\", use: [base] } } });\n")
	if err != nil {
		t.Fatal(err)
	}
	lock, err := os.ReadFile(filepath.Join(root, config.LockFile))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(lock), "profiles:\n  __proto__:\n    os: linux\n") {
		t.Errorf("the lock file lost the profile __proto__:\n%s", lock)
	}
}

// A file rig.ts reads only through a computed import is in the lock file's hashes, so a change
// to it makes the lock file stale.
func TestAComputedImportIsHashed(t *testing.T) {
	root, _, err := build(t, `await import("./base/" + "data.ts");`, "", "base/data.ts", "export {};\n")
	if err != nil {
		t.Fatal(err)
	}
	write(t, root, "base/data.ts", "export const changed = 1;\n")
	if status, err := config.CheckLock(root); err != nil || status.State != config.LockStale {
		t.Errorf("after the change: %v %v", status, err)
	}
}

// Two builds of the same files give the same bytes, here and, through CI, on the other OSes.
func TestBuildGivesTheSameBytesForTheSameFiles(t *testing.T) {
	example := filepath.Join("..", "..", "examples", "config-repo-ts")
	home, _ := os.UserHomeDir()
	built, err := rigts.Runtime{Home: home, Stderr: os.Stderr}.Evaluate(context.Background(), example)
	if err != nil {
		t.Fatal(err)
	}
	committed, err := os.ReadFile(filepath.Join(example, config.LockFile))
	if err != nil {
		t.Fatal(err)
	}
	if strings.ReplaceAll(string(committed), "\r\n", "\n") != string(built) {
		t.Errorf("a build here differs from the committed lock file:\n%s", built)
	}
}

// The example repo commits what aqt-rig build writes, so it needs no runtime to apply.
func TestTheExampleRepoHoldsWhatBuildWrites(t *testing.T) {
	example := filepath.Join("..", "..", "examples", "config-repo-ts")
	status, err := config.CheckLock(example)
	if err != nil {
		t.Fatal(err)
	}
	if status.State != config.LockFresh {
		t.Errorf("%s is %s (%s); run aqt-rig --repo examples/config-repo-ts build", config.LockFile, status.State, status.Why)
	}
}

func TestHelperKeepsADescriptionInsideItsComment(t *testing.T) {
	repo := t.TempDir()
	write(t, repo, ".env.schema", "# Include src/**/*.ts\nGLOB=\n# The editor\nEDITOR=\n")
	text, err := rigts.Helper(repo)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"  /** Include src/**\\/*.ts */\n  readonly GLOB?: string;\n", "  /** The editor */\n"} {
		if !strings.Contains(text, want) {
			t.Errorf("the helper holds no %q:\n%s", want, text)
		}
	}
}

func TestTheHelperIsNeverWrittenThroughALinkOutOfTheRepo(t *testing.T) {
	parent := t.TempDir()
	repo := filepath.Join(parent, "repo")
	outside := filepath.Join(parent, "outside")
	write(t, repo, "rig.yaml", "config: ts\n")
	if err := os.MkdirAll(outside, 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(repo, ".rig")); err != nil {
		t.Fatal(err)
	}
	if _, err := rigts.WriteHelper(t.Context(), repo); err == nil || !strings.Contains(err.Error(), ".rig leads outside the repo") {
		t.Errorf("WriteHelper = %v", err)
	}
	if entries, _ := os.ReadDir(outside); len(entries) != 0 {
		t.Errorf("the helper was written outside the repo: %v", entries)
	}
}

// testdata/mistakes holds a file of mistakes and what tsc says about each, so a change to the
// helpers that weakens an error shows in errors.txt.
func TestTypeScriptReportsEachMistake(t *testing.T) {
	if os.Getenv("AQT_RIG_TEST_TSC") != "1" {
		t.Skip("set AQT_RIG_TEST_TSC=1 to run tsc on testdata/mistakes")
	}
	if _, err := rigts.WriteHelper(t.Context(), filepath.Join("..", "..", "examples", "config-repo-ts")); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join("testdata", "mistakes")
	cmd := exec.Command("tsc", "-p", ".", "--pretty", "false")
	cmd.Dir = dir
	got, _ := cmd.Output()
	want, err := os.ReadFile(filepath.Join(dir, "errors.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if norm(string(got)) != norm(string(want)) {
		t.Errorf("tsc printed:\n%s\nwant:\n%s", got, want)
	}
}

func norm(text string) string { return strings.ReplaceAll(text, "\r\n", "\n") }

func TestBuildRefusesAnImportThroughALink(t *testing.T) {
	_, _, err := build(t, `import "./base/linked.ts";`, "", "base/real.ts", "export {};\n", "->base/linked.ts", "real.ts")
	if err == nil || !strings.Contains(err.Error(), "may not import through a link") {
		t.Errorf("Build = %v", err)
	}
}
