import { strict as assert } from "node:assert";
import { execFileSync, spawn } from "node:child_process";
import { once } from "node:events";
import { existsSync } from "node:fs";
import { chmod, copyFile, mkdir, mkdtemp, readFile, rename, rm, writeFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { test } from "node:test";
import { setTimeout as sleep } from "node:timers/promises";
import { serve } from "@hono/node-server";
import { capture } from "../src/client/git.ts";
import { createApp } from "../src/server/http.ts";
import { openStore } from "../src/server/store.ts";

const binary = process.env.ARGUS_WORKER;

await test("the native worker reloads its offers and runs a patch in a disposable checkout without the checkout's Git hooks", { skip: !binary }, async (t) => {
  assert.ok(binary);
  const repo = await mkdtemp(join(tmpdir(), "argus-native-"));
  const store = openStore(":memory:");
  const app = createApp({ store, html: "" });
  const server = serve({ fetch: app.fetch, hostname: "127.0.0.1", port: 0 });
  t.after(async () => {
    server.close();
    store.db.close();
    await rm(repo, { recursive: true, force: true });
  });
  await once(server, "listening");
  const address = server.address();
  assert.ok(address && typeof address !== "string");
  const git = (...args: Array<string>) => execFileSync("git", args, { cwd: repo, encoding: "utf8" });
  git("init", "-q");
  const source = join(repo, "source.txt");
  await writeFile(source, "committed\n");
  git("add", "source.txt");
  git("-c", "user.name=sample", "-c", "user.email=sample@example.org", "commit", "-qm", "base");
  await writeFile(source, "sent as a patch\n");
  const changes = await capture(repo, []);
  await writeFile(source, "local edits\n");
  const hooks = join(repo, ".git", "custom-hooks");
  const hooked = join(repo, ".git", "hooked");
  await mkdir(hooks);
  await writeFile(join(hooks, "post-checkout"), `#!/bin/sh\n: > '${hooked.replaceAll("\\", "/")}'\n`, { mode: 0o755 });
  git("config", "core.hooksPath", hooks);

  const file = join(repo, "worker.json");
  const config = { url: `http://127.0.0.1:${address.port}`, reserveGiB: 0, onBattery: true, volume: join(repo, ".git"), tokenFile: "worker.token" };
  await writeFile(join(repo, config.tokenFile), store.issue("worker", "build"));
  store.approve("build", "demo", true);
  await writeFile(file, JSON.stringify(config));
  const child = spawn(binary, ["--config", file, "run"], { cwd: repo });
  const closed = once(child, "close");
  let errors = "";
  child.stderr.setEncoding("utf8").on("data", (chunk: string) => {
    errors += chunk;
  });
  try {
    const wait = { interval: 100, timeout: 20_000 };
    await t.waitFor(() => assert.ok(store.hosts()[0]?.info?.workerVersion), wait);
    assert.deepEqual(store.hosts()[0].info?.offers, []);
    const command = [process.execPath, "-e", "console.log(require('node:fs').readFileSync('source.txt','utf8'))"];
    const projects = { demo: { repo, jobs: { check: { command } } } };
    await writeFile(file, JSON.stringify({ ...config, projects }));
    await t.waitFor(() => assert.equal(store.hosts()[0].info?.offers[0]?.head, changes.commit), wait);
    const job = store.submit({ project: "demo", task: "check", ...changes });
    await t.waitFor(() => assert.notEqual(store.getJob(job.id).finished, null), wait);
    const result = store.getJob(job.id);
    assert.equal(result.state, "succeeded", result.error ?? result.log);
    assert.match(result.log, /sent as a patch/);
    assert.equal(await readFile(source, "utf8"), "local edits\n");
    assert.equal(git("worktree", "list", "--porcelain").match(/^worktree /gm)?.length, 1);
    assert.ok(!existsSync(hooked), "the job's clone ran the post-checkout hook");
    assert.equal(git("config", "core.hooksPath").trim(), hooks);
    git("checkout", "-q", "-b", "other");
    assert.ok(existsSync(hooked), "an ordinary checkout did not run the post-checkout hook");
  } finally {
    child.kill();
    await closed;
    if (errors) {
      t.diagnostic(errors);
    }
  }
});

await test("a native worker whose executable is replaced finishes its job, claims nothing new and exits", { skip: !binary || process.platform === "win32" }, async (t) => {
  assert.ok(binary);
  const repo = await mkdtemp(join(tmpdir(), "argus-upgrade-"));
  const store = openStore(":memory:");
  const app = createApp({ store, html: "" });
  const server = serve({ fetch: app.fetch, hostname: "127.0.0.1", port: 0 });
  t.after(async () => {
    server.close();
    store.db.close();
    await rm(repo, { recursive: true, force: true });
  });
  await once(server, "listening");
  const address = server.address();
  assert.ok(address && typeof address !== "string");
  const git = (...args: Array<string>) => execFileSync("git", args, { cwd: repo, encoding: "utf8" });
  git("init", "-q");
  git("-c", "user.name=sample", "-c", "user.email=sample@example.org", "commit", "-q", "--allow-empty", "-m", "base");
  const changes = await capture(repo, []);

  const worker = join(repo, "argus-worker");
  await copyFile(binary, worker);
  await chmod(worker, 0o755);
  const file = join(repo, "worker.json");
  const command = [process.execPath, "-e", "setTimeout(() => {}, 2000)"];
  const config = { url: `http://127.0.0.1:${address.port}`, reserveGiB: 0, onBattery: true, volume: join(repo, ".git"), tokenFile: "worker.token", slots: 1 };
  await writeFile(join(repo, config.tokenFile), store.issue("worker", "build"));
  store.approve("build", "demo", true);
  await writeFile(file, JSON.stringify({ ...config, projects: { demo: { repo, jobs: { wait: { command } } } } }));
  const child = spawn(worker, ["--config", file, "run"], { cwd: repo });
  const closed = once(child, "close");
  let errors = "";
  child.stderr.setEncoding("utf8").on("data", (chunk: string) => {
    errors += chunk;
  });
  try {
    const wait = { interval: 100, timeout: 20_000 };
    await t.waitFor(() => assert.equal(store.hosts()[0]?.info?.offers[0]?.head, changes.commit), wait);
    const first = store.submit({ project: "demo", task: "wait", ...changes });
    await t.waitFor(() => assert.equal(store.getJob(first.id).state, "running"), wait);
    await copyFile(binary, `${worker}.new`);
    await chmod(`${worker}.new`, 0o755);
    await rename(`${worker}.new`, worker);
    const second = store.submit({ project: "demo", task: "wait", ...changes });
    await t.waitFor(() => assert.notEqual(child.exitCode, null), wait);
    assert.equal(child.exitCode, 0, errors);
    const result = store.getJob(first.id);
    assert.equal(result.state, "succeeded", result.error ?? result.log);
    assert.equal(store.getJob(second.id).state, "queued");
  } finally {
    child.kill();
    await closed;
    if (errors) {
      t.diagnostic(errors);
    }
  }
});

await test("a job submitted while the native worker holds its claim starts before the next heartbeat", { skip: !binary }, async (t) => {
  assert.ok(binary);
  const repo = await mkdtemp(join(tmpdir(), "argus-hold-"));
  const store = openStore(":memory:");
  const app = createApp({ store, html: "" });
  const requests: Array<string | undefined> = [];
  const server = serve({
    fetch: (request) => {
      requests.push(new URL(request.url).pathname.split("/").at(-1));
      return app.fetch(request);
    },
    hostname: "127.0.0.1",
    port: 0,
  });
  t.after(async () => {
    server.close();
    store.db.close();
    await rm(repo, { recursive: true, force: true });
  });
  await once(server, "listening");
  const address = server.address();
  assert.ok(address && typeof address !== "string");
  const url = `http://127.0.0.1:${address.port}`;
  const git = (...args: Array<string>) => execFileSync("git", args, { cwd: repo, encoding: "utf8" });
  git("init", "-q");
  git("-c", "user.name=sample", "-c", "user.email=sample@example.org", "commit", "-q", "--allow-empty", "-m", "base");
  const changes = await capture(repo, []);

  const file = join(repo, "worker.json");
  const command = [process.execPath, "-e", "console.log('done')"];
  const config = { url, reserveGiB: 0, onBattery: true, volume: join(repo, ".git"), tokenFile: "worker.token" };
  await writeFile(join(repo, config.tokenFile), store.issue("worker", "build"));
  store.approve("build", "demo", true);
  const submitter = store.issue("submitter", "tester");
  await writeFile(file, JSON.stringify({ ...config, projects: { demo: { repo, jobs: { check: { command } } } } }));
  const child = spawn(binary, ["--config", file, "run"], { cwd: repo });
  const closed = once(child, "close");
  let errors = "";
  child.stderr.setEncoding("utf8").on("data", (chunk: string) => {
    errors += chunk;
  });
  try {
    const wait = { interval: 20, timeout: 20_000 };
    await t.waitFor(() => assert.equal(store.hosts()[0]?.info?.offers[0]?.head, changes.commit), wait);
    await t.waitFor(() => assert.equal(requests.at(-1), "claim"), wait);
    await sleep(200);
    const beats = requests.filter((path) => path === "heartbeat").length;
    const submitted = await fetch(`${url}/api/submit/jobs`, {
      method: "POST",
      headers: { authorization: `Bearer ${submitter}`, "content-type": "application/json" },
      body: JSON.stringify({ project: "demo", task: "check", ...changes }),
    });
    const { id } = (await submitted.json()) as { id: string };
    await t.waitFor(() => assert.notEqual(store.getJob(id).started, null), wait);
    assert.equal(requests.filter((path) => path === "heartbeat").length, beats);
    await t.waitFor(() => assert.notEqual(store.getJob(id).finished, null), wait);
    const result = store.getJob(id);
    assert.equal(result.state, "succeeded", result.error ?? result.log);
  } finally {
    child.kill();
    await closed;
    if (errors) {
      t.diagnostic(errors);
    }
  }
});

await test("a native worker below its disk reserve claims nothing, and takes a queued job right after the heartbeat that ends it", { skip: !binary }, async (t) => {
  assert.ok(binary);
  const repo = await mkdtemp(join(tmpdir(), "argus-reserve-"));
  const store = openStore(":memory:");
  const app = createApp({ store, html: "" });
  const requests: Array<string | undefined> = [];
  const server = serve({
    fetch: async (request) => {
      const response = await app.fetch(request);
      const path = new URL(request.url).pathname.split("/").at(-1);
      requests.push(path === "heartbeat" ? `reserved:${(await response.clone().json()).reserved}` : path);
      return response;
    },
    hostname: "127.0.0.1",
    port: 0,
  });
  t.after(async () => {
    server.close();
    store.db.close();
    await rm(repo, { recursive: true, force: true });
  });
  await once(server, "listening");
  const address = server.address();
  assert.ok(address && typeof address !== "string");
  const git = (...args: Array<string>) => execFileSync("git", args, { cwd: repo, encoding: "utf8" });
  git("init", "-q");
  git("-c", "user.name=sample", "-c", "user.email=sample@example.org", "commit", "-q", "--allow-empty", "-m", "base");
  const changes = await capture(repo, []);

  const file = join(repo, "worker.json");
  const projects = { demo: { repo, jobs: { check: { command: [process.execPath, "-e", "console.log('done')"] } } } };
  const config = { url: `http://127.0.0.1:${address.port}`, onBattery: true, volume: join(repo, ".git"), tokenFile: "worker.token", projects };
  await writeFile(join(repo, config.tokenFile), store.issue("worker", "build"));
  store.approve("build", "demo", true);
  await writeFile(file, JSON.stringify({ ...config, reserveGiB: 1_000_000 }));
  const child = spawn(binary, ["--config", file, "run"], { cwd: repo });
  const closed = once(child, "close");
  let errors = "";
  child.stderr.setEncoding("utf8").on("data", (chunk: string) => {
    errors += chunk;
  });
  try {
    const wait = { interval: 20, timeout: 20_000 };
    await t.waitFor(() => assert.equal(store.hosts()[0]?.info?.offers[0]?.head, changes.commit), wait);
    const { id } = store.submit({ project: "demo", task: "check", ...changes });
    await t.waitFor(() => assert.ok(requests.length >= 2), wait);
    await writeFile(file, JSON.stringify({ ...config, reserveGiB: 0 }));
    await t.waitFor(() => assert.notEqual(store.getJob(id).finished, null), wait);
    const result = store.getJob(id);
    assert.equal(result.state, "succeeded", result.error ?? result.log);
    assert.match(requests.join(" "), /^(reserved:true ){2,}reserved:false claim /);
  } finally {
    child.kill();
    await closed;
    if (errors) {
      t.diagnostic(errors);
    }
  }
});
