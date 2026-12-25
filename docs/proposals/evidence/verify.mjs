import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";
import { createHash } from "node:crypto";
import { copyFileSync, existsSync, mkdirSync, mkdtempSync, readFileSync, rmSync, symlinkSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join, resolve } from "node:path";
import { pathToFileURL } from "node:url";
import { parseArgs } from "node:util";
import { comparePrograms } from "./programs.mjs";

const { values } = parseArgs({ options: {
  rust: { type: "boolean" }, effect: { type: "boolean" }, bench: { type: "boolean" }, keep: { type: "boolean" },
} });
const here = import.meta.dirname;
const root = resolve(here, "../../..");
const temp = mkdtempSync(join(tmpdir(), "rig-design-"));
const read = path => JSON.parse(readFileSync(path, "utf8"));
const save = (name, data) => writeFileSync(join(temp, name), JSON.stringify(data));
const copy = (from, to) => copyFileSync(from, join(temp, to));
const env = { ...process.env, RIG_PROBE: temp, TZ: "UTC" };
const run = (binary, args, cwd = root) => execFileSync(binary, args, { cwd, env, stdio: "inherit" });

// On Windows the command tsc is a script that only a shell can start, so Node runs the package's own file.
function compiler() {
  const installed = execFileSync("mise", ["where", "npm:typescript"], { cwd: root, encoding: "utf8" }).trim();
  const entries = ["node_modules", "lib/node_modules"].map(folder => join(installed, folder, "typescript/bin/tsc"));
  const entry = entries.find(existsSync);
  assert.ok(entry, "no TypeScript in " + installed);
  return entry;
}

function baseline() {
  const expected = read(join(here, "baseline.json"));
  const raw = readFileSync(join(temp, "cases.jsonl"));
  const counts = {};
  for (const line of raw.toString().trimEnd().split("\n")) {
    const { Mode: mode } = JSON.parse(line).Input;
    counts[mode] = (counts[mode] ?? 0) + 1;
  }
  assert.deepEqual(counts, expected.cases);
  assert.equal(createHash("sha256").update(raw).digest("hex"), expected.sha256, "The Go decisions or stages changed");
  console.log("Matched engine baseline at", expected.revision);
}

async function typeChecks() {
  const files = ["authoring.ts"];
  copy(join(here, "testdata/authoring.ts"), "authoring.ts");
  if (values.effect) {
    const effect = resolve(process.env.RIG_PROBE_EFFECT ?? join(root, "hub/node_modules/effect"));
    assert.equal(read(join(effect, "package.json")).version, read(join(root, "hub/package.json")).dependencies.effect);
    mkdirSync(join(temp, "node_modules"));
    symlinkSync(effect, join(temp, "node_modules/effect"), "junction");
    for (const name of ["jobs.ts", "core.ts"]) copy(join(root, "hub/src/contract", name), name);
    copy(join(here, "testdata/completion.ts"), "completion.ts");
    files.push("completion.ts");
  }
  save("tsconfig.json", {
    compilerOptions: {
      target: "es2024", module: "esnext", moduleResolution: "bundler", strict: true, types: [],
      skipLibCheck: true, allowImportingTsExtensions: true, noEmit: true,
      paths: { "aqt-rig": ["./.rig/aqt-rig.ts"] },
    }, files,
  });
  run(process.execPath, [compiler(), "--project", join(temp, "tsconfig.json")]);
  console.log("TypeScript positive and negative checks passed");
  if (!values.effect) return;
  const { existing, candidate } = await import(pathToFileURL(join(temp, "completion.ts")));
  const rows = read(join(temp, "completions.json"));
  assert.equal(rows.length, 12);
  for (const row of rows) {
    const expected = (row.state === "succeeded") === (row.exitCode === 0) ? "Success" : "Failure";
    assert.equal(existing(row)._tag, expected);
    assert.equal(candidate(row)._tag, expected);
  }
  console.log("Both Effect decoders matched all", rows.length, "Go completions");
}

try {
  const packages = ["engine", "rigts", "cli", "sync"];
  const Replace = {};
  for (const name of [...packages, "worker", "doc"]) {
    Replace[join(root, "internal", name, "design_probe_test.go")] = join(here, "testdata", name + "_test.go");
  }
  save("overlay.json", { Replace });
  const test = ["test", "-count=1", "-overlay=" + join(temp, "overlay.json")];
  const pattern = "^TestRigDesign|^Test_s(65|66|67|68|69|70|71|74|80|81)_|^TestBuildPinsTheLocaleAndTheTimeZone$";
  const probe = names => execFileSync("go", [...test, "-v", "-run", pattern, ...names.map(p => "./internal/" + p)], {
    cwd: root, env, encoding: "utf8", stdio: ["ignore", "pipe", "inherit"],
  });
  const logs = probe(packages) + probe(["worker"]);
  console.log(logs.split("\n").filter(line => /design_probe_test.go|^--- (PASS|SKIP)/.test(line)).join("\n"));
  assert.doesNotMatch(logs, /^--- SKIP:/m, "a required probe was skipped");
  for (const probe of ["Decisions", "Recovery", "Programs", "WorkerPolicy", "Offers", "Completions", "Admission", "Generation", "SignedBoundary"]) {
    assert.ok(logs.includes("--- PASS: TestRigDesign" + probe + " "), "missing probe " + probe);
  }
  baseline();
  await typeChecks();
  if (values.rust) {
    const dir = join(here, "rust");
    env.CARGO_TARGET_DIR ??= join(temp, "target");
    run("cargo", ["test", "--locked"], dir);
    run("cargo", ["run", "--locked", "--", temp], dir);
    comparePrograms(temp);
    run("go", [...test, "-v", "-run", "^Test(RigDesignRustDocuments|Golden)$", "./internal/doc"]);
  }
  if (values.bench) {
    run("go", [...test, "-run", "^$", "-bench", "^BenchmarkRigDesignAdmission$", "-benchmem", "-benchtime=300ms", "-count=5", "./internal/worker"]);
  }
} catch (error) {
  if (error.stdout) console.error(error.stdout);
  throw error;
} finally {
  if (values.keep) console.log("Kept probe files at", temp);
  else rmSync(temp, { recursive: true, force: true });
}
