// Runs the Go tests that a change affects: those of each changed package and of every package that depends on it.
//
//   node scripts/test-go.ts                             what differs from origin/main, committed or not
//   node scripts/test-go.ts --since HEAD^1              what differs from another commit
//   node scripts/test-go.ts --all                       everything
//   node scripts/test-go.ts --only internal/sync        of these, only this package
//   node scripts/test-go.ts --except internal/sync      of these, all but this package
//   node scripts/test-go.ts -- -count=1                 passes the rest to go test
//
// Go's own test cache finds the same packages, and a local run still uses it. CI does not: to check a saved
// result, Go resolves every path a test touched, which takes Windows up to two minutes for internal/sync.
import { spawnSync } from "node:child_process";
import { posix } from "node:path";
import { parseArgs } from "node:util";

import { changedFiles, run } from "./changed.ts";

// These tests read the Go source of other packages, which the imports do not show.
const READS_SOURCE = ["internal/rigts", "skills"];

// No Go test reads these. A change to any other file that is not Go affects everything.
const READ_BY_NO_TEST = [/^docs\/.*\.md$/, /^[^/]+\.md$/, /^(crates|\.cargo)\//, /^(Cargo|clippy|rustfmt)\.(toml|lock)$/, /^scripts\/test-rust\.ts$/, /^hub\/(src|test|scripts|observer)\/(?!contract\/(status\.ts|report\.schema\.json)$)/, /^hub\/[^/]+\.md$/];

const { values: options, positionals: goFlags } = parseArgs({
  allowPositionals: true,
  options: {
    since: { type: "string", default: "origin/main" },
    all: { type: "boolean", default: false },
    only: { type: "string", multiple: true },
    except: { type: "string", multiple: true, default: [] },
  },
});

/** The folder of each package, and the folders of the repo's packages that its tests are built from. */
function readPackages(): Map<string, Set<string>> {
  const module = run("go", "list", "-m").trim();
  const packages = new Map<string, Set<string>>();
  for (const line of run("go", "list", "-f", "{{.ImportPath}}", "./...").split("\n").filter(Boolean)) {
    packages.set(folderOf(line, module), new Set([folderOf(line, module)]));
  }
  // The program of a package's tests is listed as the package with ".test" at the end.
  for (const line of run("go", "list", "-test", "-f", '{{.ImportPath}}{{range .Deps}}\t{{.}}{{end}}', "./...").split("\n")) {
    const [program = "", ...dependencies] = line.split("\t");
    const tested = program.endsWith(".test") ? packages.get(folderOf(program.slice(0, -".test".length), module)) : undefined;
    for (const dependency of dependencies) {
      const folder = folderOf(dependency.replace(/ \[.*/, ""), module);
      if (packages.has(folder)) tested?.add(folder);
    }
  }
  return packages;
}

function folderOf(importPath: string, module: string): string {
  return importPath === module ? "." : importPath.startsWith(`${module}/`) ? importPath.slice(module.length + 1) : importPath;
}

function affected(packages: Map<string, Set<string>>): string[] {
  const all = [...packages.keys()];
  if (options.all) return all;
  const changed = new Set<string>();
  const tested = new Set<string>();
  try {
    for (const file of changedFiles(options.since)) {
      if (READ_BY_NO_TEST.some((pattern) => pattern.test(file))) continue;
      const folder = posix.dirname(file);
      if (!file.endsWith(".go") || !packages.has(folder)) {
        console.error(`Every package is affected, because of ${file}.`);
        return all;
      }
      // No other package can import a test file.
      (file.endsWith("_test.go") ? tested : changed).add(folder);
    }
  } catch (error) {
    console.error(`Every package counts as affected, because the change is not known: ${error}`);
    return all;
  }
  if (changed.size > 0) READS_SOURCE.forEach((folder) => tested.add(folder));
  return all.filter((folder) => tested.has(folder) || [...(packages.get(folder) ?? [])].some((dependency) => changed.has(dependency)));
}

const chosen = affected(readPackages()).filter((folder) => (options.only?.includes(folder) ?? true) && !options.except.includes(folder));
if (chosen.length === 0) {
  console.log("The change affects none of these Go tests.");
} else {
  const args = ["test", ...goFlags, ...chosen.map((folder) => `./${folder}`)];
  console.log(`go ${args.join(" ")}`);
  process.exitCode = spawnSync("go", args, { stdio: "inherit" }).status ?? 1;
}
