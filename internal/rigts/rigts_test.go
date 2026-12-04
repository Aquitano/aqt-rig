package rigts_test

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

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

func needNode(t *testing.T) {
	t.Helper()
	if os.Getenv("AQT_RIG_TEST_NODE") != "1" {
		t.Skip("set AQT_RIG_TEST_NODE=1 to run rig.ts with Node through mise")
	}
}

// build writes a repo whose rig.ts runs body first and puts leak into the vars of its profile,
// and builds it with Node through mise. extra are more files, by path, which may replace these.
func build(t *testing.T, body, leak string, extra ...string) (string, string, error) {
	t.Helper()
	needNode(t)
	parent := t.TempDir()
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
	home, _ := os.UserHomeDir()
	var stderr bytes.Buffer
	rt := rigts.Runtime{Home: home, Getenv: os.Getenv, Stderr: &stderr}
	_, err := rt.Build(context.Background(), root)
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
		{name: "performance.now", body: `performance.now();`, want: "cannot read the clock (performance)"},
		{name: "performance.timeOrigin", leak: `performance.timeOrigin`, want: "cannot read the clock (performance)"},
		{name: "the clock through a performance mark", leak: `performance.mark("x").startTime`, want: "cannot read the clock (performance)"},
		{name: "the clock through an event", leak: `new Event("x").timeStamp`, want: "cannot use Event, which is not part of the plain JavaScript a config needs"},
		{name: "memory nobody wrote", leak: `(globalThis as any).Buffer.allocUnsafe(8).toString("hex")`, want: "cannot use Buffer"},
		{name: "a timer through AbortSignal", body: `AbortSignal.timeout(1);`, want: "cannot use AbortSignal"},
		{name: "the clock through a date format", leak: `new Intl.DateTimeFormat("en-US", {dateStyle: "full", timeStyle: "long"}).format()`, want: "cannot read the clock (Intl.DateTimeFormat without a date)"},
		{name: "the clock through date format parts", leak: `new Intl.DateTimeFormat("en-US").formatToParts().length`, want: "cannot read the clock (Intl.DateTimeFormat without a date)"},
		{name: "the clock through console.time", body: `(console as any).time("x");`, want: "console.time is not a function"},
		{name: "a replaced console.log", body: `(console as any).log = () => {};`, want: "read only property"},
		{name: "what loading the globals left under symbols", leak: `(globalThis as any)[Symbol.for("undici.globalDispatcher.1")].constructor.name`, want: "Cannot read properties of undefined"},
		{name: "randomness", body: `Math.random();`, want: "cannot use Math.random()"},
		{name: "crypto", body: `crypto.randomUUID();`, want: "cannot use crypto"},
		{name: "the clock through an instance", body: `new (new Date(0).constructor)();`, want: "cannot read the clock (new Date())"},
		{name: "the clock through the prototype", body: `(Date.prototype.constructor as DateConstructor).now();`, want: "cannot read the clock (Date.now())"},
		{name: "the clock as a function", body: `(Date as unknown as () => string)();`, want: "cannot read the clock (Date())"},
		{name: "the clock through Performance", body: `Object.getPrototypeOf(performance).now.call(performance);`, want: "cannot read the clock (performance)"},
		{name: "Atomics.waitAsync", body: `Atomics.waitAsync(new Int32Array(new SharedArrayBuffer(4)), 0, 0, 1);`, want: "cannot wait for time to pass (Atomics)"},
		{name: "timers", body: `await new Promise((done) => setTimeout(done, 1));`, want: "cannot wait for time to pass (setTimeout)"},
		{name: "garbage collection", body: `new WeakRef({});`, want: "cannot depend on when memory is collected (WeakRef)"},
		{name: "process.env", leak: `(globalThis as any).process.env.HOME`, want: "cannot read the environment or the machine"},
		{name: "process.platform", leak: `(globalThis as any).process.platform`, want: "cannot read the environment or the machine"},
		{name: "process.pid", leak: `(globalThis as any).process.pid`, want: "cannot read the environment or the machine"},
		{name: "navigator", leak: `(globalThis as any).navigator.hardwareConcurrency`, want: "cannot read the environment or the machine"},
		{name: "the network", body: `await fetch("https://example.com");`, want: "cannot use the network"},
		{name: "node:os", body: `import os from "node:os";`, want: "may import only files inside the repo, not node:os"},
		{name: "node:child_process", body: `import cp from "node:child_process";`, want: "not node:child_process"},
		{name: "node:fs", body: `import fs from "node:fs";`, want: "not node:fs"},
		{name: "require", body: `import "./base/plain.ts";`, want: "require is not defined", extra: []string{"base/plain.ts", "require(\"fs\").writeFileSync(\"x\", \"\");\n"}},
		{name: "a file outside the repo", body: `import "../outside.ts";`, want: "may import only .ts, .js and .json files inside the repo"},
		{name: "a package", body: `import "left-pad";`, want: "not left-pad"},
		{name: "node_modules", body: `import "./node_modules/x/index.js";`, want: "may import only .ts, .js and .json files inside the repo", extra: []string{"node_modules/x/index.js", "export {};\n"}},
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
		{name: "an enum", body: `enum Shell { Zsh }`, want: "supports only TypeScript that is types alone"},
		{name: "a path of this machine", leak: `import.meta.dirname`, want: "a path of this machine"},
		{name: "a stack trace", leak: `new Error().stack`, want: "a path of this machine"},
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

// What the loader cannot refuse it pins, so the lock file holds the same value on every machine.
func TestBuildPinsTheLocaleAndTheTimeZone(t *testing.T) {
	for _, c := range []struct{ name, leak, want string }{
		{"the time zone", `Intl.DateTimeFormat().resolvedOptions().timeZone`, "UTC"},
		{"the locale", `Intl.DateTimeFormat().resolvedOptions().locale`, "en-US"},
		{"the time zone through the prototype", `new (Intl.DateTimeFormat.prototype.constructor as typeof Intl.DateTimeFormat)().resolvedOptions().timeZone`, "UTC"},
		{"a local date", `new Date(0).toLocaleString()`, "1/1/1970, 12:00:00 AM"},
		{"local hours", `new Date(0).getHours()`, "0"},
		{"a number", `(1234.5).toLocaleString()`, "1,234.5"},
		{"an empty list of locales", `new Intl.NumberFormat([]).resolvedOptions().locale`, "en-US"},
		{"a list of locales Node does not have", `new Intl.NumberFormat(["zz"]).resolvedOptions().locale`, "en-US"},
		{"a locale rig.ts names", `new Intl.NumberFormat("fr-FR").resolvedOptions().locale`, "fr-FR"},
		{"a comparison", `"a".localeCompare("B")`, "-1"},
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

// The permission flags hold on their own, for whatever the loader does not catch.
func TestNodeDeniesWhatTheFlagsDoNotAllow(t *testing.T) {
	needNode(t)
	parent := t.TempDir()
	repo := filepath.Join(parent, "repo")
	write(t, repo, "in.txt", "in")
	write(t, parent, "out.txt", "out")
	script := `
import fs from "node:fs"; import cp from "node:child_process"; import net from "node:net"; import { Worker } from "node:worker_threads";
const tries = {
  "read inside": () => fs.readFileSync(process.argv[2] + "/in.txt"),
  "read outside": () => fs.readFileSync(process.argv[2] + "/../out.txt"),
  write: () => fs.writeFileSync(process.argv[2] + "/new.txt", ""),
  spawn: () => cp.execFileSync("git", ["--version"]),
  worker: () => new Worker("1", { eval: true }),
  connect: () => new Promise((done, fail) => net.connect(1, "127.0.0.1").on("error", fail).on("connect", done)),
};
for (const [name, run] of Object.entries(tries)) {
  try { await run(); console.log(name, "allowed"); } catch (e) { console.log(name, e.code); }
}`
	home, _ := os.UserHomeDir()
	args := append([]string{"exec", config.DefaultRuntime, "--", "node"}, rigts.Flags(repo)...)
	cmd := exec.Command("mise", append(args, repo)...)
	cmd.Dir = home
	cmd.Stdin = strings.NewReader(script)
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	want := "read inside allowed\nread outside ERR_ACCESS_DENIED\nwrite ERR_ACCESS_DENIED\nspawn ERR_ACCESS_DENIED\nworker ERR_ACCESS_DENIED\nconnect ERR_ACCESS_DENIED\n"
	if got := strings.ReplaceAll(string(out), "\r\n", "\n"); got != want {
		t.Errorf("node printed:\n%s\nwant:\n%s", got, want)
	}
}

// Two builds of the same files give the same bytes, here and, through CI, on the other OSes.
func TestBuildGivesTheSameBytesForTheSameFiles(t *testing.T) {
	needNode(t)
	example := filepath.Join("..", "..", "examples", "config-repo-ts")
	home, _ := os.UserHomeDir()
	built, err := rigts.Runtime{Home: home, Getenv: os.Getenv, Stderr: os.Stderr}.Evaluate(context.Background(), example)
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
