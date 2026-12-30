import { strict as assert } from "node:assert";
import { execFileSync, spawn, spawnSync } from "node:child_process";
import { once } from "node:events";
import { existsSync } from "node:fs";
import { mkdtemp, readFile, rm, writeFile } from "node:fs/promises";
import { createServer } from "node:http";
import { setTimeout as sleep } from "node:timers/promises";
import type { AddressInfo } from "node:net";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { fileURLToPath } from "node:url";
import { test } from "node:test";
import { Schema } from "effect";
import { assignment, jobDetail, type Heartbeat, type JobDetail } from "../src/contract/index.ts";
import { capture } from "../src/client/git.ts";
import { device } from "../src/domain/fleet.ts";
import { pauseOf } from "../src/domain/work.ts";
import { createApp } from "../src/server/http.ts";
import { openStore } from "../src/server/store.ts";

const cli = fileURLToPath(new URL("../src/client/main.ts", import.meta.url));
const git = (cwd: string, ...args: Array<string>) => execFileSync("git", args, { cwd, encoding: "utf8" });
const bearer = (app: ReturnType<typeof createApp>, token: string) => (path: string, body: unknown) =>
  app.request(path, {
    method: "POST",
    headers: { authorization: `Bearer ${token}`, "content-type": "application/json" },
    body: JSON.stringify(body),
  });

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

// Enrolls the worker "build" and gives it one job.
function runningJob(store: ReturnType<typeof openStore>) {
  const head = "c".repeat(40);
  const beat: Heartbeat = {
    slots: 1,
    reserve: 0,
    onBattery: false,
    sample,
    active: [],
    offers: [{ project: "demo", task: "check", head, timeout: 10 }],
  };
  store.issue("worker", "build");
  store.approve("build", "demo", true);
  store.heartbeat("build", beat);
  const { id } = store.submit({ project: "demo", task: "check", commit: head, patch: "" });
  assert.equal(store.claim("build", crypto.randomUUID())?.id, id);
  return { id, beat };
}

await test("the CLI's patch carries staged, binary, non-UTF-8 and chosen untracked changes and leaves the checkout as it was", async (t) => {
  const temp = await mkdtemp(join(tmpdir(), "rig-test-"));
  t.after(() => rm(temp, { recursive: true, force: true }));
  const caller = join(temp, "caller");
  const copy = join(temp, "copy");
  git(temp, "init", "-q", "--initial-branch=main", caller);
  await writeFile(join(caller, "source.txt"), "committed\n");
  await writeFile(join(caller, "legacy.txt"), Buffer.from("café\n", "latin1"));
  await writeFile(join(caller, "image.bin"), new Uint8Array([0, 1, 2, 255]));
  await writeFile(join(caller, "restored.txt"), "before\n");
  git(caller, "add", "source.txt", "legacy.txt", "image.bin", "restored.txt");
  git(caller, "-c", "user.name=sample", "-c", "user.email=sample@example.org", "commit", "-qm", "base");
  git(temp, "clone", "-q", caller, copy);
  await writeFile(join(caller, "source.txt"), "changed\n");
  await writeFile(join(caller, "legacy.txt"), Buffer.from("déjà vu\n", "latin1"));
  await writeFile(join(caller, "image.bin"), new Uint8Array([0, 220, 18, 245]));
  git(caller, "add", "image.bin");
  await writeFile(join(caller, "new.txt"), "hello\n");
  git(caller, "rm", "-q", "restored.txt");
  await writeFile(join(caller, "restored.txt"), "after\n");
  await writeFile(join(caller, "private.txt"), "leave behind");
  const before = git(caller, "status", "--short");
  const snapshot = await capture(caller, ["new.txt", "restored.txt"]);
  assert.equal(git(caller, "status", "--short"), before);
  assert.equal(snapshot.commit, git(copy, "rev-parse", "HEAD").trim());
  const patch = join(temp, "changes.patch");
  await writeFile(patch, snapshot.patch, "base64");
  assert.equal((await readFile(patch, "latin1")).match(/^diff --git a\/restored.txt/gm)?.length, 1);
  git(copy, "apply", "--binary", "--whitespace=nowarn", patch);
  assert.equal(await readFile(join(copy, "source.txt"), "utf8"), "changed\n");
  assert.equal(await readFile(join(copy, "legacy.txt"), "latin1"), "déjà vu\n");
  assert.deepEqual([...(await readFile(join(copy, "image.bin")))], [0, 220, 18, 245]);
  assert.equal(await readFile(join(copy, "new.txt"), "utf8"), "hello\n");
  assert.equal(await readFile(join(copy, "restored.txt"), "utf8"), "after\n");
  assert.ok(!existsSync(join(copy, "private.txt")));
});

await test("the hub keeps one copy of a repeated output part or result and shows the log while the job runs", async (t) => {
  const store = openStore(":memory:");
  t.after(() => store.db.close());
  const app = createApp({ store, html: "" });
  const worker = bearer(app, store.issue("worker", "build"));
  store.approve("build", "demo", true);
  const submitter = bearer(app, store.issue("submitter", "tester"));
  const commit = "a".repeat(40);
  const offers = [{ project: "demo", task: "check", head: commit, timeout: 10 }];
  await worker("/api/worker/heartbeat", { slots: 1, reserve: 1, onBattery: false, sample, active: [], offers });
  const patch = Buffer.from("diff").toString("base64");
  const submitted = await submitter("/api/submit/jobs", { project: "demo", task: "check", commit, patch });
  const job = Schema.decodeUnknownSync(jobDetail)(await submitted.json());
  assert.equal(job.bytes, 4);
  const claimed = await worker("/api/worker/claim", { requestId: crypto.randomUUID() });
  assert.equal(Schema.decodeUnknownSync(assignment)(await claimed.json()).id, job.id);
  const part = async (sequence: number, log: string, publishing: boolean) =>
    (await worker(`/api/worker/${job.id}/output`, { sequence, log, publishing })).json();
  const seen = () => [store.getJob(job.id).state, store.getJob(job.id).log];

  for (let attempt = 0; attempt < 2; attempt++) {
    assert.deepEqual(await part(1, "checking\n", false), { cancel: false });
  }
  assert.deepEqual(seen(), ["running", "checking\n"]);
  for (let attempt = 0; attempt < 2; attempt++) {
    assert.deepEqual(await part(2, "done\n", true), { cancel: false });
  }
  assert.deepEqual(seen(), ["publishing", "checking\ndone\n"]);
  const finish = (result: unknown) => worker(`/api/worker/${job.id}/finish`, result);
  for (let attempt = 0; attempt < 2; attempt++) {
    assert.equal((await finish({ state: "succeeded", exitCode: 0, error: null })).status, 204);
  }
  assert.deepEqual([...seen(), store.getJob(job.id).exitCode], ["succeeded", "checking\ndone\n", 0]);
  assert.equal((await finish({ state: "failed", exitCode: 1, error: null })).status, 409);
});

await test("a heartbeat or an output part leaves every later write with a full fsync, also when it fails", (t) => {
  let failing = false;
  const store = openStore(":memory:", () => {
    if (failing) {
      throw new Error("The clock failed");
    }
    return Date.now();
  });
  t.after(() => store.db.close());
  const synchronous = () => store.db.prepare("PRAGMA synchronous").get()?.synchronous;
  const { id, beat } = runningJob(store);
  assert.equal(synchronous(), 2);
  store.output("build", id, "checking\n", false, 1);
  assert.equal(synchronous(), 2);
  failing = true;
  assert.throws(() => store.heartbeat("build", beat), /The clock failed/);
  failing = false;
  assert.equal(synchronous(), 2);
});

const text = (sequence: number) => String(sequence % 10).repeat(60_000);

await test("the hub stores each output part once and drops whole parts from the front past 524,288 units", (t) => {
  const store = openStore(":memory:");
  t.after(() => store.db.close());
  const { id } = runningJob(store);
  const part = (sequence: number, log = text(sequence)) => store.output("build", id, log, false, sequence);
  for (let sequence = 1; sequence <= 9; sequence++) {
    assert.deepEqual(part(sequence), { cancel: false });
  }
  const kept = [2, 3, 4, 5, 6, 7, 8, 9].map((sequence) => text(sequence)).join("");
  assert.equal(store.getJob(id).log, kept);
  assert.deepEqual(part(1), { cancel: false });
  store.cancel(id);
  assert.deepEqual(part(9, "repeated"), { cancel: true });
  assert.equal(store.getJob(id).log, kept);
});

await test("a log cursor inside a part returns that whole part, even with gaps and multibyte output", (t) => {
  const store = openStore(":memory:");
  t.after(() => store.db.close());
  const { id } = runningJob(store);
  const first = "a\0b\n";
  const second = "🔧 café\n";
  store.output("build", id, first, false, 1);
  store.output("build", id, "", false, 2);
  store.output("build", id, second, false, 4);
  store.output("build", id, "late", false, 3);
  store.output("build", id, "done", true, 5);
  assert.equal(store.getJob(id).log, first + second + "done");
  const { log, logStart, logEnd } = store.getJob(id, first.length + 1);
  assert.deepEqual([log, logStart, logEnd], [second + "done", first.length, first.length + second.length + 4]);
  assert.equal(store.getJob(id, first.length + second.length).log, "done");
});

await test("a reader asks for the output after the last logEnd it got and learns what the trim took", async (t) => {
  const store = openStore(":memory:");
  t.after(() => store.db.close());
  const app = createApp({ store, html: "" });
  const token = store.issue("submitter", "tester");
  const { id } = runningJob(store);
  const read = async (query = "") => {
    const response = await app.request(`/api/submit/jobs/${id}${query}`, { headers: { authorization: `Bearer ${token}` } });
    return response.ok ? Schema.decodeUnknownSync(jobDetail)(await response.json()) : response.status;
  };
  const write = (from: number, to: number) => {
    for (let sequence = from; sequence <= to; sequence++) {
      store.output("build", id, text(sequence), false, sequence);
    }
  };
  write(1, 1);
  const early = await read("?after=0");
  assert.ok(typeof early === "object" && early.logEnd === 60_000);
  write(2, 10);
  const whole = await read();
  assert.ok(typeof whole === "object");
  assert.equal(whole.log, [3, 4, 5, 6, 7, 8, 9, 10].map((sequence) => text(sequence)).join(""));
  assert.deepEqual([whole.logStart, whole.logEnd], [120_000, 600_000]);
  assert.deepEqual(await read(`?after=${early.logEnd}`), whole);
  const idle = await read(`?after=${whole.logEnd}`);
  assert.ok(typeof idle === "object");
  assert.deepEqual([idle.log, idle.logStart, idle.logEnd], ["", 600_000, 600_000]);
  assert.deepEqual(await read(`?after=${Number.MAX_SAFE_INTEGER}`), idle);
  assert.equal(await read("?after=1e3"), 400);
});

await test("a job's output goes with the job, and output stored before job_log reads the same after each open", async (t) => {
  const temp = await mkdtemp(join(tmpdir(), "rig-test-"));
  t.after(() => rm(temp, { recursive: true, force: true }));
  let now = Date.now();
  const store = openStore(join(temp, "hub.sqlite"), () => now);
  const { id } = runningJob(store);
  store.output("build", id, "first\n", false, 1);
  store.finish("build", id, { state: "succeeded", exitCode: 0, error: null });
  store.db.prepare("UPDATE jobs SET log='stored before job_log\n', logSeq=4 WHERE id=?").run(id);
  store.db.prepare("DELETE FROM job_log WHERE job=?").run(id);
  store.db.close();
  for (let open = 0; open < 2; open++) {
    const reopened = openStore(join(temp, "hub.sqlite"), () => now);
    assert.equal(reopened.getJob(id).log, "stored before job_log\n");
    reopened.db.close();
  }
  const later = openStore(join(temp, "hub.sqlite"), () => now);
  t.after(() => later.db.close());
  now += 15 * 86_400_000;
  later.sweep();
  assert.throws(() => later.getJob(id), /Unknown job/);
  assert.equal(later.db.prepare("SELECT count(*) AS parts FROM job_log WHERE job=?").get(id)?.parts, 0);
});

await test("a held claim takes a job submitted meanwhile, unless its request ended or its token was revoked", async (t) => {
  const store = openStore(":memory:");
  t.after(() => store.db.close());
  const app = createApp({ store, html: "" });
  const submitter = bearer(app, store.issue("submitter", "tester"));
  const head = "c".repeat(40);
  const beat: Heartbeat = {
    slots: 1,
    reserve: 0,
    onBattery: false,
    sample,
    active: [],
    offers: [{ project: "demo", task: "check", head, timeout: 10 }],
  };
  const enroll = () => {
    const token = store.issue("worker", "build");
    store.approve("build", "demo", true);
    store.heartbeat("build", beat);
    return token;
  };
  const submit = async () => {
    const response = await submitter("/api/submit/jobs", { project: "demo", task: "check", commit: head, patch: "" });
    return Schema.decodeUnknownSync(jobDetail)(await response.json()).id;
  };
  // Returns once the claim is held, with its reply still to come.
  const hold = async (token: string, signal?: AbortSignal) => {
    const reply = app.request("/api/worker/claim", {
      method: "POST",
      headers: { authorization: `Bearer ${token}`, "content-type": "application/json" },
      body: JSON.stringify({ requestId: crypto.randomUUID(), wait: 4 }),
      signal,
    });
    await sleep(50);
    return { reply };
  };

  const revoked = enroll();
  const ended = new AbortController();
  const gone = await hold(revoked, ended.signal);
  ended.abort();
  await gone.reply;
  const first = await submit();
  assert.equal(store.getJob(first).state, "queued");
  store.cancel(first);

  const held = await hold(revoked);
  store.revoke("worker", "build");
  const token = enroll();
  const second = await submit();
  assert.equal((await held.reply).status, 401);
  assert.equal(store.getJob(second).state, "queued");
  store.cancel(second);

  const waiting = await hold(token);
  const third = await submit();
  assert.equal(Schema.decodeUnknownSync(assignment)(await (await waiting.reply).json()).id, third);
});

await test("workers share work by revision, spare slots and load, while pinned jobs wait for their target", (t) => {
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
    store.approve(id, job.project, true);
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
  assert.equal(store.claim("a", crypto.randomUUID()), null);
  assert.equal(store.claim("c", crypto.randomUUID()), null);
  assert.equal(store.claim("b", crypto.randomUUID())?.id, first.id);
  assert.equal(store.claim("b", crypto.randomUUID()), null);
  assert.equal(store.claim("a", crypto.randomUUID())?.id, second.id);
  store.reserve("a", true);
  const pinned = store.submit({ ...job, pin: "a" });
  assert.equal(store.claim("b", crypto.randomUUID()), null);
  assert.equal(store.claim("a", crypto.randomUUID()), null);
  store.reserve("a", false);
  assert.equal(store.claim("a", crypto.randomUUID())?.id, pinned.id);
});

await test("reservations, limited slots, cancellation and expired leases control job assignment", (t) => {
  let now = Date.now();
  const store = openStore(":memory:", () => now);
  t.after(() => store.db.close());
  const commit = "a".repeat(40);
  store.issue("worker", "runner");
  store.approve("runner", "demo", true);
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
  assert.equal(store.claim("runner", crypto.randomUUID()), null);
  store.reserve("runner", false);
  store.heartbeat("runner", { ...beat, sample: { ...sample, free: 2 } });
  assert.equal(store.claim("runner", crypto.randomUUID()), null);
  store.heartbeat("runner", beat);
  assert.equal(store.claim("runner", crypto.randomUUID())?.id, first.id);
  assert.equal(store.claim("runner", crypto.randomUUID()), null);
  store.cancel(first.id);
  assert.deepEqual(store.heartbeat("runner", { ...beat, active: [first.id] }).cancel, [first.id]);
  store.finish("runner", first.id, { state: "cancelled", exitCode: -1, error: "Cancelled" });
  assert.equal(store.claim("runner", crypto.randomUUID())?.id, second.id);
  now += 100_000;
  assert.equal(store.getJob(second.id).state, "lost");
  assert.throws(() => store.finish("runner", second.id, { state: "succeeded", exitCode: 0, error: null }));
});

await test("a heartbeat reply says reserved while the operator, the disk reserve or the battery holds a worker back", (t) => {
  const store = openStore(":memory:");
  t.after(() => store.db.close());
  const { id, beat } = runningJob(store);
  // What the worker is told, and what the dashboard shows as reserved by the operator or paused.
  const reply = (rest: Partial<Heartbeat> = {}) => {
    const { reserved, cancel } = store.heartbeat("build", { ...beat, active: [id], ...rest });
    assert.deepEqual(cancel, []);
    const [host] = store.snapshot().hosts;
    return [reserved, host.reserved, pauseOf(device(host, Date.now()))];
  };
  const low = { reserve: 10, sample: { ...sample, free: 2 } };
  const unplugged = { sample: { ...sample, battery: true } };
  assert.deepEqual(reply(), [false, false, null]);
  assert.deepEqual(reply(low), [true, false, "disk"]);
  assert.deepEqual(reply(), [false, false, null]);
  assert.deepEqual(reply(unplugged), [true, false, "battery"]);
  assert.deepEqual(reply({ ...unplugged, onBattery: true }), [false, false, null]);
  store.reserve("build", true);
  assert.deepEqual(reply(), [true, true, null]);
  store.reserve("build", false);
  assert.deepEqual(reply(), [false, false, null]);
});

await test("a heartbeat offers at most 256 jobs", async (t) => {
  const store = openStore(":memory:");
  t.after(() => store.db.close());
  const worker = bearer(createApp({ store, html: "" }), store.issue("worker", "build"));
  store.approve("build", "demo", true);
  const offers = Array.from({ length: 257 }, (_, i) => ({ project: "demo", task: `job-${i}`, head: "a".repeat(40), timeout: 10 }));
  const heartbeat = (count: number) =>
    worker("/api/worker/heartbeat", { slots: 1, reserve: 1, onBattery: false, sample, active: [], offers: offers.slice(0, count) });
  assert.equal((await heartbeat(257)).status, 400);
  assert.equal((await heartbeat(256)).status, 200);
  assert.equal(store.hosts()[0].info?.offers.length, 256);
});

await test("the CLI reports a broken client config as one JSON error", async (t) => {
  const temp = await mkdtemp(join(tmpdir(), "rig-test-"));
  t.after(() => rm(temp, { recursive: true, force: true }));
  const config = join(temp, "client.json");
  await writeFile(config, "{}");
  const run = spawnSync(process.execPath, [cli, "--config", config, "--json", "offers"], { encoding: "utf8" });
  assert.deepEqual([run.status, run.stderr, JSON.parse(run.stdout)], [1, "", { error: 'Missing key\n  at ["url"]' }]);
});

await test("rig-hub watch prints the output once from any hub, outlasts a failed poll and fails with its job", async (t) => {
  const temp = await mkdtemp(join(tmpdir(), "rig-test-"));
  t.after(() => rm(temp, { recursive: true, force: true }));
  await writeFile(join(temp, "token"), "submitter");
  const id = crypto.randomUUID();
  const running = { id, project: "demo", task: "check", commit: "a".repeat(40), pin: null, worker: "build" };
  const times = { state: "running" as const, created: 1, started: 2, finished: null, exitCode: null, error: null, bytes: 0 };
  const failed = { state: "failed", finished: 3, exitCode: 256 } satisfies Partial<JobDetail>;
  const watch = async (replies: Array<Partial<JobDetail> | 503>, ...flags: Array<string>) => {
    const asked: Array<string | null> = [];
    const hub = createServer((request, response) => {
      asked.push(new URL(request.url ?? "", "http://hub").searchParams.get("after"));
      const reply = replies.length > 1 ? replies.shift() : replies[0];
      response.writeHead(reply === 503 ? 503 : 200, { "content-type": "application/json" });
      response.end(JSON.stringify(reply === 503 ? { error: "Restarting" } : { ...running, ...times, ...reply }));
    });
    hub.listen(0, "127.0.0.1");
    await once(hub, "listening");
    const config = join(temp, "client.json");
    await writeFile(config, JSON.stringify({ url: `http://127.0.0.1:${(hub.address() as AddressInfo).port}`, tokenFile: "token" }));
    const child = spawn(process.execPath, [cli, "--config", config, "watch", id, ...flags], { stdio: ["ignore", "pipe", "pipe"] });
    let stdout = "";
    let stderr = "";
    child.stdout.setEncoding("utf8").on("data", (chunk: string) => (stdout += chunk));
    child.stderr.setEncoding("utf8").on("data", (chunk: string) => (stderr += chunk));
    const [code] = await once(child, "close");
    hub.close();
    return { code, stdout, stderr, asked };
  };
  const summary = `${id} · demo check · failed on build\n`;
  const old = await watch([{ log: "a\nb\n" }, { log: "b\nc\n" }, { log: "x\n", ...failed }]);
  assert.deepEqual(old, { code: 1, stdout: `a\nb\nc\nx\n${summary}`, stderr: "[earlier output trimmed]\n", asked: ["0", "0", "0"] });
  const current = await watch([
    { log: "a\n", logStart: 0, logEnd: 2 },
    503,
    { log: "", logStart: 2, logEnd: 2 },
    { log: "c\n", logStart: 4, logEnd: 6, ...failed },
  ]);
  assert.deepEqual(current, { code: 1, stdout: `a\nc\n${summary}`, stderr: "[earlier output trimmed]\n", asked: ["0", "2", "2", "2"] });

  const watchJson = async (replies: Array<Partial<JobDetail> | 503>) => {
    const { stdout, ...rest } = await watch(replies, "--json");
    return { ...rest, result: JSON.parse(stdout) };
  };
  const past = String(Number.MAX_SAFE_INTEGER);
  const whole = { log: "a\nc\n", logStart: 2, logEnd: 6, ...failed };
  const single = await watchJson([
    { log: "", logStart: 2, logEnd: 2 },
    503,
    { log: "", logStart: 6, logEnd: 6, ...failed },
    503,
    whole,
  ]);
  assert.deepEqual(single, { code: 1, result: { ...running, ...times, ...whole }, stderr: "", asked: [past, past, past, null, null] });
  const kept = { log: "a\nb\n", ...failed };
  const oldSingle = await watchJson([{ log: "a\n" }, kept]);
  assert.deepEqual(oldSingle, { code: 1, result: { ...running, ...times, ...kept }, stderr: "", asked: [past, past, null] });
});
