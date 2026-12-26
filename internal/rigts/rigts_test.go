package rigts_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Aquitano/aqt-rig/internal/command"
	"github.com/Aquitano/aqt-rig/internal/config"
	"github.com/Aquitano/aqt-rig/internal/rigtest"
	"github.com/Aquitano/aqt-rig/internal/rigts"
	"github.com/Aquitano/aqt-rig/internal/secrets"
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
	code, child := rigts.Child(os.Args[1:], os.Stdin, os.Stdout, os.Stderr)
	if !child {
		code = rigtest.Run(m, "")
	}
	os.Exit(code) //nolint:forbidigo // A test binary has no main to return the code to.
}

// build writes a repo whose rig.ts runs body first and puts leak into the file ~/.leak.json of
// its profile, and builds it, with the repo's parent folder, whose name holds a space, as the home
// folder. extra are more files, by path, which may replace these. This test reads the plan it
// gives.
func build(t *testing.T, body, leak string, extra ...string) (string, string, config.Built, error) {
	t.Helper()
	return buildWithin(context.Background(), t, body, leak, extra...)
}

func buildWithin(ctx context.Context, t *testing.T, body, leak string, extra ...string) (string, string, config.Built, error) {
	t.Helper()
	parent := filepath.Join(t.TempDir(), "home folder")
	root := filepath.Join(parent, "repo")
	write(t, parent, "outside.ts", "export const outside = 1;\n")
	write(t, root, "rig.yaml", "")
	write(t, root, "base/rig.ts", "import type { Machine } from \"aqt-rig\";\n\nexport function base(m: Machine) {\n  m.link(\"~/.a\", \"base/a\");\n}\n")
	write(t, root, "base/a", "")
	if leak == "" {
		leak = `""`
	}
	write(t, root, "rig.ts", "import { profile, rig } from \"aqt-rig\";\nimport { base } from \"./base/rig.ts\";\n"+body+
		"\nconst leak = String("+leak+");\nexport default rig({ profiles: { lin: profile(\"linux\", (m) => {\n  base(m);\n  m.json(\"~/.leak.json\", { LEAK: leak });\n}) }, default: { linux: \"lin\" } });\n")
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
	built, err := rigts.Runtime{Home: parent, Stderr: &stderr}.Build(ctx, root)
	t.Cleanup(config.UsePlan(root, built))
	return root, stderr.String(), built, err
}

// indented is the plan built gives, as indented JSON.
func indented(t *testing.T, built config.Built) string {
	t.Helper()
	var out bytes.Buffer
	if err := json.Indent(&out, built.Plan, "", "  "); err != nil {
		t.Fatal(err)
	}
	return out.String()
}

func TestBuildRefuses(t *testing.T) {
	t.Parallel()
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
		{name: "a file outside the repo", body: `import "../outside.ts";`, want: "may import only .ts, .mts, .js, .mjs, .toml, .yaml, .yml and .json files inside the repo"},
		{name: "a package", body: `import "left-pad";`, want: "not left-pad"},
		{name: "node_modules", body: `import "./node_modules/x/index.js";`, want: "may import only .ts, .mts, .js, .mjs, .toml, .yaml, .yml and .json files inside the repo", extra: []string{"node_modules/x/index.js", "export {};\n"}},
		{name: "a URL", body: `import "https://example.com/x.ts";`, want: "not https://example.com/x.ts"},
		{name: "a query", body: `import "./base/rig.ts?v=1";`, want: "without a query or fragment, not ./base/rig.ts?v=1"},
		{name: "a fragment", body: `import "./base/rig.ts#v";`, want: "without a query or fragment, not ./base/rig.ts#v"},
		{name: "no rig() as the default export", body: `export const other = 1;`, want: "rig.ts must export default rig({ profiles: ... })", extra: []string{
			"rig.ts", "export default { profiles: {} };\n",
		}},
		{name: "a call after its profile was read", body: `let later: (() => void) | undefined; export const run = () => later?.();`, want: "aqt-rig: m.link() was called after its profile was read", extra: []string{
			"rig.ts", "import { profile, rig, type Machine } from \"aqt-rig\";\nlet saved: Machine | undefined;\nconst config = rig({ profiles: { lin: profile(\"linux\", (m) => { saved = m; }) } });\nexport default { [Object.getOwnPropertySymbols(config)[0]]: (sites: unknown) => { const result = (config as any)[Object.getOwnPropertySymbols(config)[0]](sites); saved!.link(\"~/.a\", \"base/a\"); return result; } };\n",
		}},
		{name: "a call from a promise", want: "aqt-rig: m.text() was called after its profile was read; a profile's calls happen while its function runs at rig.ts:3:", extra: []string{
			"rig.ts", "import { profile, rig } from \"aqt-rig\";\nexport default rig({ profiles: { lin: profile(\"linux\", (m) => {\n  void Promise.resolve().then(() => m.text(\"~/late\", \"late\"));\n}) } });\n",
		}},
		{name: "a call after a dynamic import", want: "aqt-rig: m.text() was called after its profile was read; a profile's calls happen while its function runs at rig.ts:3:", extra: []string{
			"rig.ts", "import { profile, rig } from \"aqt-rig\";\nexport default rig({ profiles: { lin: profile(\"linux\", (m) => {\n  void import(\"./base/later.ts\").then(() => m.text(\"~/late\", \"late\"));\n}) } });\n",
			"base/later.ts", "export {};\n",
		}},
		{name: "a late m.when() that calls nothing", want: "aqt-rig: m.when() was called after its profile was read; a profile's calls happen while its function runs at rig.ts:3:", extra: []string{
			"rig.ts", "import { env, profile, rig } from \"aqt-rig\";\nexport default rig({ profiles: { lin: profile(\"linux\", (m) => {\n  void Promise.resolve().then(() => m.when(env.A.is(\"a\"), () => {}));\n}) } });\n",
		}},
		{name: "a late call with an argument it refuses", want: "aqt-rig: m.link() was called after its profile was read; a profile's calls happen while its function runs at rig.ts:3:", extra: []string{
			"rig.ts", "import { profile, rig } from \"aqt-rig\";\nexport default rig({ profiles: { lin: profile(\"linux\", (m) => {\n  void Promise.resolve().then(() => m.link(\"/etc/a\" as never, \"base/a\"));\n}) } });\n",
		}},
		{name: "a key rig() does not take", want: "aqt-rig: rig() takes profiles and default, not defaut at rig.ts:2:", extra: []string{
			"rig.ts", "import { profile, rig } from \"aqt-rig\";\nexport default rig({ profiles: { lin: profile(\"linux\", () => {}) }, defaut: { linux: \"lin\" } } as never);\n",
		}},
		{name: "plugins, which earlier versions took", want: "aqt-rig: rig() takes profiles and default, not plugins at rig.ts:2:", extra: []string{
			"rig.ts", "import { rig } from \"aqt-rig\";\nexport default rig({ plugins: [], profiles: {} } as never);\n",
		}},
		{name: "a config of the older language", want: `cannot find $rig.ts, which rig.ts imports; aqt-rig 0.3 wrote that file`, extra: []string{
			"rig.ts", "import { rig } from \"./$rig.ts\";\nexport default rig({ profiles: {} });\n",
		}},
		{name: "a config of the older language with an escaped name", want: `which rig.ts imports; aqt-rig 0.3 wrote that file`, extra: []string{
			"rig.ts", "import { rig } from \"./%24rig.ts\";\nexport default rig({ profiles: {} });\n",
		}},
		{name: "an import that is there but cannot be resolved", body: `import "./base/one.ts";`, want: "resolve base/one.ts: ", extra: []string{
			"->base/one.ts", "two.ts",
			"->base/two.ts", "one.ts",
		}},
		{name: "an async module in a profile", want: "profile lin got an async function", extra: []string{
			"rig.ts", "import { profile, rig } from \"aqt-rig\";\nexport default rig({ profiles: { lin: profile(\"linux\", () => {}, async (m) => { m.link(\"~/.a\", \"base/a\"); }) } });\n",
		}},
		{name: "a value of the machine as a key", want: "aqt-rig: ~/.k.json has a key that holds a value of the machine, which only apply knows; a key is text the build knows at rig.ts:3:", extra: []string{
			"rig.ts", "import { env, profile, rig } from \"aqt-rig\";\nexport default rig({ profiles: { lin: profile(\"linux\", (m) => {\n  m.json(\"~/.k.json\", { [`${env.GIT_EMAIL}`]: 1 });\n}) } });\n",
		}},
		{name: "a mode inside a list", want: "aqt-rig: ~/.k.json.allow[0] holds local() inside a list, which is one value; wrap the whole list instead at rig.ts:3:", extra: []string{
			"rig.ts", "import { local, profile, rig } from \"aqt-rig\";\nexport default rig({ profiles: { lin: profile(\"linux\", (m) => {\n  m.json(\"~/.k.json\", { allow: [local(\"read\")] } as never);\n}) } });\n",
		}},
		{name: "a mode spread into an object", want: "aqt-rig: ~/.k.json spreads local() into an object, which would keep only the wrapped value; wrap the whole object instead at rig.ts:3:", extra: []string{
			"rig.ts", "import { local, profile, rig } from \"aqt-rig\";\nexport default rig({ profiles: { lin: profile(\"linux\", (m) => {\n  m.json(\"~/.k.json\", { ...local({ model: \"opus\" }), theme: \"dark\" } as never);\n}) } });\n",
		}},
		{name: "two modes spread into an object", want: "aqt-rig: ~/.k.json spreads enforce() into an object, which would keep only the wrapped value; wrap the whole object instead at rig.ts:3:", extra: []string{
			"rig.ts", "import { enforce, local, profile, rig } from \"aqt-rig\";\nexport default rig({ profiles: { lin: profile(\"linux\", (m) => {\n  m.json(\"~/.k.json\", { ...local({ a: 1 }), ...enforce({ b: 2 }) } as never);\n}) } });\n",
		}},
		{name: "sync() around a value of the machine", want: "aqt-rig: sync() takes a literal, not a value of the machine: every machine shares one value, which the repo holds at rig.ts:3:", extra: []string{
			"rig.ts", "import { env, profile, rig, sync } from \"aqt-rig\";\nexport default rig({ profiles: { lin: profile(\"linux\", (m) => {\n  m.json(\"~/.k.json\", { theme: sync(env.THEME as never, [\"dark\"]) });\n}) } });\n",
		}},
		{name: "sync() around text with a value of the machine", want: "aqt-rig: sync() takes a literal, not a value of the machine: every machine shares one value, which the repo holds at rig.ts:3:", extra: []string{
			"rig.ts", "import { env, profile, rig, sync } from \"aqt-rig\";\nexport default rig({ profiles: { lin: profile(\"linux\", (m) => {\n  m.json(\"~/.k.json\", { theme: sync(`${env.THEME}`, [`${env.THEME}`]) });\n}) } });\n",
		}},
		{name: "sync() around an object", want: "aqt-rig: sync() takes a boolean, or a string and the strings it may be, not an object at rig.ts:3:", extra: []string{
			"rig.ts", "import { profile, rig, sync } from \"aqt-rig\";\nexport default rig({ profiles: { lin: profile(\"linux\", (m) => {\n  m.json(\"~/.k.json\", { ui: sync({ theme: \"dark\" } as never) });\n}) } });\n",
		}},
		{name: "sync() whose value is not one of its choices", want: `aqt-rig: sync("dim") is not one of its choices ["dark","light"] at rig.ts:3:`, extra: []string{
			"rig.ts", "import { profile, rig, sync } from \"aqt-rig\";\nexport default rig({ profiles: { lin: profile(\"linux\", (m) => {\n  m.json(\"~/.k.json\", { theme: sync(\"dim\" as never, [\"dark\", \"light\"]) });\n}) } });\n",
		}},
		{name: "a mode outside m.json and m.toml", want: "aqt-rig: ~/.npmrc.color holds enforce(), which only m.json and m.toml take at rig.ts:3:", extra: []string{
			"rig.ts", "import { enforce, profile, rig } from \"aqt-rig\";\nexport default rig({ profiles: { lin: profile(\"linux\", (m) => {\n  m.ini(\"~/.npmrc\", { color: enforce(true) } as never);\n}) } });\n",
		}},
		{name: "a value of the machine in a command", want: "aqt-rig: shell`...` cannot hold a value of the machine, which only apply knows: name it in the step's env, as env: { NAME: env.NAME }, and read \"$NAME\" at rig.ts:3:", extra: []string{
			"rig.ts", "import { profile, rig, shell } from \"aqt-rig\";\nexport default rig({ profiles: { lin: profile(\"linux\", (m) => {\n  m.step(\"s\", { check: shell`false`, run: shell`echo ${m.user}` });\n}) } });\n",
		}},
		{name: "an argument a call does not take", want: "aqt-rig: m.json() takes 2 arguments, not 3 at rig.ts:3:", extra: []string{
			"rig.ts", "import { profile, rig } from \"aqt-rig\";\nexport default rig({ profiles: { lin: profile(\"linux\", (m) => {\n  (m.json as Function)(\"~/.k.json\", { a: 1 }, { from: \"x.json\", sync: true });\n}) } });\n",
		}},
		{name: "m.skills without its source, as earlier versions took it", want: `aqt-rig: m.skills() takes the folder of the repo that holds the skills second, as in m.skills("~/.claude/skills", "common/agents/skills", { exclude }), since rig.yaml no longer names it; when the call is in a copy of agents(), add skills: { from: "common/agents/skills" } to each agents() call, then run aqt-rig module update agents at rig.ts:3:`, extra: []string{
			"rig.ts", "import { profile, rig } from \"aqt-rig\";\nexport default rig({ profiles: { lin: profile(\"linux\", (m) => {\n  m.skills(\"~/.claude/skills\", { exclude: [\"old\"] } as never);\n}) } });\n",
		}},
		{name: "a key a step does not take", want: "aqt-rig: m.step(\"s\") takes env, check, run, undo and strictUndo, not after at rig.ts:3:", extra: []string{
			"rig.ts", "import { onPath, profile, rig, shell } from \"aqt-rig\";\nexport default rig({ profiles: { lin: profile(\"linux\", (m) => {\n  m.step(\"s\", { after: [\"links\"], check: onPath(\"x\"), run: shell`true` } as never);\n}) } });\n",
		}},
		{name: "a tool that no manager of the OS installs", want: "aqt-rig: m.tool(\"a\"): install names no package manager for a linux profile, which has mise and brew at rig.ts:3:", extra: []string{
			"rig.ts", "import { profile, rig } from \"aqt-rig\";\nexport default rig({ profiles: { lin: profile(\"linux\", (m) => {\n  m.tool(\"a\", { install: { winget: \"A.A\" } });\n}) } });\n",
		}},
		{name: "a package manager m.tool does not know", want: "aqt-rig: m.tool(\"a\"): install takes mise, brew, winget, not apt; use m.step for another one at rig.ts:3:", extra: []string{
			"rig.ts", "import { profile, rig } from \"aqt-rig\";\nexport default rig({ profiles: { lin: profile(\"linux\", (m) => {\n  m.tool(\"a\", { install: { apt: \"a\" } } as never);\n}) } });\n",
		}},
		{name: "an undo that is a script", want: "aqt-rig: m.step(\"s\"): undo takes shell`...` or pwsh`...`, whose text aqt-rig keeps on the machine, not script() at rig.ts:3:", extra: []string{
			"rig.ts", "import { onPath, profile, rig, script, shell } from \"aqt-rig\";\nexport default rig({ profiles: { lin: profile(\"linux\", (m) => {\n  m.step(\"s\", { check: onPath(\"x\"), run: shell`true`, undo: script(\"rig.ts\") as never });\n}) } });\n",
		}},
		{name: "an undo that is an installer", want: "not installer() at rig.ts:3:", extra: []string{
			"rig.ts", "import { installer, onPath, profile, rig, shell } from \"aqt-rig\";\nexport default rig({ profiles: { lin: profile(\"linux\", (m) => {\n  m.step(\"s\", { check: onPath(\"x\"), run: shell`true`, undo: installer(\"https://example.com/x.sh\") as never });\n}) } });\n",
		}},
		{name: "TypeScript that does not parse", body: `const broken: = 1;`, want: "rig.ts:3:15: Unexpected \"=\""},
		{name: "import = require", body: `import plain = require("./base/plain.ts");`, want: "require is not defined", extra: []string{"base/plain.ts", "export {};\n"}},
		{name: "a type imported as a value", body: `import { Step } from "aqt-rig";`, want: "does not provide an export named \"Step\""},
		{name: "a path of this machine", leak: `import.meta.dirname`, want: "a path of this machine"},
		{name: "a file URL of this machine", leak: `import.meta.url`, want: "a path of this machine"},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			_, _, _, err := build(t, c.body, c.leak, c.extra...)
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("Build = %v, want an error with %q", err, c.want)
			}
		})
	}
}

// The engine has one locale and reads local time as UTC, so the plan holds the same value on every
// machine.
func TestBuildPinsTheLocaleAndTheTimeZone(t *testing.T) {
	t.Parallel()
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
			t.Parallel()
			_, _, built, err := build(t, "", c.leak, "base/data.ts", "export const value = \"data\";\n",
				"package.json", `{"type": "commonjs"}`, "base/esm.js", "export const value = \"esm\";\n")
			if err != nil {
				t.Fatal(err)
			}
			if plan := indented(t, built); !strings.Contains(plan, `"LEAK": "`+c.want+`"`) {
				t.Errorf("the plan holds no LEAK %s:\n%s", c.want, plan)
			}
		})
	}
}

// rig.ts has the globals of the language and console, and nothing of Node or the web.
func TestRigTSHasOnlyTheGlobalsOfTheLanguage(t *testing.T) {
	t.Parallel()
	_, _, built, err := build(t, "", `[...Object.getOwnPropertyNames(globalThis), ...Object.getOwnPropertySymbols(globalThis).map(String)].sort().join(",")`)
	if err != nil {
		t.Fatal(err)
	}
	want := `"LEAK": "` + "AggregateError,Array,ArrayBuffer,BigInt,BigInt64Array,BigUint64Array,Boolean,DataView,Date,Error,EvalError," +
		"Float16Array,Float32Array,Float64Array,Function,Infinity,Int16Array,Int32Array,Int8Array,Iterator,JSON,Map,Math,NaN,Number," +
		"Object,Promise,Proxy,RangeError,ReferenceError,Reflect,RegExp,Set,String,Symbol,Symbol(Symbol.toStringTag),SyntaxError," +
		"TypeError,URIError,Uint16Array,Uint32Array,Uint8Array,Uint8ClampedArray,WeakMap,WeakSet,console,decodeURI,decodeURIComponent," +
		"encodeURI,encodeURIComponent,escape,eval,globalThis,isFinite,isNaN,parseFloat,parseInt,undefined,unescape" + `"`
	if plan := indented(t, built); !strings.Contains(plan, want) {
		t.Errorf("the globals differ from the allowed list:\n%s", plan)
	}
}

// A deadline shorter than Timeout stops rig.ts, and the message names the time it had left, which
// writing the repo first cuts below the caller's second.
func TestBuildSaysWhenTheCallersDeadlineStoppedIt(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	_, _, _, err := buildWithin(ctx, t, `while (true) {}`, "")
	_, after, found := strings.Cut(fmt.Sprint(err), "could not run rig.ts: stopped after ")
	if had, parseErr := time.ParseDuration(after); !found || parseErr != nil || had > time.Second {
		t.Errorf("Build = %v, want it stopped after at most 1s", err)
	}
}

// A command that is killed cannot stop the child that runs rig.ts for it, so the child stops itself.
func TestTheChildEndsWithTheCommandThatStartedIt(t *testing.T) {
	t.Parallel()
	repo := t.TempDir()
	write(t, repo, "rig.ts", "while (true) {}\n")
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	child := exec.CommandContext(ctx, self, "__evaluate-rig-ts", repo)
	parent, err := child.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := child.Start(); err != nil {
		t.Fatal(err)
	}
	time.Sleep(200 * time.Millisecond)
	if err := parent.Close(); err != nil {
		t.Fatal(err)
	}
	if err := child.Wait(); err == nil || ctx.Err() != nil {
		t.Errorf("the child ended with %v, stopped by the test: %v", err, ctx.Err())
	}
}

// A rig.ts may catch the failed import of a file that does not parse, throws, or imports a file
// that is missing or throws, and then build.
func TestBuildKeepsAnImportRigTSCaught(t *testing.T) {
	t.Parallel()
	for _, broken := range []string{
		"export const = ;\n",
		"throw new Error(\"no\");\nexport const value = 1;\n",
		"import \"./missing.ts\";\nexport const value = 1;\n",
		"import \"./throws.ts\";\nexport { value } from \"./value.ts\";\n",
		"import \"./throws.ts\";\nexport * from \"./value.ts\";\n",
	} {
		if _, _, _, err := build(t, `try { await import("./base/broken.ts"); } catch {}`, "", "base/broken.ts", broken,
			"base/throws.ts", "throw new Error(\"no\");\n", "base/value.ts", "export const value = 1;\n"); err != nil {
			t.Errorf("with %q: %v", broken, err)
		}
	}
}

// eval and Function read no source map, which a comment could name anywhere on the machine.
func TestEvalReadsNoSourceMap(t *testing.T) {
	t.Parallel()
	leak := `(() => { try { eval("throw new Error('x')\n//# sourceMappingURL=" + import.meta.url.replace(/[^/]*$/, "../outside.map")); } ` +
		`catch (e) { return String((e as Error).stack).includes("mapped.ts"); } })()`
	_, _, built, err := build(t, "", leak, "../outside.map", `{"version":3,"sources":["mapped.ts"],"names":[],"mappings":"AAAA"}`)
	if err != nil {
		t.Fatal(err)
	}
	if plan := indented(t, built); !strings.Contains(plan, `"LEAK": "false"`) {
		t.Errorf("the stack of an eval read a source map outside the repo:\n%s", plan)
	}
}

// No message names the home folder, which a report would send to the hub; it reads as ~/.
func TestNoMessageNamesTheHomeFolder(t *testing.T) {
	t.Parallel()
	root, _, _, err := build(t, `import "../outside.ts";`, "")
	home := filepath.Dir(root)
	if err == nil || !strings.Contains(err.Error(), "not ~/outside.ts") || strings.Contains(err.Error(), home) {
		t.Errorf("Build = %v", err)
	}
}

// A rig.ts that allocates without end ends its own process, also inside one builtin, and aqt-rig
// reports it. Which of the two readings passes first depends on when the collector runs.
func TestBuildStopsARigTSThatAllocatesWithoutEnd(t *testing.T) {
	t.Parallel()
	for name, body := range map[string]string{
		"a loop":           `const kept: Uint8Array[] = []; while (true) kept.push(new Uint8Array(4 << 20));`,
		"inside a builtin": `new Float64Array(90 << 20).fill(1);`,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			_, _, _, err := build(t, body, "")
			if err == nil || !strings.Contains(err.Error(), "rig.ts used more than 512 MiB of memory") && !strings.Contains(err.Error(), "rig.ts made the heap pass 640 MiB") {
				t.Errorf("Build = %v", err)
			}
		})
	}
}

func TestBuildShowsTheReasonAfterTooMuchOutput(t *testing.T) {
	t.Parallel()
	_, _, _, err := build(t, `for (let i = 0; i < 2048; i++) console.log("x".repeat(1023)); throw new Error("after the output");`, "")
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
	t.Parallel()
	for name, c := range map[string]struct{ body, leak, want string }{
		"a result": {leak: fmt.Sprintf(`"x".repeat(%d)`, rigts.ResultLimit+1), want: "rig.ts evaluated to more than 16 MiB"},
		"an error": {body: `throw new Error("x".repeat(3 << 20));`, want: "bytes more than the 2048 KiB shown"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			_, _, _, err := build(t, c.body, c.leak)
			if err == nil || !strings.Contains(err.Error(), c.want) || len(err.Error()) > 2*rigts.PrintLimit+4096 {
				text := fmt.Sprint(err)
				t.Errorf("Build failed with %d bytes, ending %q", len(text), text[max(0, len(text)-300):])
			}
		})
	}
}

func loaded(built config.Built, file string) bool {
	_, ok := built.Files[file]
	return ok
}

// A file rig.ts reads only through a computed import, or tried to import and did not find, is an
// input, so an unattended run holds back while it differs from HEAD.
func TestTheFilesLoadedHoldEveryFileAnImportTried(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		body, want string
		extra      []string
	}{
		"computed":                      {`await import("./base/" + "data.ts");`, "base/data.ts", []string{"base/data.ts", "export {};\n"}},
		"missing":                       {`try { await import("./base/optional.ts"); } catch {}`, "base/optional.ts", nil},
		"its folder is a file":          {`try { await import("./opt/optional.ts"); } catch {}`, "opt/optional.ts", []string{"opt", "a file\n"}},
		"a link that points to no file": {`try { await import("./optional.ts"); } catch {}`, "optional.ts", []string{"->optional.ts", "nowhere.ts"}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			if _, _, built, err := build(t, c.body, "", c.extra...); err != nil || !loaded(built, c.want) {
				t.Errorf("files = %v, %v; want %s among them", built.Files, err, c.want)
			}
		})
	}
}

func TestTheHelperIsNeverWrittenThroughALinkOutOfTheRepo(t *testing.T) {
	t.Parallel()
	parent := t.TempDir()
	repo := filepath.Join(parent, "repo")
	outside := filepath.Join(parent, "outside")
	write(t, repo, "rig.yaml", "")
	write(t, repo, ".env.schema", "EDITOR=vi\n")
	if err := os.MkdirAll(outside, 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(repo, ".rig")); err != nil {
		t.Fatal(err)
	}
	types := rigts.GenerateTypes(t.Context(), secrets.Tools{Home: t.TempDir(), Repo: repo, Getenv: os.Getenv, Environ: os.Environ()})
	if types.Loose == nil || !strings.Contains(types.Loose.Error(), ".rig leads outside the repo") {
		t.Errorf("GenerateTypes = %v", types.Loose)
	}
	if err := rigts.WriteHelper(t.Context(), repo, types); err == nil || !strings.Contains(err.Error(), ".rig leads outside the repo") {
		t.Errorf("WriteHelper = %v", err)
	}
	if entries, _ := os.ReadDir(outside); len(entries) != 0 {
		t.Errorf("the helper was written outside the repo: %v", entries)
	}
}

// tsc runs tsc on dir, a copy of testdata/name, after writing its helper with types and copying the
// library modules into it as aqt-rig module add does, and fails the test with what tsc printed.
func tsc(t *testing.T, name string, types func(dir string) rigts.ValueTypes) {
	t.Helper()
	if os.Getenv("AQT_RIG_TEST_TSC") != "1" {
		t.Skip("set AQT_RIG_TEST_TSC=1 to run tsc on testdata/" + name)
	}
	dir := t.TempDir()
	if err := os.CopyFS(dir, os.DirFS(filepath.Join("testdata", name))); err != nil {
		t.Fatal(err)
	}
	if err := rigts.WriteHelper(t.Context(), dir, types(dir)); err != nil {
		t.Fatal(err)
	}
	for _, module := range []string{"agents", "argus", "cliproxy", "git", "t3code"} {
		if _, err := rigts.Add(t.Context(), dir, module, "dev"); err != nil {
			t.Fatal(err)
		}
	}
	cmd := exec.Command("tsc", "-p", ".", "--pretty", "false")
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Errorf("tsc: %v\n%s", err, out)
	}
}

// testdata/mistakes holds a file of mistakes, each marked @ts-expect-error, so a change to the
// helper, the library or the types Varlock writes that weakens an error, or a type error in the
// library, fails tsc.
func TestTypeScriptReportsEachMistake(t *testing.T) {
	t.Parallel()
	tsc(t, "mistakes", func(dir string) rigts.ValueTypes {
		types := rigts.GenerateTypes(t.Context(), secrets.Tools{Home: t.TempDir(), Repo: dir, Getenv: os.Getenv, Environ: os.Environ()})
		if types.Loose != nil {
			if os.Getenv("CI") != "" {
				t.Fatalf("varlock wrote no types: %v", types.Loose)
			}
			t.Skipf("varlock wrote no types: %v", types.Loose)
		}
		return types
	})
}

// Without Varlock, the helper is still written, and allows every name as public text.
func TestWithoutVarlockTheHelperAllowsEveryName(t *testing.T) {
	t.Parallel()
	tsc(t, "loose", func(dir string) rigts.ValueTypes {
		types := rigts.GenerateTypes(t.Context(), secrets.Tools{Home: t.TempDir(), Repo: dir, Getenv: func(string) string { return "" }})
		if !errors.Is(types.Loose, command.ErrNotFound) {
			t.Errorf("GenerateTypes = %v, want varlock not found", types.Loose)
		}
		return types
	})
}

func TestBuildRefusesAnImportThroughALink(t *testing.T) {
	t.Parallel()
	_, _, _, err := build(t, `import "./base/linked.ts";`, "", "base/real.ts", "export {};\n", "->base/linked.ts", "real.ts")
	if err == nil || !strings.Contains(err.Error(), "may not import through a link") {
		t.Errorf("Build = %v", err)
	}
}

// A backslash in a command reaches the shell as the owner wrote it, not as JavaScript reads it.
// Only the two escapes TypeScript needs in a template, \${ and \`, lose theirs.
func TestACommandKeepsItsTextButForTheEscapesTypeScriptNeeds(t *testing.T) {
	t.Parallel()
	for _, c := range []struct{ check, run, wantCheck, wantRun string }{
		{`grep -q '\.json$' "${"$"}HOME/list"\n`, `Write-Output "a\tb"`, `grep -q '\.json$' "$HOME/list"\n`, `Write-Output "a\tb"`},
		{"grep -q '\\.json$' \"\\${VALUE}\" \\`true\\`", "Write-Output \"a\\`tb \\${env:VALUE} \\.\"", "grep -q '\\.json$' \"${VALUE}\" `true`", "Write-Output \"a`tb ${env:VALUE} \\.\""},
	} {
		root, _, _, err := build(t, "", "", "rig.ts", "import { profile, pwsh, rig, shell } from \"aqt-rig\";\nexport default rig({ profiles: { win: profile(\"windows\", (m) => {\n  m.step(\"s\", { check: shell`"+c.check+"`, run: pwsh`"+c.run+"` });\n}) } });\n")
		if err != nil {
			t.Fatal(err)
		}
		plan, err := config.Load(root, "win", config.Windows)
		if err != nil {
			t.Fatal(err)
		}
		if steps := plan.Of(config.StepCall); len(steps) != 1 || steps[0].Check.Arg != c.wantCheck || steps[0].Run.Arg != c.wantRun {
			t.Errorf("steps = %+v, want %s and %s", steps, c.wantCheck, c.wantRun)
		}
	}
}

func TestARepoWithoutRigTsIsNamed(t *testing.T) {
	root := t.TempDir()
	write(t, root, "rig.yaml", "")
	_, err := rigts.Runtime{Home: t.TempDir(), Stderr: &bytes.Buffer{}}.Build(context.Background(), root)
	if err == nil || !strings.Contains(err.Error(), "cannot find rig.ts at the root of the repo") || strings.Contains(err.Error(), root) {
		t.Errorf("got %v, want cannot find rig.ts at the root of the repo, without its path", err)
	}
}

func TestBuildImportsData(t *testing.T) {
	t.Parallel()
	_, _, built, err := build(t, `
import prefs from "./base/user.toml";
import models from "./base/models.yaml";
import flags from "./base/flags.json" with { type: "json" };
const {default: labels} = await import("./base/" + "labels.yml");
const model = models[prefs.model];
`, `[model.price, model.since, labels[1], flags.enabled, flags.__proto__, Object.isFrozen(model), Object.isFrozen(labels)].join("|")`,
		"base/user.toml", "model = \"pro\"\n",
		"base/models.yaml", "pro:\n  price: 12\n  since: 2026-01-15\n",
		"base/flags.json", `{"enabled":true, "__proto__":"mine"}`,
		"base/labels.yml", "- free\n- '🧑‍💻 ${text}'\n")
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"base/user.toml", "base/models.yaml", "base/flags.json", "base/labels.yml"} {
		if !loaded(built, name) {
			t.Errorf("missing build input %s in %v", name, built.Files)
		}
	}
	if plan := indented(t, built); !strings.Contains(plan, `"LEAK": "12|2026-01-15|🧑‍💻 ${text}|true|mine|true|true"`) {
		t.Errorf("imported data in the plan:\n%s", plan)
	}
}

func TestBuildRefusesData(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name, want string
		extra      []string
	}{
		{"../outside.toml", "files inside the repo", nil},
		{"./node_modules/test/data.yaml", "files inside the repo", nil},
		{"./.git/config.json", "files inside the repo", nil},
		{"./.rig/mapper/package.json", "generated for the editor", nil},
		{"./.env.local", "files inside the repo", nil},
		{"./base/data.yaml", "may not import through a link", []string{"base/user.yaml", "visible", "->base/data.yaml", "user.yaml"}},
		{"./base/prefs.toml", "base/prefs.toml:2", []string{"base/prefs.toml", "a = 1\nb = !\n"}},
		{"./base/prefs.yaml", "duplicate YAML key", []string{"base/prefs.yaml", "a: 1\na: 2\n"}},
		{"./base/prefs.yml", "anchors and aliases", []string{"base/prefs.yml", "a: &a 1\nb: *a\n"}},
		{"./base/many.yml", "RIG1", []string{"base/many.yml", "---\na: 1\n---\na: 2\n"}},
		{"./base/prefs.json", "base/prefs.json:2", []string{"base/prefs.json", "{\ninvalid}"}},
		{"./base/large.yaml", "base/large.yaml:2", []string{"base/large.yaml", "a: \"1e400\"\nb: -1e400\n"}},
		{"./base/latin.ts", "base/latin.ts: is not UTF-8", []string{"base/latin.ts", "export const a = \"caf\xe9\"\n"}},
		{"./base/large.json", "safe range", []string{"base/large.json", "9007199254740993"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			_, _, _, err := build(t, fmt.Sprintf("import %q;", c.name), "", c.extra...)
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Errorf("got %v, want %s", err, c.want)
			}
		})
	}
}

func TestTheHelperNeedsItsRepoExtensionToUseTheMapper(t *testing.T) {
	t.Parallel()
	repo := t.TempDir()
	write(t, repo, "tsconfig.json", `{"contentMappers":[{"package":"./.rig/mapper","extensions":[".toml"]}]}`)
	if _, err := (rigts.Runtime{}).RefreshHelper(t.Context(), repo); err != nil {
		t.Fatal(err)
	}
	helper, err := os.ReadFile(filepath.Join(repo, rigts.HelperFile))
	if err != nil || strings.Contains(string(helper), "mapper/repo.aqt") {
		t.Errorf("helper should not import an excluded extension: %v", err)
	}
}

func TestTheMapperIsNeverWrittenThroughALink(t *testing.T) {
	t.Parallel()
	repo, outside := t.TempDir(), t.TempDir()
	write(t, repo, ".rig/aqt-rig.ts", "")
	write(t, repo, "tsconfig.json", `{"contentMappers":[{"package":"./.rig/mapper"}]}`)
	if err := os.Symlink(outside, filepath.Join(repo, ".rig", "mapper")); err != nil {
		t.Skipf("this machine cannot make links: %v", err)
	}
	if _, err := (rigts.Runtime{}).RefreshHelper(t.Context(), repo); err == nil || !strings.Contains(err.Error(), ".rig/mapper") {
		t.Errorf("WriteHelper = %v", err)
	}
	if entries, _ := os.ReadDir(outside); len(entries) != 0 {
		t.Errorf("wrote outside the repo: %v", entries)
	}
	if helper, err := os.ReadFile(filepath.Join(repo, rigts.HelperFile)); err != nil || len(helper) != 0 {
		t.Errorf("the helper names a mapper that was not written: %d bytes, %v", len(helper), err)
	}
}

// aqt-rig keeps a .env.schema of its own in .rig/varlock. A link there would have it replace the
// owner's.
func TestTheSchemaOfTheRepoIsNeverWrittenThroughALinkInRig(t *testing.T) {
	t.Parallel()
	repo := t.TempDir()
	write(t, repo, ".env.schema", "EDITOR=vi\n")
	write(t, repo, ".rig/aqt-rig.ts", "")
	if err := os.Symlink("..", filepath.Join(repo, ".rig", "varlock")); err != nil {
		t.Skipf("this machine cannot make links: %v", err)
	}
	types := rigts.GenerateTypes(t.Context(), secrets.Tools{Home: t.TempDir(), Repo: repo, Getenv: os.Getenv, Environ: os.Environ()})
	schema, err := os.ReadFile(filepath.Join(repo, ".env.schema"))
	if err != nil || string(schema) != "EDITOR=vi\n" || types.Loose == nil || !strings.Contains(types.Loose.Error(), ".rig/varlock is no folder") {
		t.Errorf(".env.schema holds %q (%v), and the types say %v", schema, err, types.Loose)
	}
}
