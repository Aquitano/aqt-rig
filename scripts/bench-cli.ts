// Compare release executables on Linux with Git and a C compiler.
// mise exec -- node scripts/bench-cli.ts previous=/path/to/old current=/path/to/new
import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";
import { copyFileSync, mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join, resolve } from "node:path";
import { parseArgs } from "node:util";

// Keep the measuring process small. A fork inherits its parent's resident memory.
const timer = String.raw`
#define _GNU_SOURCE
#include <sys/wait.h>
#include <time.h>
#include <stdio.h>
#include <stdlib.h>
#include <unistd.h>
#include <fcntl.h>
#include <sys/resource.h>

int main(int argc, char **argv) {
    if (argc < 2) return 2;
    int fd = open("output", O_WRONLY | O_CREAT | O_TRUNC, 0600);
    if (fd < 0) return 3;
    struct timespec begin, end;
    struct rusage usage;
    int status;
    clock_gettime(CLOCK_MONOTONIC, &begin);
    pid_t pid = fork();
    if (pid == 0) {
        if (dup2(fd, STDOUT_FILENO) < 0 || dup2(fd, STDERR_FILENO) < 0) _exit(126);
        close(fd);
        execv(argv[1], argv + 1);
        _exit(127);
    }
    if (pid < 0 || wait4(pid, &status, 0, &usage) < 0) return 4;
    clock_gettime(CLOCK_MONOTONIC, &end);
    double wall = (end.tv_sec - begin.tv_sec) * 1e3 + (end.tv_nsec - begin.tv_nsec) / 1e6;
    double cpu = (usage.ru_utime.tv_sec + usage.ru_stime.tv_sec) * 1e3
               + (usage.ru_utime.tv_usec + usage.ru_stime.tv_usec) / 1e3;
    printf("%.3f %.3f %.3f\n", wall, usage.ru_maxrss / 1024., cpu);
    return WIFEXITED(status) ? WEXITSTATUS(status) : 125;
}
`;

const workloads = {
  plan: ["plan", "main"], apply: ["apply"], changed: ["apply"], "500 keys": ["apply"],
  status: ["status", "--json"], diff: ["diff", "--json"],
  "sync dry": ["sync", "--dry-run", "--json"], sync: ["sync", "--json"],
};

function fixture(root: string, binary: string, job: string, measure: string) {
  const home = join(root, "home");
  const bin = join(home, ".local/bin");
  const repo = join(root, "repo");
  const program = join(root, "aqt-rig");
  mkdirSync(bin, { recursive: true });
  mkdirSync(repo);
  copyFileSync(binary, program);
  for (const name of ["mise", "brew", "winget", "systemctl", "loginctl", "at", "crontab"]) {
    writeFileSync(join(bin, name), "#!/bin/sh\nexit 3\n", { mode: 0o700 });
  }
  const env = {
    HOME: home, USERPROFILE: home, TMPDIR: root, LANG: "C.UTF-8", USER: "benchmark",
    PATH: bin + ":/usr/bin:/bin", GIT_CONFIG_GLOBAL: "/dev/null", GIT_CONFIG_NOSYSTEM: "1",
    GIT_CEILING_DIRECTORIES: root,
  };
  const settings = (value: number) => job === "500 keys"
    ? Object.fromEntries(Array.from({ length: 500 }, (_, k) => ["k" + k, k])) : { enabled: true, value };
  const declare = (v: number) => writeFileSync(join(repo, "rig.ts"), `
import { rig, profile } from "aqt-rig";
export default rig({ profiles: { main: profile("linux", m => {
  m.text("~/.text", "v${v}"); m.json("~/.data.json", ${JSON.stringify(settings(v))});
}) }, default: { linux: "main" } });`);
  writeFileSync(join(repo, "rig.yaml"), "upgrade:\n  managers: []\n");
  writeFileSync(join(repo, ".gitignore"), ".rig/\n");
  declare(0);
  if (job !== "changed") {
    const git = (...args: string[]) => execFileSync("git", args, { cwd: repo, env, timeout: 30000 });
    git("init", "-q", "-b", "main");
    git("add", "-A");
    git("-c", "user.name=Tester", "-c", "user.email=t@example.org", "commit", "-qm", "initial");
  }
  function run(args: string[], iteration: number) {
    const version = job === "changed" ? iteration : 0;
    if (version) declare(version);
    const result = execFileSync(measure, [program, "--repo", repo, "--home", home, ...args],
      { cwd: root, env, timeout: 30000, encoding: "utf8" });
    const output = readFileSync(join(root, "output"), "utf8");
    switch (args[0]) {
      case "apply":
        assert.equal(readFileSync(join(home, ".text"), "utf8"), "v" + version);
        assert.deepEqual(JSON.parse(readFileSync(join(home, ".data.json"), "utf8")), settings(version));
        break;
      case "plan": assert(output.includes("~/.text") && output.includes("~/.data.json")); break;
      case "status": assert("apply" in JSON.parse(output)); break;
      case "diff": assert(!JSON.parse(output).result.files?.length); break;
      case "sync": {
        const { sync, dry_run } = JSON.parse(output).result;
        assert.equal(sync.state, "ok");
        assert.equal(dry_run, args.includes("--dry-run"));
      }
    }
    return result.trim().split(" ").map(Number);
  }
  run(["apply"], 0);
  return run;
}

const { positionals, values } = parseArgs({ allowPositionals: true, options: {
  rounds: { type: "string", default: "30" }, scratch: { type: "string", default: tmpdir() }, json: { type: "string" },
} });
const rounds = Number(values.rounds);
assert(process.platform === "linux" && Number.isSafeInteger(rounds) && rounds > 0 && positionals.length);
const programs = new Map<string, string>();
for (const pair of positionals) {
  const eq = pair.indexOf("=");
  const name = pair.slice(0, eq);
  assert(eq > 0 && !programs.has(name), "expected a unique NAME=EXECUTABLE");
  programs.set(name, resolve(pair.slice(eq + 1)));
}
const root = mkdtempSync(join(resolve(values.scratch), "rig-compare-"));
try {
  const measure = join(root, "measure");
  execFileSync("cc", ["-x", "c", "-O2", "-o", measure, "-"], { input: timer });
  const results: Record<string, Record<string, number[][]>> = {};
  const warmups = Math.min(5, rounds);
  console.log("workload\tbinary\tp50 ms\tp95 ms\tpeak MiB\tCPU ms");
  for (const [job, args] of Object.entries(workloads)) {
    const runs = [...programs].map(([name, path]) => ({
      name, run: fixture(mkdtempSync(join(root, "case-")), path, job, measure), samples: [] as number[][],
    }));
    for (let i = 0; i < warmups + rounds; i++) {
      for (const { run, samples } of runs) {
        const sample = run(args, i + 1);
        if (i >= warmups) samples.push(sample);
      }
      runs.push(runs.shift()!);
    }
    results[job] = Object.fromEntries(runs.map(r => [r.name, r.samples]));
    for (const { name, samples } of runs) {
      const by = (field: number) => samples.map(row => row[field]).sort((a, b) => a - b);
      const median = (data: number[]) => (data[Math.floor((rounds-1)/2)] + data[Math.floor(rounds/2)]) / 2;
      const wall = by(0);
      const summary = [median(wall), wall[Math.ceil(rounds * 0.95) - 1], median(by(1)), median(by(2))];
      console.log([job, name, ...summary.map(n => n.toFixed(2))].join("\t"));
    }
  }
  if (values.json) writeFileSync(values.json, JSON.stringify(results), { flag: "wx" });
} finally {
  rmSync(root, { recursive: true, force: true });
}
