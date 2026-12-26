// Builds the Rust aqt-rig for Linux as a release needs it: one file that runs on every distribution,
// with the functions that every command runs next to each other.
//
//   sudo apt-get install musl-tools valgrind
//   rustup target add x86_64-unknown-linux-musl
//   node scripts/build-rust-linux.ts dist/aqt-rig
//
// The system maps a program in blocks of 64 KiB. Without the order, the few functions that a command
// needs lie in nearly every block, and `aqt-rig plan` holds twice the memory. So this builds twice: it
// runs the first program under valgrind to see which functions run, and links those of the second together.
import { execFileSync } from "node:child_process";
import { copyFileSync, mkdirSync, mkdtempSync, readFileSync, rmSync, statSync, writeFileSync } from "node:fs";
import { arch, tmpdir } from "node:os";
import { dirname, join, resolve } from "node:path";

const RIG = `import { profile, rig } from "aqt-rig";
export default rig({
  profiles: {
    main: profile("linux", (m) => {
      m.text("~/.text", "hello\\n");
      m.json("~/.json", { version: 1, nested: { on: true, list: [1, 2, 3] } });
      m.toml("~/.toml", { version: 1, nested: { on: true } });
      m.link("~/.link", "linked");
      m.skills("~/.agent/skills", "skills");
    }),
  },
  default: { linux: "main" },
});
`;

// Each runs as it is after a change and as it is when nothing is left to do.
const COMMANDS = [["apply"], ["apply"], ["plan", "main"], ["status"], ["status", "--json"], ["diff"], ["sync", "--dry-run"], ["sync"], ["validate"]];

const out = process.argv[2];
if (!out) {
  console.error("usage: node scripts/build-rust-linux.ts <file to write>");
  process.exit(2);
}
const target = `${arch() === "arm64" ? "aarch64" : "x86_64"}-unknown-linux-musl`;
const targetDir = resolve("target");
const built = join(targetDir, target, "release", "aqt-rig");
const scratch = mkdtempSync(join(tmpdir(), "aqt-rig-build-"));
try {
  build([]);
  const traced = join(scratch, "traced");
  copyFileSync(built, traced);
  const order = join(scratch, "order.txt");
  const functions = functionsRun(traced);
  if (functions.size < 1000) throw new Error(`valgrind saw only ${functions.size} functions run`);
  writeFileSync(order, [...functions].join("\n"));
  const linkers = join(run("rustc", ["--print", "sysroot"]).trim(), "lib/rustlib", run("rustc", ["--print", "host-tuple"]).trim(), "bin/gcc-ld");
  const linker = ["-fuse-ld=lld", `-B${linkers}`, `-Wl,--symbol-ordering-file=${order}`, "-Wl,--no-warn-symbol-ordering", "-Wl,--strip-all"];
  build(linker.flatMap((argument) => ["-C", `link-arg=${argument}`]));
  mkdirSync(dirname(resolve(out)), { recursive: true });
  copyFileSync(built, out);
  console.log(`${out}: ${(statSync(out).size / 1e6).toFixed(1)} MB, ${functions.size} functions in order`);
} finally {
  rmSync(scratch, { recursive: true, force: true });
}

function run(program: string, args: Array<string>, env: NodeJS.ProcessEnv = process.env): string {
  return execFileSync(program, args, { encoding: "utf8", env, stdio: ["ignore", "pipe", "inherit"], maxBuffer: 1 << 30 });
}

// The names of the functions are in the program only while nothing strips it.
function build(linker: Array<string>): void {
  const options = ["--release", "--locked", "--target", target, "--target-dir", targetDir, "-p", "aqt-rig", "--bin", "aqt-rig", "--config", "profile.release.strip=false"];
  run("cargo", ["rustc", ...options, "--", ...linker]);
}

// In the order of the traces, so what only a later command runs comes last.
function functionsRun(program: string): Set<string> {
  const [repo, home] = [join(scratch, "repo"), join(scratch, "home")];
  for (const folder of [home, join(repo, "skills/own")]) mkdirSync(folder, { recursive: true });
  writeFileSync(join(repo, "rig.yaml"), "");
  writeFileSync(join(repo, "rig.ts"), RIG);
  writeFileSync(join(repo, "linked"), "");
  writeFileSync(join(repo, "skills/own/SKILL.md"), "---\nname: own\ndescription: A skill.\n---\n");
  mkdirSync(join(home, ".config/aqt-rig"), { recursive: true });
  mkdirSync(join(home, ".agent"));
  writeFileSync(join(home, ".config/aqt-rig/machine.yaml"), `repo: ${repo}\nprofile: main\n`);
  // A hook or a rebase sets variables that would point git at the repository it runs in.
  const inherited = Object.entries(process.env).filter(([name]) => !name.startsWith("GIT_"));
  const env: NodeJS.ProcessEnv = { ...Object.fromEntries(inherited), HOME: home, GIT_CONFIG_GLOBAL: "/dev/null" };
  const git = (...args: Array<string>) => run("git", ["-C", repo, "-c", "user.name=build", "-c", "user.email=build@example.org", ...args], env);
  git("init", "-q", "-b", "main");
  git("add", "-A");
  git("commit", "-q", "-m", "base");

  const found = new Set<string>();
  COMMANDS.forEach((command, at) => {
    const trace = join(scratch, `trace-${at}`);
    const valgrind = ["--tool=callgrind", "--demangle=no", `--callgrind-out-file=${trace}`];
    run("valgrind", ["-q", ...valgrind, program, "--home", home, "--repo", repo, ...command], env);
    readTrace(readFileSync(trace, "utf8"), program, found);
  });
  return found;
}

// A trace names each file and function once, as in `fn=(12) name`, and later only by its number.
function readTrace(trace: string, program: string, found: Set<string>): void {
  const [objects, functions] = [new Map<string, string>(), new Map<string, string>()];
  let isOurs = false;
  for (const [, key, number, name] of trace.matchAll(/^(c?ob|c?fn)=\((\d+)\)(?: (.*))?$/gm)) {
    const names = key.endsWith("ob") ? objects : functions;
    if (name) names.set(number, name);
    if (key === "ob") isOurs = objects.get(number) === program;
    // A call inside itself is counted apart, as in `name'2`.
    if (key === "fn" && isOurs) found.add(functions.get(number)?.replace(/'\d+$/, "") ?? "");
  }
}
