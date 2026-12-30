// Runs the Rust tests that a change affects: those of each changed crate and of every crate that depends on it.
//
//   node scripts/test-rust.ts                    what differs from origin/main, committed or not
//   node scripts/test-rust.ts --since HEAD^1     what differs from another commit
//   node scripts/test-rust.ts --all              everything
import { spawnSync } from "node:child_process";
import { availableParallelism } from "node:os";
import { parseArgs } from "node:util";

import { changedFiles, run } from "./changed.ts";

// No Rust test reads these. A change to any other file outside crates/ affects everything, since the
// tests read files from all over the repo.
const READ_BY_NO_TEST = [/^docs\/.*\.md$/, /^[^/]+\.md$/, /^hub\/(src|test|observer)\//, /^\.github\//, /^scripts\//];

const { values: options } = parseArgs({
  options: {
    since: { type: "string", default: "origin/main" },
    all: { type: "boolean", default: false },
  },
});

interface Package {
  name: string;
  dependencies: { name: string; path?: string }[];
}

function readPackages(): Package[] {
  const metadata: { packages: Package[] } = JSON.parse(run("cargo", "metadata", "--no-deps", "--format-version", "1", "--locked"));
  return metadata.packages;
}

function affected(packages: Package[]): Set<string> {
  const names = new Set(packages.map(({ name }) => name));
  if (options.all) return names;
  const found = new Set<string>();
  try {
    for (const file of changedFiles(options.since)) {
      if (READ_BY_NO_TEST.some((pattern) => pattern.test(file))) continue;
      const crate = /^crates\/([^/]+)\//.exec(file)?.[1];
      if (crate === undefined || !names.has(crate)) {
        console.error(`Every crate is affected, because of ${file}.`);
        return names;
      }
      found.add(crate);
    }
  } catch (error) {
    console.error(`Every crate counts as affected, because the change is not known: ${error}`);
    return names;
  }
  for (let before = -1; before !== found.size; ) {
    before = found.size;
    for (const { name, dependencies } of packages) {
      if (dependencies.some((dependency) => dependency.path !== undefined && found.has(dependency.name))) found.add(name);
    }
  }
  return found;
}

const chosen = [...affected(readPackages())];
if (chosen.length === 0) {
  console.log("The change affects no Rust test.");
} else {
  // cargo test runs one test program after the other, also while a test only waits for a deadline. nextest
  // shares the cores between all of them, but runs no doctests. The suite profile counts four threads for a
  // core, so tests that mostly wait can share one.
  const packages = ["--locked", "--no-fail-fast", ...chosen.flatMap((name) => ["-p", name])];
  const runs = [["nextest", "run", "--profile", "suite", "--test-threads", String(4 * availableParallelism()), ...packages]];
  // The doctests only show what does not compile, which is the same on every system.
  if (process.platform === "linux") runs.push(["test", "--doc", ...packages]);
  for (const args of runs) {
    console.log(`cargo ${args.join(" ")}`);
    if (spawnSync("cargo", args, { stdio: "inherit" }).status !== 0) process.exitCode = 1;
  }
}
