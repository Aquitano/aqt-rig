// Exercise the two release executables together. Only the service manager is a test double.
import { createHash } from "node:crypto";
import assert from "node:assert/strict";
import { execFileSync, spawnSync } from "node:child_process";
import { copyFileSync, existsSync, mkdirSync, readFileSync, symlinkSync, writeFileSync } from "node:fs";
import { join } from "node:path";

export function checkManagedWorker(rig: string, worker: string, repo: string, home: string, pinned: boolean) {
  const bin = join(home, ".local/bin");
  const installed = join(home, ".local/share/argus/argus-worker");
  const config = join(home, ".config/argus/rig-worker.json");
  const legacy = join(home, ".config/argus/worker.json");
  const service = join(home, ".config/systemd/user/argus-worker.service");
  for (const dir of [bin, join(home, ".config/argus"), join(home, ".config/aqt-rig")]) mkdirSync(dir, { recursive: true });
  writeFileSync(legacy, "manual");
  writeFileSync(join(home, ".config/aqt-rig/report.token"), "fixture");
  const digest = createHash("sha256").update(readFileSync(worker)).digest("hex");
  const folder = pinned ? join(home, ".local/share/argus/workers", digest) : bin;
  mkdirSync(folder, { recursive: true });
  copyFileSync(worker, join(folder, "argus-worker"));
  for (const name of ["bash", "sh", "cmp", "git", "sha256sum"]) {
    const path = execFileSync("/bin/sh", ["-c", 'command -v "$1"', "sh", name], { encoding: "utf8" }).trim();
    symlinkSync(path, join(bin, name));
  }
  writeFileSync(join(bin, "systemctl"), `#!/bin/sh
case "$*" in
  *aqt-rig-sync.timer*) exit 3 ;;
  "--user daemon-reload"|"--user restart argus-worker") exit 0 ;;
  "--user enable "*argus-worker) echo on > "$HOME/mock-service" ;;
  "--user disable --now argus-worker") echo off > "$HOME/mock-service" ;;
  "--user is-active --quiet argus-worker"|"--user is-enabled --quiet argus-worker")
    read -r state < "$HOME/mock-service" && [ "$state" = on ] ;;
  *) exit 1 ;;
esac
`, { mode: 0o700 });
  function run(program: string, args: string[], expected = 0) {
    const result = spawnSync(program, args, {
      cwd: repo,
      env: { HOME: home, USER: "test", PATH: bin, GIT_CONFIG_NOSYSTEM: "1" },
      encoding: "utf8",
      timeout: 30_000,
      stdio: ["ignore", "pipe", "pipe"],
    });
    if (result.error) throw result.error;
    assert.equal(result.status, expected, `${args.join(" ")}\n${result.stdout}${result.stderr}`);
    return result.stdout;
  }
  const apply = ["--repo", repo, "apply"];
  const read = (file: string) => readFileSync(file, "utf8");
  const declare = (call: string) => writeFileSync(join(repo, "rig.ts"), `
import { profile, rig } from "aqt-rig";
import { argus } from "./lib/argus/index.ts";
export default rig({ profiles: { trial: profile("linux", (m) => { ${call} }) }, default: { linux: "trial" } });
`);
  run("git", ["init", "-q", "-b", "main"]);
  writeFileSync(join(repo, ".gitignore"), ".rig/\n");
  let firstRun: string | undefined;
  for (const names of [["build", "test"], ["test"], []]) {
    const jobs = Object.fromEntries(names.map(name => [name, { command: ["git", "--version"] }]));
    const projects = names.length ? { demo: { repo: "~/demo", jobs } } : {};
    declare(`argus(m, { url: "https://hub.example.org", managed: true, projects: ${JSON.stringify(projects)} });`);
    if (names.length === 2) {
      run("git", ["add", "-A"]);
      run("git", ["-c", "user.name=Rig", "-c", "user.email=rig@example.org", "commit", "-qm", "Allow both jobs"]);
    }
    run(rig, apply);
    assert.deepEqual(JSON.parse(read(config)).projects, projects);
    assert.match(read(service), /--managed run/);
    run(installed, ["--config", config, "--managed", "check"]);
    run(installed, ["--config", config, "--managed", "service", "status"]);
    run(installed, ["--config", config, "check"], 1);
    const activation = read(config + ".activation");
    run(rig, apply);
    assert.equal(read(config + ".activation"), activation, "unchanged apply rotated the activation");
    if (names.length === 2) {
      const recent = JSON.parse(run(rig, ["--repo", repo, "history", "--json"])).result.runs[0];
      assert.equal(recent.is_exact, true);
      firstRun = recent.id;
    } else if (names.length === 1) {
      // The checkout and the older run allow both jobs, but the live policy has withdrawn build.
      assert.ok(firstRun);
      run("git", ["restore", "rig.ts"]);
      const policy = read(config);
      for (const flags of [["--dry-run"], []]) {
        const args = ["--repo", repo, "rollback", firstRun, "--json", ...flags];
        const preview = JSON.parse(run(rig, args, 3)).result;
        assert.match(preview.obstacles.join("\n"), /Argus worker policy/);
        assert.equal(read(config), policy);
        assert.equal(read(config + ".activation"), activation);
        run(installed, ["--config", config, "--managed", "check"]);
      }
    }
  }
  const policy = read(config);
  writeFileSync(config, "outside edit");
  run(rig, apply, 1);
  assert.equal(read(config), "outside edit");
  writeFileSync(config, policy);
  run(installed, ["--config", config, "--managed", "check"], 1);
  run(rig, apply);
  run(installed, ["--config", config, "--managed", "check"]);
  declare("");
  run(rig, apply);
  assert.equal(existsSync(config), false);
  assert.equal(existsSync(service), false);
  assert.equal(read(join(home, "mock-service")).trim(), "off");
  assert.equal(read(legacy), "manual");
  console.log("Managed worker installation, revocation, rollback protection, conflict recovery and removal passed");
}
