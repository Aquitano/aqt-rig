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

// build writes a repo whose rig.ts runs body first, and builds it with Deno through mise. It
// needs mise and Deno, so it runs only with AQT_RIG_TEST_DENO=1.
func build(t *testing.T, body string) (string, string, error) {
	t.Helper()
	if os.Getenv("AQT_RIG_TEST_DENO") != "1" {
		t.Skip("set AQT_RIG_TEST_DENO=1 to run rig.ts with Deno through mise")
	}
	parent := t.TempDir()
	root := filepath.Join(parent, "repo")
	write(t, parent, "outside.ts", "export const outside = 1;\n")
	write(t, root, "rig.yaml", "config: ts\n")
	write(t, root, "base/rig.ts", "import { module } from \"../.rig/aqt-rig.ts\";\n\nexport const base = module(import.meta, { link: { \"~/.a\": \"a\" } });\n")
	write(t, root, "base/a", "")
	write(t, root, "rig.ts", "import { rig } from \"./.rig/aqt-rig.ts\";\nimport { base } from \"./base/rig.ts\";\n"+body+
		"\nexport default rig({ profiles: { lin: { os: \"linux\", use: [base] } }, default: { linux: \"lin\" } });\n")
	home, _ := os.UserHomeDir()
	var stderr bytes.Buffer
	rt := rigts.Runtime{Home: home, Getenv: os.Getenv, Stderr: &stderr}
	_, err := rt.Build(context.Background(), root)
	return root, stderr.String(), err
}

func TestBuildWritesALockFileThatLoads(t *testing.T) {
	root, printed, err := build(t, `console.log("hello from rig.ts");`)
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
	for _, c := range []struct{ name, body, want string }{
		{"the clock", `new Date();`, "cannot read the clock (new Date())"},
		{"Date.now", `Date.now();`, "cannot read the clock (Date.now())"},
		{"randomness", `Math.random();`, "cannot use Math.random()"},
		{"Deno.env", `Deno.env.get("HOME");`, "cannot read the environment"},
		{"process.env", `(globalThis as unknown as { process: { env: object } }).process.env;`, "cannot read the environment"},
		{"the network", `await fetch("https://example.com");`, "cannot use the network"},
		{"other programs", `new Deno.Command("git").outputSync();`, "cannot start other programs"},
		{"writing", `Deno.writeTextFileSync("x", "");`, "cannot read or write files"},
		{"reading another file", `Deno.readTextFileSync("base/a");`, "cannot read or write files"},
		{"a computed import", `const name = "a"; await import("./base/" + name + ".ts");`, "Requires read access"},
		{"a file outside the repo", `import "../outside.ts";`, "outside.ts is not a file in the repo"},
		{"an npm package", `import "npm:left-pad";`, "npm specifiers were requested"},
		{"a bare package", `import "left-pad";`, "Import \"left-pad\" not a dependency"},
		{"a URL", `import "https://example.com/x.ts";`, "Requires import access"},
		{"a type error", `const n: number = "one";`, "TS2322"},
	} {
		t.Run(c.name, func(t *testing.T) {
			root, _, err := build(t, c.body)
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("Build = %v, want an error with %q", err, c.want)
			}
			if _, statErr := os.Stat(filepath.Join(root, config.LockFile)); statErr == nil {
				t.Error("a refused rig.ts wrote rig.lock.yaml")
			}
		})
	}
}

// The example repo commits what aqt-rig build writes, so it needs no runtime to apply.
func TestTheExampleRepoHoldsWhatBuildWrites(t *testing.T) {
	example := filepath.Join("..", "..", "examples", "config-repo-ts")
	want, err := rigts.Helper(example)
	if err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(filepath.Join(example, filepath.FromSlash(rigts.HelperFile)))
	if err != nil {
		t.Fatal(err)
	}
	if strings.ReplaceAll(string(got), "\r\n", "\n") != want {
		t.Errorf("%s differs from what aqt-rig build writes; run aqt-rig --repo examples/config-repo-ts build", rigts.HelperFile)
	}
	status, err := config.CheckLock(example)
	if err != nil {
		t.Fatal(err)
	}
	if status.State != config.LockFresh {
		t.Errorf("%s is %s (%s); run aqt-rig --repo examples/config-repo-ts build", config.LockFile, status.State, status.Why)
	}
}

// testdata/mistakes holds a file of mistakes and what tsc says about each, so a change to the
// helpers that weakens an error shows in errors.txt.
func TestTypeScriptReportsEachMistake(t *testing.T) {
	if os.Getenv("AQT_RIG_TEST_TSC") != "1" {
		t.Skip("set AQT_RIG_TEST_TSC=1 to run tsc on testdata/mistakes")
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
