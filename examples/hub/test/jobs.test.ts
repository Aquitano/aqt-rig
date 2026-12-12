import { strict as assert } from "node:assert";
import { execFileSync } from "node:child_process";
import { mkdtemp, readFile, rm, writeFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { test } from "node:test";
import { assignment, jobDetail, type Heartbeat } from "../contract.ts";
import { capture } from "../client/git.ts";
import { workerConfig, type Client } from "../client/config.ts";
import { perform } from "../client/worker.ts";
import { createApp } from "../server/http.ts";
import { openStore } from "../server/store.ts";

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
  git(submitter, "add", "source.txt", "legacy.txt", "image.bin");
  git(submitter, "-c", "user.name=sample", "-c", "user.email=sample@example.org", "commit", "-qm", "base");
  git(temp, "clone", "-q", submitter, repo);
  await writeFile(join(repo, "source.txt"), "worker's edits\n");
  await writeFile(join(submitter, "source.txt"), "changed\n");
  await writeFile(join(submitter, "legacy.txt"), Buffer.from("déjà vu\n", "latin1"));
  await writeFile(join(submitter, "image.bin"), new Uint8Array([0, 220, 18, 245]));
  git(submitter, "add", "image.bin");
  await writeFile(join(submitter, "new.txt"), "hello\n");
  await writeFile(join(submitter, "private.txt"), "leave behind");
  const before = git(submitter, "status", "--short");
  const snapshot = await capture(submitter, ["new.txt"]);
  assert.equal(git(submitter, "status", "--short"), before);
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
  const job = jobDetail.parse(await api("/api/jobs", input));
  assert.equal(job.bytes, Buffer.from(snapshot.patch, "base64").length);
  const claim = assignment.parse(await api("/api/worker/claim", {}));
  let liveOutput = false;
  let lostOutputReply = false;
  let finishAttempts = 0;
  await perform(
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
    new AbortController(),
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
