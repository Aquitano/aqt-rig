import { execFileSync, spawnSync } from "node:child_process";
import { chmodSync, copyFileSync, mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { join, resolve } from "node:path";
import { tmpdir } from "node:os";
import { checkManagedWorker } from "./check-rust-release-worker.ts";

import { build, buildWorker, native, pins } from './build-worker.ts';

const [destination, target, assets] = process.argv.slice(2);
if (!destination || !target || !assets) {
  console.error("usage: node scripts/build-rust-release.ts <directory> <rust target> <worker directory or --smoke>");
  process.exit(2);
}

const version = process.env.AQT_RIG_VERSION?.trim();
if (!version || !/^v?(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$/.test(version)) {
  throw new Error("AQT_RIG_VERSION must be a semantic release version");
}

const release = version.replace(/^v/, "");
const commit = process.env.AQT_RIG_COMMIT?.trim() || "unknown";
const date = process.env.AQT_RIG_DATE?.trim() || new Date().toISOString();
const root = resolve(import.meta.dirname, "..");
const { platform, extension, worker: asset } = native(target);
const output = resolve(destination);
mkdirSync(output, { recursive: true });
const local = assets === "--smoke";
const workers = local ? output : resolve(assets);
if (local) buildWorker(workers, target, "v" + release);
const worker = join(workers, asset);
if (!extension) chmodSync(worker, 0o755);
const modulePins = local ? 'export const release = "path";\n' : pins(workers, "v" + release);
if (!local && modulePins !== readFileSync(join(workers, "argus-release.ts"), "utf8")) {
  throw Error("worker pins do not match the release executables");
}
const env = {
  ...process.env,
  AQT_RIG_VERSION: release,
  AQT_RIG_COMMIT: commit,
  AQT_RIG_DATE: date,
  AQT_RIG_ARGUS_PINS: modulePins,
};
const rig = join(output, "aqt-rig" + extension);
copyFileSync(build("aqt-rig", env, target), rig);
const run = (program: string, args: string[], extraEnv: NodeJS.ProcessEnv = env) =>
  execFileSync(program, args, { cwd: root, env: extraEnv, encoding: "utf8", stdio: ["ignore", "pipe", "inherit"] });
const rigVersion = run(rig, ["--version"], { ...process.env, HOME: output }).trim().replace(/\r\n/g, "\n");
const workerVersion = run(worker, ["--version"], { ...process.env, HOME: output }).trim().replace(/\r\n/g, "\n");
const expectedRigVersion = `aqt-rig version ${release} (commit ${commit}, built ${date})`;
if (rigVersion !== expectedRigVersion) {
  throw new Error(`aqt-rig has the wrong version: ${rigVersion}`);
}
if (workerVersion !== `argus-worker ${release}`) {
  throw new Error(`argus-worker has the wrong version: ${workerVersion}`);
}

// The Rust CLI must embed the generated Argus pins, rather than silently
// falling back to the development "path" release. Copying the module through
// the real command exercises the same include_dir assets users receive.
const smoke = mkdtempSync(join(tmpdir(), "aqt-rig-rust-release-"));
try {
  const repo = join(smoke, "repo");
  const home = join(smoke, "home");
  mkdirSync(repo, { recursive: true });
  mkdirSync(home, { recursive: true });
  const options = {
    cwd: repo,
    env: { ...process.env, HOME: home, USERPROFILE: home, GIT_CONFIG_NOSYSTEM: "1" },
    encoding: "utf8" as const,
    timeout: 30_000,
  };
  // Development builds warn and continue. A release must refuse before reading rig.ts.
  const pin = release === "0.0.0" ? "0.0.1" : "0.0.0";
  writeFileSync(join(repo, "rig.yaml"), `rig: "${pin}"\n`);
  const refusal = spawnSync(rig, ["--repo", repo, "--home", home, "apply", "--dry-run", "--json"], options);
  if (refusal.error) throw refusal.error;
  if (refusal.status !== 3 || JSON.parse(refusal.stdout).error_code !== "rig-version") {
    throw new Error(`The Rust release did not refuse pin ${pin}: ${refusal.stdout}${refusal.stderr}`);
  }
  writeFileSync(join(repo, "rig.yaml"), "\n");
  execFileSync(rig, ["--repo", repo, "--home", home, "module", "add", "argus"], options);
  const embedded = readFileSync(join(repo, "lib", "argus", "release.ts"), "utf8");
  if (embedded !== env.AQT_RIG_ARGUS_PINS) throw new Error("the embedded Argus pins differ from the release assets");
  if (process.platform === "linux") checkManagedWorker(rig, worker, repo, home, !local);

  const archive = join(output, "aqt-rig_" + release + "_" + platform + (extension ? ".zip" : ".tar.gz"));
  const file = "aqt-rig" + extension;
  copyFileSync(join(root, "README.md"), join(output, "README.md"));
  rmSync(archive, { force: true });
  const pack = extension ? ["7z", "a", "-tzip", archive] : ["tar", "-czf", archive];
  execFileSync(pack[0], [...pack.slice(1), file, "README.md"], { cwd: output });
  const unpack = extension ? ["7z", "x", archive] : ["tar", "-xzf", archive];
  execFileSync(unpack[0], unpack.slice(1), { cwd: smoke });
  if (run(join(smoke, file), ["--version"]).trim() !== expectedRigVersion) throw Error("bad CLI archive");
  console.log(archive);
} finally {
  rmSync(smoke, { recursive: true, force: true });
}
