// Run an unchanged Go release against an unpublished Linux archive. Only this child trusts
// the temporary release endpoint. Its PATH contains a disposable mise and no scheduler.
import assert from "node:assert/strict";
import { execFile, execFileSync } from "node:child_process";
import { createHash } from "node:crypto";
import { copyFileSync, existsSync, mkdirSync, mkdtempSync, readFileSync, rmSync, symlinkSync, writeFileSync } from "node:fs";
import { createServer } from "node:http";
import { createServer as https } from "node:https";
import { tmpdir } from "node:os";
import { basename, join, resolve } from "node:path";
import { promisify } from "node:util";

const [previous, archive] = process.argv.slice(2).map(p => resolve(p));
const version = basename(archive).match(/^aqt-rig_(\d+\.\d+\.\d+)_linux_amd64\.tar\.gz$/)?.[1];
assert.ok(version);
const from = execFileSync(previous, ["--version"], {encoding:"utf8"}).split(" ")[2];
assert.notEqual(from, version);
const root = mkdtempSync(join(tmpdir(), "rig-handoff-"));
const path = (file: string) => join(root, file);
const proxy = createServer();
try {
  for (const dir of ["bin", "home", "repo", from]) mkdirSync(path(dir));
  mkdirSync(path("home/.local"));
  symlinkSync(path("bin"), path("home/.local/bin"));
  writeFileSync(path("bin/systemctl"), `#!/bin/sh
echo "$*" >> "$ROOT/systemctl"
case "$*" in
  *is-active*|*is-enabled*) [ -f "$ROOT/enabled" ] || exit 3 ;;
  *enable*|*restart*) echo yes > "$ROOT/enabled" ;;
  *daemon-reload*|*show*) ;;
  *) exit 2 ;;
esac
`, {mode:0o755});
  const old = path(from + "/aqt-rig");
  copyFileSync(previous, old);
  for (const tool of ["cat", "cp", "mkdir", "tar", "gzip", "git"]) {
    symlinkSync(execFileSync("which", [tool], {encoding:"utf8"}).trim(), path("bin/" + tool));
  }
  const install = (v: string) => ({version:v, install_path:path(v), installed:true, active:v === from});
  writeFileSync(path("before"), JSON.stringify([install(from)]));
  writeFileSync(path("after"), JSON.stringify([install(from), install(version)]));
  writeFileSync(path("bin/mise"), `#!/bin/sh
set -eu
cd "$ROOT"
echo "$*" >> calls
case "$*" in
  "ls --json github:Aquitano/aqt-rig") if [ -f "$NEXT/aqt-rig" ]; then cat after; else cat before; fi ;;
  "install github:Aquitano/aqt-rig@$NEXT")
    mkdir -p "$NEXT"
    if [ "$BAD" = yes ]; then cp "$OLD" "$NEXT/aqt-rig"; else tar -xzf "$ARCHIVE" -C "$NEXT"; fi ;;
  "use -g --pin github:Aquitano/aqt-rig@$NEXT") echo "$NEXT" > active ;;
  *) exit 2 ;;
esac
`, {mode:0o755});
  execFileSync("openssl", ["req","-x509","-newkey","rsa:2048","-nodes","-days","1","-subj","/CN=github.com",
    "-addext","subjectAltName=DNS:github.com","-keyout",path("key"),"-out",path("cert")], {stdio:"ignore"});
  const sum = createHash("sha256").update(readFileSync(archive)).digest("hex");
  let requests = 0;
  const endpoint = https({key:readFileSync(path("key")),cert:readFileSync(path("cert"))}, (req,res) => {
    if (req.url !== `/Aquitano/aqt-rig/releases/download/v${version}/checksums.txt`) {
      res.writeHead(404).end();
      return;
    }
    requests++;
    res.end(sum + "  " + basename(archive) + "\n");
  });
  proxy.on("connect", (req, socket) => {
    if (req.url !== "github.com:443") return socket.destroy();
    socket.write("HTTP/1.1 200 OK\r\n\r\n");
    endpoint.emit("connection", socket);
  });
  await new Promise<void>(done => proxy.listen(0, "127.0.0.1", done));
  const address = proxy.address();
  assert.ok(address && typeof address !== "string");
  const env = {
    HOME:path("home"), PATH:path("bin"), GIT_CONFIG_NOSYSTEM:"1", ROOT:root, NEXT:version, OLD:old, ARCHIVE:archive,
    HTTPS_PROXY:`http://127.0.0.1:${address.port}`, SSL_CERT_FILE:path("cert"), SSL_CERT_DIR:root,
  };
  const cwd = path("repo");
  const run = async (binary: string, args: string[], bad = false) => {
    const {stdout} = await promisify(execFile)(binary, ["--home",env.HOME,"--repo",cwd,"--json",...args],
      {cwd, env:{...env,BAD:bad?"yes":"no"},timeout:20_000});
    return JSON.parse(stdout);
  };
  writeFileSync(path("repo/rig.ts"), 'import {profile, rig} from "aqt-rig"; export default rig({ profiles:{ trial:profile("linux", m=>{m.text("~/.note","original")}) },default:{linux:"trial"} });');
  writeFileSync(path("repo/rig.yaml"), `rig: "${from}"\n`);
  await run(old, ["apply"]);
  const upgrade = ["self-upgrade", version];
  await assert.rejects(run(old, upgrade), { code: 3 });
  assert.equal(requests, 0);
  writeFileSync(path("repo/rig.yaml"), `rig: ">=${from}"\n`);
  assert.equal((await run(old, [...upgrade, "--dry-run"])).result.changed, false);
  assert.ok(!existsSync(path(version)));
  await assert.rejects(run(old, upgrade, true), (e: any) => e.code === 1 && e.stdout.includes("is release"));
  assert.ok(!existsSync(path("active")));
  rmSync(path(version), {recursive:true});
  const result = await run(old, upgrade);
  assert.deepEqual(result.result, { dry_run:false, from, to:version, changed:true });
  assert.equal(readFileSync(path("active"),"utf8").trim(), version);
  const next = path(version + "/aqt-rig");
  writeFileSync(path("home/.note"), "owner edit");
  await run(next, ["apply"]);
  assert.equal(readFileSync(path("home/.note"),"utf8"), "owner edit");
  if (version === "0.11.1") {
    assert.ok("apply" in await run(next, ["status"]));
  } else {
    assert.ok((await run(next, ["history"])).result.runs.length > 0);
  }
  assert.ok(requests >= 3);
  // Start again from the old installation. A committed minimum and explicit opt-in
  // must run the same sync under the new executable and move the existing job.
  rmSync(path(version), { recursive: true });
  rmSync(path("active"));
  const git = (...args: string[]) => execFileSync("git", args, {cwd, env});
  git("init", "-q", "-b", "main");
  writeFileSync(path("repo/.gitignore"), ".rig/\n");
  mkdirSync(path("home/.config/aqt-rig"), { recursive: true });
  writeFileSync(path("home/.config/aqt-rig/machine.yaml"), `repo: ${cwd}\nself_upgrade: on\n`);
  await run(old, ["timer", "on"]);
  const unit = () => readFileSync(path("home/.config/systemd/user/aqt-rig-sync.service"), "utf8");
  assert.ok(unit().includes(old));
  writeFileSync(path("repo/rig.yaml"), `rig: ">=${version}"\n`);
  writeFileSync(path("repo/rig.ts"), readFileSync(path("repo/rig.ts"),"utf8").replace('m.text(', 'm.text("~/.handoff","by the new binary");m.text('));
  git("add", "-A");
  git("-c", "user.name=Test", "-c", "user.email=t@example.org", "commit", "-qm", "raise minimum");
  await run(old, ["sync", "--scheduled", "--no-push"]);
  assert.ok(unit().includes(next), unit());
  assert.equal(readFileSync(path("active"),"utf8").trim(), version);
  assert.equal(readFileSync(path("home/.handoff"),"utf8"), "by the new binary");
  assert.equal(readFileSync(path("home/.note"),"utf8"), "owner edit");
  console.log(`Passed ${from} -> ${version}, including pin refusal, dry run, wrong executable, owner edit and scheduled timer handoff`);
} finally {
  proxy.close();
  rmSync(root, {recursive:true,force:true});
}
