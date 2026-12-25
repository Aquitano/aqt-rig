// Runs the Rust tests that a change affects: those of each changed crate and of every crate that depends on it.
//
//   node scripts/test-rust.ts                    what differs from origin/main, committed or not
//   node scripts/test-rust.ts --since HEAD^1     what differs from another commit
//   node scripts/test-rust.ts --all              everything
//   node scripts/test-rust.ts --job cli          of these, only the crates of one CI job
//   node scripts/test-rust.ts --list             prints the CI jobs the change needs, as JSON
import { spawnSync } from "node:child_process";
import { parseArgs } from "node:util";

import { changedFiles, run } from "./changed.ts";

// The jobs CI splits the crates into. The job "rest" takes every crate that no other one names.
const JOBS: Record<string, string[]> = {
  cli: ["aqt-rig"],
  apply: ["rig-apply", "rig-sync"],
  rest: [],
};

// No Rust test reads these. A change to any other file outside crates/ affects everything, since the tests
// run the Go code and read files from all over the repo.
const READ_BY_NO_TEST = [/^docs\/.*\.md$/, /^[^/]+\.md$/, /^hub\/(src|test)\//, /^scripts\/test-go\.ts$/];

const { values: options } = parseArgs({
  options: {
    since: { type: "string", default: "origin/main" },
    all: { type: "boolean", default: false },
    job: { type: "string" },
    list: { type: "boolean", default: false },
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

function cratesOf(job: string): string[] {
  const own = JOBS[job];
  if (own === undefined) throw new Error(`there is no job ${job}`);
  const named = Object.values(JOBS).flat();
  return [...crates].filter((name) => (own.length > 0 ? own.includes(name) : !named.includes(name)));
}

const crates = affected(readPackages());
if (options.list) {
  const jobs = Object.keys(JOBS).filter((job) => cratesOf(job).length > 0);
  console.log(JSON.stringify(jobs.length > 0 ? ["lint", ...jobs] : []));
} else {
  const chosen = options.job === undefined ? [...crates] : cratesOf(options.job);
  if (chosen.length === 0) {
    console.log("The change affects no Rust test.");
  } else {
    const args = ["test", "--locked", "--no-fail-fast", ...chosen.flatMap((name) => ["-p", name])];
    console.log(`cargo ${args.join(" ")}`);
    process.exitCode = spawnSync("cargo", args, { stdio: "inherit" }).status ?? 1;
  }
}
