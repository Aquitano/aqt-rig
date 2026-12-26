import { execFileSync } from "node:child_process";
import { copyFileSync, mkdirSync, readFileSync } from "node:fs";
import { join, resolve } from "node:path";
import { createHash } from "node:crypto";
import { runners } from "./release-targets.ts";

export function native(target: string) {
  const host = execFileSync("rustc", ["--print", "host-tuple"], { encoding: "utf8" }).trim();
  const runner = runners.find(r => r.target === host.replace(/-linux-gnu$/, "-linux-musl"));
  if (!runner || runner.target !== target) throw Error(`cannot package ${target} on ${host}`);
  return runner;
}

export function build(program: "aqt-rig" | "argus-worker", env: NodeJS.ProcessEnv, target: string) {
  if (target.endsWith("-windows-msvc")) {
    const key = "CARGO_TARGET_" + target.toUpperCase().replaceAll("-", "_") + "_RUSTFLAGS";
    env = { ...env, [key]: "-C target-feature=+crt-static" };
  }
  execFileSync("cargo", ["build", "--release", "--locked", "--target", target, "-p", program], { env, stdio: "inherit" });
  const binary = resolve(env.CARGO_TARGET_DIR ?? "target", target, "release", program + (process.platform === "win32" ? ".exe" : ""));
  if (target.endsWith("-windows-msvc") && /(?:vcruntime|msvcp)14[0-9][a-z0-9_]*\.dll/i.test(readFileSync(binary, "latin1"))) {
    throw Error(program + " requires the Visual C++ redistributable");
  }
  return binary;
}

export function pins(dir: string, tag: string) {
  const repository = process.env.GITHUB_REPOSITORY ?? "Aquitano/aqt-rig";
  const lines = runners.map(({ key, worker }) => {
    const sha = createHash("sha256").update(readFileSync(join(dir, worker))).digest("hex");
    return `  ${key}: { url: "https://github.com/${repository}/releases/download/${tag}/${worker}", sha256: "${sha}" },`;
  });
  return ["export const release = {", ...lines, "} as const;", ""].join("\n");
}

export function buildWorker(dir: string, target: string, tag: string) {
  const { worker } = native(target);
  const version = tag.replace(/^(argus-)?v/, "");
  const binary = build("argus-worker", { ...process.env, ARGUS_WORKER_VERSION: version }, target);
  mkdirSync(dir, { recursive: true });
  const published = join(dir, worker);
  copyFileSync(binary, published);
  if (execFileSync(published, ["--version"], { encoding: "utf8" }).trim() !== `argus-worker ${version}`) {
    throw Error("worker version does not match the release");
  }
}

if (import.meta.main) {
  const [dir, target, tag] = process.argv.slice(2);
  if (target === "pins") process.stdout.write(pins(dir, tag));
  else buildWorker(dir, target, tag);
}
