// Builds the Rust binaries that are attached to a release and proves that they
// carry the same release identity that the release workflow is publishing.
//
//   mise exec -- node scripts/build-rust-release.ts dist/rust x86_64-unknown-linux-gnu
//
// The target is explicit so a release job cannot accidentally publish a binary
// for the runner's host while naming it as another platform.
import { execFileSync, spawnSync } from "node:child_process";
import { chmodSync, copyFileSync, mkdirSync, mkdtempSync, readdirSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { join, resolve } from "node:path";
import { tmpdir } from "node:os";
import { checkManagedWorker } from "./check-rust-release-worker.ts";

const [destination, target, pinsFile] = process.argv.slice(2);
if (!destination || !target) {
  console.error("usage: node scripts/build-rust-release.ts <directory> <rust target> [argus-release.ts]");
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
const targetDir = process.env.CARGO_TARGET_DIR ?? join(root, "target");
const rustcInfo = execFileSync("rustc", ["-vV"], { encoding: "utf8" });
const host = rustcInfo.match(/^host:\s*(\S+)$/m)?.[1];
if (!host) throw new Error("rustc -vV did not report a host target");
if (host !== target) {
  throw new Error(`release target ${target} does not match the native rustc host ${host}`);
}
const extension = target.includes("windows") ? ".exe" : "";
// Local smoke builds use private pins so parallel tests and later dev builds see the normal module.
function workerPins() {
  if (pinsFile) return readFileSync(pinsFile, "utf8");
  const scratch = mkdtempSync(join(tmpdir(), "aqt-rig-pins-"));
  try {
    execFileSync("bash", ["scripts/argus-release.sh", `v${release}`, scratch, "--no-embed"], { cwd: root, stdio: "inherit" });
    return readFileSync(join(scratch, "argus-release.ts"), "utf8");
  } finally {
    rmSync(scratch, { recursive: true, force: true });
  }
}
const env = {
  ...process.env,
  AQT_RIG_VERSION: release,
  AQT_RIG_COMMIT: commit,
  AQT_RIG_DATE: date,
  ARGUS_WORKER_VERSION: release,
  AQT_RIG_ARGUS_PINS: workerPins(),
};

const run = (program: string, args: string[], extraEnv = env): string =>
  execFileSync(program, args, { cwd: root, env: extraEnv, encoding: "utf8", stdio: ["ignore", "pipe", "inherit"] });

run("cargo", ["build", "--release", "--locked", "--target", target, "-p", "aqt-rig", "-p", "argus-worker"]);

const built = join(targetDir, target, "release");
const output = resolve(destination);
mkdirSync(output, { recursive: true });

const names = [`aqt-rig${extension}`, `argus-worker${extension}`];
for (const name of names) {
  const source = join(built, name);
  const destinationPath = join(output, name);
  // Only remove files this script owns. A caller may use an existing output
  // directory that contains release notes or other assets.
  rmSync(destinationPath, { force: true });
  copyFileSync(source, destinationPath);
  if (!extension) chmodSync(destinationPath, 0o755);
}

const rig = join(output, names[0]);
const worker = join(output, names[1]);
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
  const workers = ["linux_amd64", "linux_arm64", "mac_amd64", "mac_arm64", "windows_amd64", "windows_arm64"];
  for (const worker of workers) {
    const executable = worker.startsWith("windows_") ? ".exe" : "";
    const expected = `/releases/download/v${release}/argus-worker-${worker}${executable}`;
    if (!embedded.includes(expected)) throw new Error(`embedded Argus pins are missing ${worker}`);
  }
  if (embedded.includes('export const release = "path"')) {
    throw new Error("embedded Argus release unexpectedly uses the development path fallback");
  }
  if (process.platform === "linux") checkManagedWorker(rig, worker, repo, home);
} finally {
  rmSync(smoke, { recursive: true, force: true });
}

console.log(`Built Rust release ${release} for ${target}`);
for (const name of readdirSync(output).sort()) console.log(join(output, name));
