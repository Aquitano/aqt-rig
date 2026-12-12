import { strict as assert } from "node:assert";
import { execFileSync } from "node:child_process";
import { existsSync } from "node:fs";
import { mkdir, mkdtemp, readdir, readFile, rm, writeFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { test } from "node:test";
import { Deferred, Effect, Schema } from "effect";
import { assignment, jobDetail, type Completion, type Heartbeat } from "../src/contract/index.ts";
import { capture } from "../src/client/git.ts";
import { HubError, workerConfig, type Client } from "../src/client/config.ts";
import { perform } from "../src/client/job.ts";
import { startWorker } from "../src/client/worker.ts";
import { createApp } from "../src/server/http.ts";
import { openStore } from "../src/server/store.ts";

const workerWait = { interval: 20, timeout: 15_000 };

const sample: Heartbeat["sample"] = {
  os: "linux",
  arch: "arm64",
  system: "Linux",
  chip: "ARM",
  cores: 4,
  cpu: 33,
  memory: 16,
  ram: 50,
  gpu: null,
  cpuTemp: null,
  gpuTemp: null,
  power: null,
  battery: false,
  read: 512,
  write: 0,
  received: null,
  sent: null,
  volume: "/",
  free: 24,
  total: 128,
};

test("a worker runs the selected Git changes, retries delivery and releases the worktree", async (t) => {
  const temp = await mkdtemp(join(tmpdir(), "rig-test-"));
  const store = openStore(":memory:");
  t.after(async () => {
    store.db.close();
    await rm(temp, { recursive: true, force: true });
  });
  const app = createApp({ store, html: "" });
  const workerToken = store.issue("worker", "build");
  const submitterToken = store.issue("submitter", "tester");
  const api: Client = async (path, data) => {
    const token = path === "/api/jobs" ? submitterToken : workerToken;
    const response = await app.request(path, {
      method: "POST",
      headers: { authorization: `Bearer ${token}`, "content-type": "application/json" },
      body: JSON.stringify(data),
    });
    assert.ok(response.ok, `${path} ${response.status}`);
    return response.status === 204 ? null : response.json();
  };
  const submitter = join(temp, "caller");
  const repo = join(temp, "worker");
  const git = (cwd: string, ...args: string[]) => execFileSync("git", args, { cwd, encoding: "utf8" });
  git(temp, "init", "-q", "--initial-branch=main", submitter);
  await writeFile(join(submitter, "source.txt"), "committed\n");
  await writeFile(join(submitter, "legacy.txt"), Buffer.from("café\n", "latin1"));
  await writeFile(join(submitter, "image.bin"), new Uint8Array([0, 1, 2, 255]));
  await writeFile(join(submitter, "restored.txt"), "before\n");
  git(submitter, "add", "source.txt", "legacy.txt", "image.bin", "restored.txt");
  git(submitter, "-c", "user.name=sample", "-c", "user.email=sample@example.org", "commit", "-qm", "base");
  git(temp, "clone", "-q", submitter, repo);
  await writeFile(join(repo, "source.txt"), "worker's edits\n");
  await writeFile(join(submitter, "source.txt"), "changed\n");
  await writeFile(join(submitter, "legacy.txt"), Buffer.from("déjà vu\n", "latin1"));
  await writeFile(join(submitter, "image.bin"), new Uint8Array([0, 220, 18, 245]));
  git(submitter, "add", "image.bin");
  await writeFile(join(submitter, "new.txt"), "hello\n");
  git(submitter, "rm", "-q", "restored.txt");
  await writeFile(join(submitter, "restored.txt"), "after\n");
  await writeFile(join(submitter, "private.txt"), "leave behind");
  const before = git(submitter, "status", "--short");
  const snapshot = await capture(submitter, ["new.txt", "restored.txt"]);
  assert.equal(git(submitter, "status", "--short"), before);
  assert.equal(Buffer.from(snapshot.patch, "base64").toString("latin1").match(/^diff --git a\/restored.txt/gm)?.length, 1);
  const input = { project: "demo", task: "check", ...snapshot };
  const beat = {
    slots: 1,
    reserve: 1,
    onBattery: false,
    sample,
    active: [],
    offers: [{ project: "demo", task: "check", head: snapshot.commit, timeout: 10 }],
  };
  await api("/api/worker/heartbeat", beat);
  const config = workerConfig.parse({
    url: "http://localhost",
    tokenFile: "test",
    projects: {
      demo: {
        repo,
        jobs: {
          check: {
            command: [
              process.execPath,
              "-e",
              `
      const { existsSync, readFileSync } = require("node:fs");
      const assert = require("node:assert/strict");
      assert.equal(readFileSync("source.txt","utf8").trim(),"changed");
      assert.equal(readFileSync("legacy.txt","latin1").trim(),"déjà vu");
      assert.deepEqual([...readFileSync("image.bin")], [0, 220, 18, 245]);
      assert.equal(readFileSync("new.txt","utf8").trim(),"hello");
      assert.equal(readFileSync("restored.txt","utf8").trim(),"after");
      assert(!existsSync("private.txt"));
      console.log("checking");
      setTimeout(() => console.log("done"), 750);
    `,
            ],
          },
        },
      },
    },
  });
  const job = Schema.decodeUnknownSync(jobDetail)(await api("/api/jobs", input));
  assert.equal(job.bytes, Buffer.from(snapshot.patch, "base64").length);
  const claim = Schema.decodeUnknownSync(assignment)(await api("/api/worker/claim", {}));
  let liveOutput = false;
  let lostOutputReply = false;
  let finishAttempts = 0;
  await Effect.runPromise(
    perform(
      config,
      async (path, value) => {
        if (path.endsWith("/finish") && ++finishAttempts === 1) throw new Error("Dropped completion request");
        const result = await api(path, value);
        const status = store.getJob(job.id);
        if (status.state === "publishing" && !lostOutputReply) {
          lostOutputReply = true;
          throw new Error("Dropped output response");
        }
        if (path.endsWith("/finish") && finishAttempts === 2) throw new Error("Dropped completion response");
        if (status.state === "running" && status.log.includes("checking") && !status.log.includes("done"))
          liveOutput = true;
        return result;
      },
      claim,
      Deferred.makeUnsafe(),
    ),
  );
  const finished = store.getJob(job.id);
  assert.equal(finished.state, "succeeded", finished.error || finished.log);
  assert.equal(finished.exitCode, 0);
  assert.ok(lostOutputReply);
  assert.equal(finishAttempts, 3);
  assert.deepEqual(finished.log.match(/^(checking|done)$/gm), ["checking", "done"]);
  assert.ok(liveOutput);
  assert.equal(await readFile(join(repo, "source.txt"), "utf8"), "worker's edits\n");
  assert.equal(git(repo, "worktree", "list", "--porcelain").match(/^worktree /gm)?.length, 1);
});

test("a job's worktree is created without the checkout's Git hooks, which ordinary Git commands still run", async (t) => {
  const temp = await mkdtemp(join(tmpdir(), "rig-test-"));
  t.after(() => rm(temp, { recursive: true, force: true }));
  const repo = join(temp, "repo");
  const hooks = join(temp, "hooks");
  const ran = join(temp, "ran");
  const seen = join(temp, "seen");
  const git = (cwd: string, ...args: string[]) => execFileSync("git", args, { cwd, encoding: "utf8" });
  git(temp, "init", "-q", "--initial-branch=main", repo);
  git(repo, "-c", "user.name=sample", "-c", "user.email=sample@example.org", "commit", "-qm", "base", "--allow-empty");
  await mkdir(hooks);
  // The helper outlives the hook and Git, which is what the worker cannot stop on Windows.
  await writeFile(
    join(hooks, "post-checkout"),
    `#!/bin/sh
: > "$PWD/hooked"
: > '${ran.replaceAll("\\", "/")}'
( sleep 1; : > "$PWD/late" ) > /dev/null 2>&1 &
`,
    { mode: 0o755 },
  );
  const hooksPath = hooks.replaceAll("\\", "/");
  git(repo, "config", "core.hooksPath", hooksPath);
  const command = [
    process.execPath,
    "-e",
    `const fs = require("node:fs"); setTimeout(() => fs.writeFileSync(${JSON.stringify(seen)}, fs.readdirSync(".").join()), 1500)`,
  ];
  const config = workerConfig.parse({
    url: "http://localhost",
    tokenFile: "token",
    projects: { demo: { repo, jobs: { check: { command } } } },
  });
  let result: unknown;
  await Effect.runPromise(
    perform(
      config,
      async (path, value) => {
        if (path.endsWith("/output")) return { cancel: false };
        result = value;
        return null;
      },
      {
        id: "018f4e2a-7c1b-4d3e-9a5f-2b6c8d0e1f3a",
        project: "demo",
        task: "check",
        commit: git(repo, "rev-parse", "HEAD").trim(),
        patch: "",
      },
      Deferred.makeUnsafe(),
    ),
  );
  assert.deepEqual(result, { state: "succeeded", exitCode: 0, error: null } satisfies Completion);
  assert.equal(await readFile(seen, "utf8"), ".git");
  assert.ok(!existsSync(ran), "the job's worktree ran the post-checkout hook");
  assert.equal(git(repo, "config", "core.hooksPath").trim(), hooksPath);

  git(repo, "checkout", "-q", "-b", "other");
  assert.ok(existsSync(join(repo, "hooked")), "an ordinary checkout did not run the post-checkout hook");
  await t.waitFor(() => assert.ok(existsSync(join(repo, "late"))), workerWait);
});

test("a job cancelled while Git prepares its worktree ends Git and its filter, then leaves no worktree and no scratch folder", { timeout: 30_000 }, async (t) => {
  const temp = await mkdtemp(join(tmpdir(), "rig-test-"));
  const scratch = join(temp, "scratch");
  const repo = join(temp, "repo");
  const smudge = join(temp, "smudge");
  const started = join(temp, "started");
  const finished = join(temp, "finished");
  const names = ["TMPDIR", "TEMP", "TMP"] as const;
  const environment = names.map((name) => process.env[name]);
  t.after(async () => {
    names.forEach((name, i) => {
      if (environment[i] === undefined) delete process.env[name];
      else process.env[name] = environment[i];
    });
    await rm(temp, { recursive: true, force: true });
  });
  const git = (cwd: string, ...args: string[]) => execFileSync("git", args, { cwd, encoding: "utf8" });
  const shell = (path: string) => `'${path.replaceAll("\\", "/")}'`;
  git(temp, "init", "-q", "--initial-branch=main", repo);
  await writeFile(join(repo, ".gitattributes"), "source.txt filter=slow\n");
  await writeFile(join(repo, "source.txt"), "committed\n");
  git(repo, "add", ".gitattributes", "source.txt");
  git(repo, "-c", "user.name=sample", "-c", "user.email=sample@example.org", "commit", "-qm", "base");
  await mkdir(scratch);
  // Hooks do not run here, so a filter stands in for what Git starts. It ignores the signal that stops
  // `git worktree add`, outlasts the wait before Git is killed and would write into the worktree
  // afterwards. Git for Windows runs it under another process id.
  await writeFile(
    smudge,
    `trap '' TERM
{ cat /proc/$$/winpid 2>/dev/null || echo $$; } > ${shell(started)}.part
mv ${shell(started)}.part ${shell(started)}
sleep 20
mkdir -p "$PWD/late"
: > ${shell(finished)}
cat
`,
  );
  git(repo, "config", "filter.slow.smudge", `sh ${shell(smudge)}`);
  for (const name of names) process.env[name] = scratch;
  const config = workerConfig.parse({
    url: "http://localhost",
    tokenFile: "token",
    projects: { demo: { repo, jobs: { check: { command: [process.execPath, "--version"] } } } },
  });
  let result: unknown;
  const cancel = Deferred.makeUnsafe<void>();
  const run = Effect.runPromise(
    perform(
      config,
      async (path, value) => {
        if (path.endsWith("/output")) return { cancel: false };
        result = value;
        return null;
      },
      {
        id: "018f4e2a-7c1b-4d3e-9a5f-2b6c8d0e1f3a",
        project: "demo",
        task: "check",
        commit: git(repo, "rev-parse", "HEAD").trim(),
        patch: "",
      },
      cancel,
    ),
  );
  await t.waitFor(() => assert.ok(existsSync(started), "Git did not start its checkout filter"), workerWait);
  Deferred.doneUnsafe(cancel, Effect.void);
  await run;
  assert.deepEqual(result, { state: "cancelled", exitCode: -1, error: "Cancelled" } satisfies Completion);
  const filter = Number(await readFile(started, "utf8"));
  assert.ok(filter > 0, "the filter did not record its process id");
  // A killed process keeps its id until its new parent has collected it.
  await t.waitFor(
    () => assert.throws(() => process.kill(filter, 0), { code: "ESRCH" }, "the job was reported while Git's filter ran"),
    workerWait,
  );
  assert.ok(!existsSync(finished));
  assert.equal(git(repo, "worktree", "list", "--porcelain").match(/^worktree /gm)?.length, 1);
  assert.deepEqual(await readdir(scratch), []);
});

test("workers share work by revision, spare slots and load, while pinned jobs wait for their target", (t) => {
  const store = openStore(":memory:");
  t.after(() => store.db.close());
  const commit = "a".repeat(40);
  const job = { project: "demo", task: "check", commit, patch: "" };
  for (const [id, cpu, head] of [
    ["a", 70, commit],
    ["b", 20, commit],
    ["c", 1, "b".repeat(40)],
  ] as const) {
    store.issue("worker", id);
    store.heartbeat(id, {
      slots: 2,
      reserve: 0,
      onBattery: false,
      sample: { ...sample, cpu },
      active: [],
      offers: [{ project: job.project, task: job.task, head, timeout: 10 }],
    });
  }
  const first = store.submit(job);
  const second = store.submit(job);
  assert.equal(store.claim("a"), null);
  assert.equal(store.claim("c"), null);
  assert.equal(store.claim("b")?.id, first.id);
  assert.equal(store.claim("b"), null);
  assert.equal(store.claim("a")?.id, second.id);
  store.reserve("a", true);
  const pinned = store.submit({ ...job, pin: "a" });
  assert.equal(store.claim("b"), null);
  assert.equal(store.claim("a"), null);
  store.reserve("a", false);
  assert.equal(store.claim("a")?.id, pinned.id);
});

test("reservations, limited slots, cancellation and expired leases control job assignment", (t) => {
  let now = Date.now();
  const store = openStore(":memory:", () => now);
  t.after(() => store.db.close());
  const commit = "a".repeat(40);
  store.issue("worker", "runner");
  const beat = {
    active: [],
    slots: 1,
    reserve: 10,
    sample,
    onBattery: false,
    offers: [{ project: "demo", task: "test", head: commit, timeout: 60 }],
  };
  store.heartbeat("runner", beat);
  const input = { project: "demo", task: "test", commit, patch: "" };
  const first = store.submit(input);
  const second = store.submit(input);
  store.reserve("runner", true);
  assert.equal(store.claim("runner"), null);
  store.reserve("runner", false);
  store.heartbeat("runner", { ...beat, sample: { ...sample, free: 2 } });
  assert.equal(store.claim("runner"), null);
  store.heartbeat("runner", beat);
  assert.equal(store.claim("runner")?.id, first.id);
  assert.equal(store.claim("runner"), null);
  store.cancel(first.id);
  assert.deepEqual(store.heartbeat("runner", { ...beat, active: [first.id] }).cancel, [first.id]);
  store.finish("runner", first.id, { state: "cancelled", exitCode: -1, error: "Cancelled" });
  assert.equal(store.claim("runner")?.id, second.id);
  now += 100_000;
  assert.equal(store.getJob(second.id).state, "lost");
  assert.throws(() => store.finish("runner", second.id, { state: "succeeded", exitCode: 0, error: null }));
});

test("a worker config that offers more jobs than a heartbeat carries is rejected", () => {
  const jobs = Object.fromEntries(Array.from({ length: 257 }, (_, i) => [`job-${i}`, { command: ["true"] }]));
  const config = { url: "http://localhost", tokenFile: "token", projects: { demo: { repo: ".", jobs } } };
  assert.throws(() => workerConfig.parse(config), /at most 256 jobs/);
  delete jobs["job-0"];
  assert.equal(Object.keys(workerConfig.parse(config).projects.demo.jobs).length, 256);
});

test("a job whose final log cannot be delivered is still finished, with a note", async () => {
  const config = workerConfig.parse({ url: "http://localhost", tokenFile: "token" });
  const id = "018f4e2a-7c1b-4d3e-9a5f-2b6c8d0e1f3a";
  let result: unknown;
  await Effect.runPromise(
    perform(
      config,
      async (path, value) => {
        if (path.endsWith("/output")) throw new HubError({ message: "Payload rejected", status: 413 });
        result = value;
        return null;
      },
      { id, project: "demo", task: "check", commit: "a".repeat(40), patch: "" },
      Deferred.makeUnsafe(),
    ),
  );
  assert.deepEqual(result, {
    state: "failed",
    exitCode: -1,
    error: "Job is not configured on this worker\nOutput is incomplete: the worker could not deliver the end of the log.",
  } satisfies Completion);
});

test("a worker that loses the reply to a claim runs the job once, or not at all if it was cancelled meanwhile", { timeout: 60_000 }, async (t) => {
  const temp = await mkdtemp(join(tmpdir(), "rig-test-"));
  const store = openStore(":memory:");
  const app = createApp({ store, html: "" });
  const token = store.issue("worker", "build");
  const repo = join(temp, "repo");
  const runs = join(temp, "runs");
  const git = (cwd: string, ...args: string[]) => execFileSync("git", args, { cwd, encoding: "utf8" });
  git(temp, "init", "-q", "--initial-branch=main", repo);
  git(repo, "-c", "user.name=sample", "-c", "user.email=sample@example.org", "commit", "-qm", "base", "--allow-empty");
  const claims: unknown[] = [];
  let doomed = "";
  const api: Client = async (path, data) => {
    const response = await app.request(path, {
      method: "POST",
      headers: { authorization: `Bearer ${token}`, "content-type": "application/json" },
      body: JSON.stringify(data),
    });
    assert.ok(response.ok, `${path} ${response.status}`);
    const reply: unknown = response.status === 204 ? null : await response.json();
    if (path === "/api/worker/claim" && reply) {
      if (claims.push(data) <= 3) throw new Error("Dropped claim response");
      if (Schema.decodeUnknownSync(assignment)(reply).id === doomed) {
        store.cancel(doomed);
        throw new Error("Dropped claim response");
      }
    }
    return reply;
  };
  const command = [process.execPath, "-e", `require("node:fs").appendFileSync(${JSON.stringify(runs)}, "run\\n")`];
  const stop = startWorker(
    workerConfig.parse({
      url: "http://localhost",
      tokenFile: "token",
      volume: temp,
      reserveGiB: 0,
      onBattery: true,
      projects: { demo: { repo, jobs: { check: { command } } } },
    }),
    api,
    50,
  );
  t.after(async () => {
    await stop();
    store.db.close();
    await rm(temp, { recursive: true, force: true });
  });
  await t.waitFor(() => assert.ok(store.snapshot().hosts.some((host) => host.info?.offers.length)), workerWait);
  const input = { project: "demo", task: "check", commit: git(repo, "rev-parse", "HEAD").trim(), patch: "" };
  const job = store.submit(input);
  await t.waitFor(() => assert.notEqual(store.getJob(job.id).finished, null), workerWait);
  const finished = store.getJob(job.id);
  assert.equal(finished.state, "succeeded", finished.error || finished.log);
  assert.equal(await readFile(runs, "utf8"), "run\n");
  assert.equal(claims.length, 4);
  assert.equal(new Set(claims.map((claim) => JSON.stringify(claim))).size, 1);

  doomed = store.submit(input).id;
  const after = store.submit(input);
  await t.waitFor(() => assert.notEqual(store.getJob(after.id).finished, null), workerWait);
  assert.equal(store.getJob(doomed).state, "cancelled");
  assert.equal(store.getJob(after.id).state, "succeeded");
  assert.equal(await readFile(runs, "utf8"), "run\nrun\n");
  assert.equal(new Set(claims.map((claim) => JSON.stringify(claim))).size, 3);
});
