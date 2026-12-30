import { strict as assert } from "node:assert";
import { mkdtemp, rm } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { DatabaseSync } from "node:sqlite";
import { suite, test, type TestContext } from "node:test";
import { setImmediate } from "node:timers/promises";
import { gunzipSync } from "node:zlib";
import { Schema } from "effect";
import {
  agentHosts,
  hostDetail,
  hubData,
  jobPage,
  minute,
  type Heartbeat,
  type Job,
  type Submission,
} from "../src/contract/index.ts";
import { createApp } from "../src/server/http.ts";
import { openStore } from "../src/server/store.ts";

const commit = "a".repeat(40);
const other = "b".repeat(40);
const sample: Heartbeat["sample"] = {
  os: "linux",
  arch: "arm64",
  system: "Linux",
  chip: "ARM",
  cores: 4,
  cpu: 10,
  memory: 16,
  ram: 50,
  gpu: null,
  cpuTemp: null,
  gpuTemp: null,
  power: null,
  battery: false,
  read: 0,
  write: 0,
  received: null,
  sent: null,
  volume: "/",
  free: 24,
  total: 128,
};
const beat = (head: string, projects = ["demo"], rest: Partial<Heartbeat> = {}): Heartbeat => ({
  slots: 1,
  reserve: 1,
  onBattery: false,
  sample,
  active: [],
  offers: projects.map((project) => ({ project, task: "check", head, timeout: 10 })),
  ...rest,
});
const input = (project = "demo") => ({ project, task: "check", commit, patch: "" });
const succeeded = { state: "succeeded", exitCode: 0, error: null } as const;
// Node streams a request body only in half-duplex mode, which the DOM's RequestInit type does not name.
const halfDuplex = { duplex: "half" };

function hub(t: TestContext, start = 100 * minute + 30_000) {
  const time = { now: start };
  const store = openStore(":memory:", () => time.now);
  t.after(() => store.db.close());
  const app = createApp({ store, html: '<div id="root"></div>' + "dashboard ".repeat(200), proxySecret: "example" });
  const operator = { "X-Rig-Hub-Proxy": "example", "X-Rig-Hub": "operator" };
  const get = (path: string, headers: Record<string, string> = operator) => app.request(path, { headers });
  const post = (path: string, data: unknown, headers: Record<string, string> = operator) =>
    app.request(path, { method: "POST", headers, body: JSON.stringify(data) });
  const enroll = (id: string, projects = ["demo"]) => {
    const token = store.issue("worker", id);
    for (const project of projects) {
      store.approve(id, project, true);
    }
    return token;
  };
  return { time, store, app, get, post, enroll };
}

await test("the fleet averages CPU and memory per minute and leaves a gap where neither was read", async (t) => {
  const { time, store, get, enroll } = hub(t);
  enroll("build");
  const send = (cpu: number | null, ram: number) => {
    const heartbeat = beat(commit);
    store.heartbeat("build", { ...heartbeat, sample: { ...heartbeat.sample, cpu, ram } });
  };
  send(20, 40);
  send(null, 50);
  send(40, 60);
  time.now += 2 * minute;
  send(null, 30);

  const [{ readings }] = Schema.decodeUnknownSync(hubData)(await (await get("/api/fleet")).json()).hosts;
  assert.deepEqual(readings.cpu, [30, null, null]);
  assert.deepEqual(readings.ram, [50, null, 30]);
});

await test("the fleet lists every busy job, the 30 newest queued and finished ones, and counts for the rest", async (t) => {
  const { time, store, get, enroll } = hub(t);
  enroll("build", ["demo", "site"]);
  store.heartbeat("build", beat(commit, ["demo", "site"]));
  const ended: Array<string> = [];
  // Every job of a round is submitted in the same millisecond.
  for (let round = 0; round < 12; round++) {
    for (const project of ["demo", "demo", "site"]) {
      const { id } = store.submit(input(project));
      assert.equal(store.claim("build", crypto.randomUUID())?.id, id);
      store.finish("build", id, ended.length ? succeeded : { state: "failed", exitCode: 1, error: null });
      ended.push(id);
    }
    time.now += 1000;
  }
  const running = store.submit(input());
  assert.equal(store.claim("build", crypto.randomUUID())?.id, running.id);
  for (let renewal = 0; renewal < 2; renewal++) {
    time.now += minute;
    store.heartbeat("build", beat(commit, ["demo", "site"], { active: [running.id] }));
  }
  const waiting = store.submit(input("site"));

  const fleet = Schema.decodeUnknownSync(hubData)(await (await get("/api/fleet")).json());
  const newest = [waiting.id, running.id, ...ended.toReversed()];
  assert.deepEqual(
    fleet.jobs.map((job) => job.id),
    newest.slice(0, 32),
  );
  assert.deepEqual(fleet.jobStats?.finishedByProject, [
    { project: "demo", count: 24 },
    { project: "site", count: 12 },
  ]);
  assert.equal(fleet.jobStats?.failed, 1);
  assert.equal(fleet.jobStats?.running.length, 60);
  assert.deepEqual(fleet.jobStats?.running.slice(-4), [0, 1, 1, 1]);
  assert.deepEqual(fleet.jobStats?.queued.slice(-4), [0, 0, 0, 1]);

  const pages = async (query: string) => {
    const seen: Array<Job> = [];
    for (let cursor: string | null = "", requests = 0; cursor !== null; requests++) {
      assert.ok(requests < 5);
      const response = await get(`/api/jobs?${query}${cursor && `&cursor=${cursor}`}`);
      const page = Schema.decodeUnknownSync(jobPage)(await response.json());
      assert.ok(page.jobs.length <= 30);
      assert.ok(page.jobs.every((job) => !("log" in job) && !("patch" in job)));
      seen.push(...page.jobs);
      cursor = page.nextCursor;
    }
    return seen.map((job) => job.id);
  };
  assert.deepEqual(await pages("section=All"), newest);
  assert.deepEqual(await pages("section=Finished"), ended.toReversed());
  assert.deepEqual(await pages("section=Failed"), [ended[0]]);
  assert.deepEqual(await pages("section=Running"), [running.id]);
  assert.deepEqual(await pages("section=Queued&project=site"), [waiting.id]);
  assert.deepEqual(
    await pages("project=site"),
    [waiting.id, ...ended.filter((_, i) => i % 3 === 2).toReversed()],
  );
  assert.equal((await get("/api/jobs?cursor=first")).status, 400);
  assert.equal((await get("/api/jobs?section=Lost")).status, 400);
  assert.equal((await get("/api/jobs", {})).status, 403);
  const submitter = { authorization: `Bearer ${store.issue("submitter", "tester")}` };
  assert.equal((await get("/api/jobs", submitter)).status, 403);
  assert.equal((await get("/api/submit/jobs", submitter)).status, 200);

  for (let i = 0; i < 40; i++) {
    store.submit({ ...input(), pin: i % 2 ? "build" : undefined });
  }
  const backlog = Schema.decodeUnknownSync(hubData)(await (await get("/api/fleet")).json());
  assert.equal(backlog.jobStats?.queued.at(-1), 41);
  assert.equal(backlog.jobs.filter((job) => job.state === "queued").length, 30);
  assert.equal(backlog.jobs.filter((job) => job.state === "queued" && job.pin).length, 15);
  assert.ok(backlog.jobs.some((job) => job.id === running.id));
  assert.deepEqual(backlog.jobStats?.queuedByProject, [
    { project: "demo", count: 40, pinned: 20, pins: ["build"] },
    { project: "site", count: 1, pinned: 0, pins: [] },
  ]);
});

await test("the fleet still reports the live queue when the clock steps back between submission and claim", async (t) => {
  const { time, store, get, enroll } = hub(t);
  enroll("build");
  store.heartbeat("build", beat(commit, ["demo"], { slots: 2 }));
  const jobs = [store.submit(input()), store.submit(input()), store.submit(input())];
  time.now -= minute;
  for (const job of jobs.slice(0, 2)) {
    assert.equal(store.claim("build", crypto.randomUUID())?.id, job.id);
  }
  const fleet = Schema.decodeUnknownSync(hubData)(await (await get("/api/fleet")).json());
  assert.deepEqual(fleet.jobStats?.queued.slice(-2), [0, 1]);
  assert.deepEqual(fleet.jobStats?.running.slice(-2), [0, 2]);
});

await test("a reader of the job history chooses how many jobs one reply carries, up to 300", async (t) => {
  const { time, store, get, enroll } = hub(t);
  enroll("build");
  store.heartbeat("build", beat(commit));
  const ended: Array<string> = [];
  // Three jobs share each millisecond, so a limit can fall between jobs submitted at the same time.
  for (let i = 0; i < 100; i++) {
    const { id } = store.submit(input());
    assert.equal(store.claim("build", crypto.randomUUID())?.id, id);
    store.finish("build", id, succeeded);
    ended.unshift(id);
    time.now += i % 3 === 2 ? 1 : 0;
  }
  const submitter = { authorization: `Bearer ${store.issue("submitter", "tester")}` };
  for (const [path, headers] of [["/api/jobs"], ["/api/submit/jobs", submitter]] as const) {
    const read = async (query: string) => {
      const response = await get(`${path}?section=Finished${query}`, headers);
      assert.equal(response.status, 200);
      const { jobs, nextCursor } = Schema.decodeUnknownSync(jobPage)(await response.json());
      return { ids: jobs.map((job) => job.id), nextCursor };
    };
    const follow = async (query: string) => {
      const sizes: Array<number> = [];
      const seen: Array<string> = [];
      for (let cursor: string | null = ""; cursor !== null; ) {
        assert.ok(sizes.length < 10);
        const page = await read(`${query}${cursor && `&cursor=${cursor}`}`);
        sizes.push(page.ids.length);
        seen.push(...page.ids);
        cursor = page.nextCursor;
      }
      return { sizes, seen };
    };
    assert.deepEqual(await follow(""), { sizes: [30, 30, 30, 10], seen: ended });
    assert.deepEqual(await follow("&limit=45"), { sizes: [45, 45, 10], seen: ended });
    assert.deepEqual(await read("&limit=300"), { ids: ended, nextCursor: null });
    assert.deepEqual(await read("&limit=100"), { ids: ended, nextCursor: null });
    assert.deepEqual((await read("&limit=1")).ids, ended.slice(0, 1));
    for (const limit of ["0", "301", "-1", "1.5", "abc", ""]) {
      assert.equal((await get(`${path}?limit=${limit}`, headers)).status, 400, `limit=${limit}`);
    }
  }
});

await test("a held worker at the exact revision does not keep a job from another worker", (t) => {
  const { store, enroll } = hub(t);
  for (const id of ["exact", "stale"]) {
    enroll(id);
  }
  store.heartbeat("exact", beat(commit));
  store.heartbeat("stale", beat(other));
  const first = store.submit(input());
  assert.equal(store.claim("stale", crypto.randomUUID()), null);
  assert.equal(store.claim("exact", crypto.randomUUID())?.id, first.id);

  const busy = store.submit(input());
  assert.equal(store.claim("stale", crypto.randomUUID()), null, "a worker with the revision is only busy");
  store.heartbeat("exact", beat(commit, ["demo"], { active: [first.id], sample: { ...sample, free: 0 } }));
  const pinned = store.submit({ ...input(), pin: "exact" });
  assert.equal(store.claim("stale", crypto.randomUUID())?.id, busy.id);
  store.finish("stale", busy.id, succeeded);
  assert.equal(store.claim("stale", crypto.randomUUID()), null);
  assert.equal(store.getJob(pinned.id).state, "queued");
});

await test("a worker takes the earliest queued job that belongs to it, not the earliest in the queue", (t) => {
  const { store, enroll } = hub(t);
  for (const id of ["ahead", "behind"]) {
    enroll(id);
  }
  const twice = [...beat(commit).offers, ...beat(other).offers];
  store.heartbeat("ahead", beat(commit, ["demo"], { offers: twice }));
  store.heartbeat("behind", beat(other));
  const submit = (revision: string, pin?: string) => store.submit({ ...input(), commit: revision, pin }).id;
  const theirs = submit(commit);
  // A worker's first eligible job can be hundreds of rows into the queue.
  for (let i = 1; i < 300; i++) {
    submit(commit);
  }
  const pinned = submit(commit, "behind");
  const mine = submit(other);
  const unknown = submit("c".repeat(40));

  assert.equal(store.claim("behind", crypto.randomUUID())?.id, pinned, "a pin outweighs the other worker's revision");
  store.finish("behind", pinned, succeeded);
  assert.equal(store.claim("behind", crypto.randomUUID())?.id, mine, "only the first of the other worker's two offers counts");
  store.finish("behind", mine, succeeded);
  assert.equal(store.claim("behind", crypto.randomUUID()), null, "no worker has the last revision, so the first idle one takes it");
  assert.equal(store.claim("ahead", crypto.randomUUID())?.id, theirs);
  store.heartbeat("ahead", beat(commit, ["demo"], { active: [theirs] }));
  assert.equal(store.claim("behind", crypto.randomUUID())?.id, unknown);
});

function checkQueue(t: TestContext, seed: number) {
  const { store, enroll, time } = hub(t);
  const pick = <T>(values: ReadonlyArray<T>) => {
    seed = (Math.imul(seed, 1_664_525) + 1_013_904_223) >>> 0;
    return values[(seed >>> 8) % values.length];
  };
  const workers = ["c", "b", "a"].map((id) => {
    enroll(id, ["demo", "site"]);
    // Always offer one job in common. A repeated offer can disagree with the first.
    const recipes = [["demo", "check"], ["demo", "ship"], ["site", "check"], ["demo", "check"]];
    const offers = recipes.flatMap(([project, task], i) => {
      if (i > 0 && pick([true, false, false])) {
        return [];
      }
      return [{ project, task, head: pick([commit, other]), fetch: pick([true, false]), timeout: 10 }];
    });
    const slots = pick([1, 2, 3, 4]);
    const cpu = pick([10, 10, 80, null]);
    const info = beat(commit, [], { offers, slots, sample: { ...sample, cpu } });
    store.heartbeat(id, info);
    const running: Array<string> = [];
    return { id, info, slots, cpu: cpu ?? 100, running };
  });
  const jobs = Array.from({ length: 16 }, (_, index) => {
    time.now += pick([0, 0, 1]);
    const worker = pick(workers);
    const { project, task } = pick(worker.info.offers);
    const pin = pick([worker.id, undefined, undefined]);
    const job = { project, task, pin, commit: pick([commit, other, "c".repeat(40)]), patch: "" };
    return { ...job, index, id: store.submit(job).id };
  });
  const queue = [...jobs];
  let reserved: string | undefined = pick(workers).id;
  store.reserve(reserved, true);

  const match = (worker: (typeof workers)[number], job: Submission) =>
    (!job.pin || job.pin === worker.id) &&
    worker.info.offers.find((o) => o.project === job.project && o.task === job.task);

  // A full worker can make a job wait for its revision. A reserved worker cannot.
  function winner(job: Submission) {
    const offers = workers.flatMap((worker) => {
      const offer = match(worker, job);
      return offer && worker.id !== reserved ? [{ ...worker, ...offer }] : [];
    });
    const free = offers
      .filter((o) => o.running.length < o.slots)
      .sort(
        (a, b) =>
          a.running.length * b.slots - b.running.length * a.slots ||
          a.cpu - b.cpu ||
          b.slots - a.slots ||
          a.id.localeCompare(b.id, "en"),
      );
    return (
      free.find((o) => o.head === job.commit)?.id ??
      free.find((o) => o.fetch)?.id ??
      (offers.some((o) => o.head === job.commit || o.fetch) ? undefined : free[0]?.id)
    );
  }

  while (queue.length) {
    const before = queue.length;
    const claim = store.claimBatch();
    let remaining;
    do {
      remaining = queue.length;
      for (const { id, running } of workers) {
        const context = `job index for worker ${id} with ${queue.length} jobs left`;
        const expected = queue.find((job) => winner(job) === id);
        const request = crypto.randomUUID();
        const actual = claim(id, request);
        assert.equal(actual && jobs.findIndex((job) => job.id === actual.id), expected?.index ?? null, context);
        if (!expected) {
          continue;
        }
        assert.deepEqual(store.claim(id, request), actual, context);
        running.push(expected.id);
        queue.splice(queue.indexOf(expected), 1);
      }
    } while (queue.length < remaining);
    for (const worker of workers) {
      for (const id of worker.running) {
        store.finish(worker.id, id, succeeded);
      }
      worker.running.length = 0;
      const { queued } = store.heartbeat(worker.id, worker.info);
      assert.equal(queued, queue.some((job) => match(worker, job)), `queue hint for ${worker.id}`);
    }
    if (reserved) {
      store.reserve(reserved, false);
      reserved = undefined;
    } else {
      assert.ok(queue.length < before, "all workers were free but no job started");
    }
  }
}

await suite("each worker takes its earliest eligible job as slots and reservations change", () => {
  for (let seed = 1; seed <= 20; seed++) {
    void test(`queue seed ${seed}`, (t) => checkQueue(t, seed));
  }
});

await test("a claim that fills a worker's last slot lets waiting workers take the next jobs", async (t) => {
  const { store, post, enroll } = hub(t);
  const worker = (id: string) => {
    const authorization = `Bearer ${enroll(id)}`;
    store.heartbeat(id, beat(commit));
    return async () => (await post("/api/worker/claim", { requestId: crypto.randomUUID(), wait: 1 }, { authorization })).json();
  };
  const a = worker("a");
  const b = worker("b");
  const c = worker("c");
  const jobs = [store.submit(input()), store.submit(input()), store.submit(input())];
  const third = c();
  const second = b();
  await setImmediate();
  assert.deepEqual(await Promise.all([a(), second, third]), jobs.map(({ id }) => ({ ...input(), id })));
});

await test("a repeated claim receives the same job until the worker acknowledges it", async (t) => {
  const { time, store, post, enroll } = hub(t);
  const worker = { authorization: `Bearer ${enroll("build")}` };
  store.heartbeat("build", beat(commit, ["demo"], { slots: 4 }));
  const patch = Buffer.from("diff").toString("base64");
  const first = store.submit({ ...input(), patch });
  const second = store.submit(input());
  const third = store.submit(input());
  const claim = async (data: unknown) => (await post("/api/worker/claim", data, worker)).json();
  const requestId = crypto.randomUUID();

  assert.deepEqual(await claim({ requestId }), { ...input(), id: first.id, patch });
  assert.deepEqual(await claim({ requestId }), { ...input(), id: first.id, patch });
  assert.deepEqual(store.runners()[0].used, 1);
  assert.equal(store.getJob(second.id).state, "queued");

  assert.deepEqual(store.heartbeat("build", beat(commit, ["demo"], { slots: 4, active: [first.id] })).cancel, []);
  assert.equal(await Promise.race([claim({ requestId, wait: 1 }), setImmediate("still waiting")]), null);
  assert.equal(store.getJob(second.id).state, "queued");
  assert.equal(store.db.prepare("SELECT patch FROM jobs WHERE id=?").get(first.id)?.patch, null);

  assert.equal((await claim({ requestId: crypto.randomUUID() })).id, second.id);
  assert.equal((await post("/api/worker/claim", { requestId: "again" }, worker)).status, 400);

  const lost = crypto.randomUUID();
  assert.equal((await claim({ requestId: lost })).id, third.id);
  time.now += 100_000;
  store.heartbeat("build", beat(commit, ["demo"], { slots: 4 }));
  const next = store.submit(input());
  assert.equal(await claim({ requestId: lost }), null);
  assert.equal(store.getJob(third.id).state, "lost");
  assert.equal(store.getJob(next.id).state, "queued");
  assert.equal((await claim({ requestId: crypto.randomUUID() })).id, next.id);
});

await test("a request whose body arrives after its token was revoked is refused, though the ID was enrolled again", async (t) => {
  const { store, app, enroll } = hub(t);
  const hold = async (path: string, token: string, data: unknown) => {
    const text = new TextEncoder().encode(JSON.stringify(data));
    const body = new TransformStream<Uint8Array, Uint8Array>();
    const reply = app.request(path, {
      method: "POST",
      headers: { authorization: `Bearer ${token}`, "Content-Length": String(text.length) },
      body: body.readable,
      ...halfDuplex,
    });
    await setImmediate();
    return async () => {
      const writer = body.writable.getWriter();
      void writer.write(text);
      void writer.close();
      return (await reply).status;
    };
  };
  const worker = enroll("build");
  store.heartbeat("build", beat(commit));
  const job = store.submit({ ...input(), patch: Buffer.from("diff").toString("base64") });
  const claim = await hold("/api/worker/claim", worker, { requestId: crypto.randomUUID() });
  const submitter = store.issue("submitter", "agent");
  const submit = await hold("/api/submit/jobs", submitter, input());

  store.revoke("worker", "build");
  enroll("build");
  store.heartbeat("build", beat(commit));
  store.revoke("submitter", "agent");
  store.issue("submitter", "agent");
  assert.deepEqual([await claim(), await submit()], [401, 401]);
  assert.equal(store.getJob(job.id).state, "queued");
  assert.equal(store.db.prepare("SELECT count(*) AS jobs FROM jobs").get()?.jobs, 1);
});

await test("revoking a named token leaves one issued since for the same ID alone", (t) => {
  const { store, enroll } = hub(t);
  const old = enroll("build");
  store.revoke("worker", "build");
  const current = enroll("build");
  assert.throws(() => store.revoke("worker", "build", old), /already revoked/);
  assert.equal(store.identify(current)?.id, "build");
  store.heartbeat("build", beat(commit));
  store.submit(input());
  store.revoke("worker", "build", current);
  assert.equal(store.identify(current), undefined);
});

await test("a job sent in place of a queued one cancels it, unless the new one is refused or a worker took the old one", (t) => {
  const { store, enroll } = hub(t);
  enroll("build");
  store.heartbeat("build", beat(commit));
  const pinned = store.submit({ ...input(), pin: "build" });
  assert.throws(() => store.submit({ ...input("other"), replaces: pinned.id }), /No worker advertises/);
  assert.equal(store.getJob(pinned.id).state, "queued");

  const moved = store.submit({ ...input(), replaces: pinned.id });
  assert.deepEqual([store.getJob(pinned.id).state, moved.state], ["cancelled", "queued"]);
  assert.throws(() => store.submit({ ...input(), replaces: pinned.id }), /no longer waits/);

  assert.equal(store.claim("build", crypto.randomUUID())?.id, moved.id);
  assert.throws(() => store.submit({ ...input(), replaces: moved.id }), /no longer waits/);
  assert.equal(store.getJob(moved.id).state, "running");
  assert.equal(store.db.prepare("SELECT count(*) AS jobs FROM jobs").get()?.jobs, 2);
});

await test("a claim repeated after its job was cancelled delivers nothing and takes no other job", (t) => {
  const { store, enroll } = hub(t);
  enroll("build");
  const alive = (active: Array<string> = []) => store.heartbeat("build", beat(commit, ["demo"], { slots: 4, active }));
  alive();
  const unread = store.submit(input());
  const acknowledged = store.submit(input());

  const first = crypto.randomUUID();
  assert.equal(store.claim("build", first)?.id, unread.id);
  assert.equal(store.cancel(unread.id).state, "cancelling");
  assert.equal(store.claim("build", first), null);
  assert.equal(store.getJob(unread.id).state, "cancelled");
  assert.equal(store.getJob(acknowledged.id).state, "queued");
  assert.deepEqual(alive([unread.id]).cancel, [unread.id]);

  const second = crypto.randomUUID();
  assert.equal(store.claim("build", second)?.id, acknowledged.id);
  assert.deepEqual(alive([acknowledged.id]).cancel, []);
  store.cancel(acknowledged.id);
  assert.equal(store.claim("build", second), null);
  assert.equal(store.getJob(acknowledged.id).state, "cancelling");
  assert.deepEqual(alive([acknowledged.id]).cancel, [acknowledged.id]);
  store.finish("build", acknowledged.id, { state: "cancelled", exitCode: -1, error: "Cancelled" });
  const waiting = store.submit(input());
  assert.equal(store.claim("build", second), null);
  assert.equal(store.getJob(acknowledged.id).exitCode, -1);
  assert.equal(store.getJob(waiting.id).state, "queued");
});

await test("an operator chooses a worker's badge without changing its identity", async (t) => {
  const { store, get, post } = hub(t);
  const registered = await post("/api/clients", { id: ".atlas", kind: "worker", badge: { icon: 3, color: 9 } });
  assert.equal(registered.status, 201);
  const { token } = await registered.json();
  const badge = async () => Schema.decodeUnknownSync(hubData)(await (await get("/api/fleet")).json()).hosts[0].badge;
  assert.deepEqual(await badge(), { icon: 3, color: 9 });

  assert.equal((await post("/api/badge", { id: ".atlas", badge: { icon: 0, color: 1 } })).status, 204);
  assert.deepEqual(await badge(), { icon: 0, color: 1 });
  assert.equal((await post("/api/badge", { id: ".atlas", badge: null })).status, 204);
  assert.equal(await badge(), undefined);
  assert.deepEqual(store.identify(token), { id: ".atlas", kind: "worker" });

  assert.equal((await post("/api/badge", { id: ".atlas", badge: { icon: 10, color: 1 } })).status, 400);
  assert.equal((await post("/api/badge", { id: "nobody", badge: null })).status, 404);
  const submitter = { id: "cli", kind: "submitter", badge: { icon: 1, color: 1 } };
  assert.equal((await post("/api/clients", submitter)).status, 400);
  const worker = { authorization: `Bearer ${token}` };
  assert.equal((await post("/api/badge", { id: ".atlas", badge: null }, worker)).status, 403);
});

await test("the dashboard is served compressed to a browser that accepts gzip", async (t) => {
  const { get } = hub(t);
  const proxy = { "X-Rig-Hub-Proxy": "example" };
  const plain = await get("/", proxy);
  const html = await plain.text();
  assert.equal(plain.headers.get("Content-Encoding"), null);
  assert.match(html, /data-trial="false" data-pilot="false" id="root"/);
  const response = await get("/", { ...proxy, "Accept-Encoding": "br;q=1, gzip;q=0.8" });
  assert.equal(response.headers.get("Content-Encoding"), "gzip");
  assert.equal(response.headers.get("Vary"), "Accept-Encoding");
  assert.match(response.headers.get("Content-Type") ?? "", /^text\/html/);
  const packed = Buffer.from(await response.arrayBuffer());
  assert.ok(packed.length < html.length / 2);
  assert.equal(gunzipSync(packed).toString(), html);
  assert.equal((await get("/", { ...proxy, "Accept-Encoding": "gzip;q=0" })).headers.get("Content-Encoding"), null);
  assert.equal((await get("/", { "Accept-Encoding": "gzip" })).status, 403);
});

await test("operator replies are compressed, while worker replies and new tokens are not", async (t) => {
  const { get, post, enroll } = hub(t);
  const token = enroll("atlas");
  const gzip = { "X-Rig-Hub-Proxy": "example", "X-Rig-Hub": "operator", "Accept-Encoding": "gzip" };
  const fleet = await get("/api/fleet", gzip);
  assert.equal(fleet.headers.get("Content-Encoding"), "gzip");
  const unpacked = JSON.parse(gunzipSync(Buffer.from(await fleet.arrayBuffer())).toString());
  assert.equal(Schema.decodeUnknownSync(hubData)(unpacked).hosts[0].id, "atlas");
  const issued = await post("/api/clients", { id: "haven", kind: "worker" }, gzip);
  assert.deepEqual([issued.status, issued.headers.get("Content-Encoding")], [201, null]);
  const worker = { authorization: `Bearer ${token}`, "Accept-Encoding": "gzip" };
  const reply = await post("/api/worker/heartbeat", beat(commit), worker);
  assert.deepEqual([reply.status, reply.headers.get("Content-Encoding")], [200, null]);
});

const uncollected = (schema_version: number, aqt_rig_version: string, id = "atlas") => ({
  schema_version,
  machine: { id, aqt_rig_version },
  error: "Cannot read saved state",
});

await test("a rejected report explains itself on its own worker until a report is accepted or the worker is revoked", async (t) => {
  const dir = await mkdtemp(join(tmpdir(), "rig-rejection-"));
  t.after(() => rm(dir, { recursive: true, force: true }));
  const file = join(dir, "hub.sqlite");
  const time = { now: 5 * minute };
  let store = openStore(file, () => time.now);
  t.after(() => store.db.close());
  const token = store.issue("worker", "atlas");
  store.issue("worker", "haven");
  const app = () => createApp({ store, html: "", proxySecret: "example" });
  const send = (data: unknown, headers: Record<string, string> = {}) => {
    const body = typeof data === "string" ? data : JSON.stringify(data);
    return app().request("/api/worker/report", {
      method: "POST",
      headers: {
        authorization: `Bearer ${token}`,
        "Content-Length": String(Buffer.byteLength(body)),
        "X-Aqt-Rig-Event": "sync",
        "X-Aqt-Rig-Source": "scheduled",
        ...headers,
      },
      body,
    });
  };
  const operator = { headers: { "X-Rig-Hub-Proxy": "example", "X-Rig-Hub": "operator" } };
  const fleet = async () => {
    const text = await (await app().request("/api/fleet", operator)).text();
    return { text, data: Schema.decodeUnknownSync(hubData)(JSON.parse(text)) };
  };
  const host = async (id: string) => (await fleet()).data.hosts.find((entry) => entry.id === id);
  const history = async (id: string) =>
    Schema.decodeUnknownSync(hostDetail)(await (await app().request(`/api/hosts/${id}`, operator)).json()).history;

  assert.equal((await send(uncollected(8, "0.6.1"))).status, 204);
  store.heartbeat("atlas", beat(commit));
  const accepted = await host("atlas");
  assert.equal((await fleet()).data.reportSchema, 8);

  time.now += minute;
  const older = await send(uncollected(7, "0.5.0 (commit 8843ef25)"));
  assert.equal(older.status, 400);
  assert.deepEqual(await older.json(), {
    error: "This hub reads report schema 8, not 7. Run an aqt-rig release that sends schema 8.",
  });
  time.now += minute;
  store.heartbeat("atlas", beat(commit));
  store.db.close();
  store = openStore(file, () => time.now);
  const rejected = await host("atlas");
  assert.deepEqual(rejected?.reportRejection, { at: 6 * minute, reason: "schema", schema: 7, version: "0.5.0" });
  assert.deepEqual(rejected?.rig, accepted?.rig);
  assert.deepEqual(rejected?.lastReport, accepted?.lastReport);
  assert.equal(rejected?.interval, accepted?.interval);
  assert.equal(rejected?.seen, 7 * minute);

  const secret = "ghp_leaked-credential";
  const cases = [
    [{ ...uncollected(8, "0.6.1"), token: secret }, {}, 400, { reason: "body", schema: 8, version: "0.6.1" }],
    [uncollected(9, "v0.7.0 (commit 69b2a147, built 2026-12-01T10:00:00Z)"), {}, 400, { reason: "schema", schema: 9, version: "v0.7.0" }],
    [uncollected(7, `0.6.0 (commit 69b2a147) ${secret}`), {}, 400, { reason: "schema", schema: 7 }],
    ["{ not json", {}, 400, { reason: "body" }],
    [uncollected(8, "0.6.1"), { "X-Aqt-Rig-Event": secret }, 400, { reason: "headers", schema: 8, version: "0.6.1" }],
    [uncollected(8, "0.6.1", "intruder"), {}, 403, { reason: "identity" }],
    [uncollected(7, "0.5.0", "haven"), {}, 400, { reason: "schema" }],
  ] as const;
  for (const [body, headers, status, expected] of cases) {
    const response = await send(body, headers);
    assert.equal(response.status, status);
    assert.ok(!(await response.text()).includes(secret));
    const { text, data } = await fleet();
    assert.deepEqual(data.hosts.find((entry) => entry.id === "atlas")?.reportRejection, {
      at: 7 * minute,
      ...expected,
    });
    assert.equal(data.hosts.find((entry) => entry.id === "haven")?.reportRejection, undefined);
    assert.ok(!text.includes(secret) && !text.includes("intruder"));
  }

  assert.deepEqual(await (await send(uncollected(9, "0.7.0"))).json(), {
    error: "This hub reads report schema 8, not 9. Run an Argus build that reads schema 9.",
  });
  store.db.exec("CREATE TRIGGER full BEFORE INSERT ON reports BEGIN SELECT RAISE(FAIL, 'disk full'); END");
  assert.throws(() => store.report(uncollected(8, "0.6.1"), "sync", "scheduled"), /disk full/);
  store.db.exec("DROP TRIGGER full");
  assert.equal((await host("atlas"))?.reportRejection?.schema, 9);
  assert.equal((await history("atlas")).length, 1);

  assert.equal((await send(uncollected(8, "0.6.1"))).status, 204);
  assert.equal((await host("atlas"))?.reportRejection, undefined);
  assert.equal((await history("atlas")).length, 2);
  assert.equal((await send(uncollected(7, "0.5.0"))).status, 400);
  const pending = [send(uncollected(7, "0.5.0")), send(uncollected(8, "0.6.1"))];
  store.revoke("worker", "atlas");
  store.issue("worker", "atlas");
  assert.deepEqual((await Promise.all(pending)).map((reply) => reply.status), [401, 401]);
  assert.equal((await host("atlas"))?.reportRejection, undefined);
  assert.equal((await history("atlas")).length, 2);
});

await test("a report is limited to 512 KiB and its event keeps at most 300 characters of its message", async (t) => {
  const { store, app, get } = hub(t);
  const token = store.issue("worker", "atlas");
  const send = (body: string | ReadableStream, length?: number) =>
    app.request("/api/worker/report", {
      method: "POST",
      headers: {
        authorization: `Bearer ${token}`,
        "X-Aqt-Rig-Event": "sync",
        "X-Aqt-Rig-Source": "scheduled",
        ...(length !== undefined && { "Content-Length": String(length) }),
      },
      body,
      ...halfDuplex,
    });
  const host = async () => Schema.decodeUnknownSync(hubData)(await (await get("/api/fleet")).json()).hosts[0];
  const history = async () => Schema.decodeUnknownSync(hostDetail)(await (await get("/api/hosts/atlas")).json()).history;

  const long = JSON.stringify({ ...uncollected(8, "0.6.1"), error: "x".repeat(400_000) });
  assert.equal((await send(long, long.length)).status, 204);
  const summary = (await host()).lastReport?.summary ?? "";
  assert.equal(summary.length, 300);
  assert.ok(summary.startsWith("xxx") && summary.endsWith("…"));

  const huge = JSON.stringify({ ...uncollected(8, "0.6.1"), error: "x".repeat(512 * 1024) });
  const refused = await send(huge, huge.length);
  assert.deepEqual([refused.status, await refused.json()], [413, { error: "A report is limited to 512 KiB" }]);
  const chunked = new Blob([huge]).stream();
  assert.equal((await send(chunked)).status, 413);
  assert.equal((await history()).length, 1);
  assert.equal((await host()).reportRejection, undefined);
});

await test("an oversized request and an unknown API route answer with a JSON error", async (t) => {
  const { store, app, get, post } = hub(t);
  const worker = { authorization: `Bearer ${store.issue("worker", "atlas")}` };
  const huge = "x".repeat(8 * 1024 * 1024 + 1);
  const replies = [
    await app.request("/api/worker/heartbeat", {
      method: "POST",
      headers: { ...worker, "Content-Length": String(huge.length) },
      body: huge,
    }),
    await post("/api/worker/nope", {}, worker),
    await get("/api/nope"),
  ];
  assert.deepEqual(await Promise.all(replies.map(async (reply) => [reply.status, await reply.json()])), [
    [413, { error: "A request is limited to 8 MiB" }],
    [404, { error: "Not found" }],
    [404, { error: "Not found" }],
  ]);
  const page = await get("/nope");
  assert.deepEqual([page.status, await page.text()], [404, "404 Not Found"]);
});

type Health = { verdict: string; findings: Array<{ severity?: string; code: string; message: string }> | null };
const status = (id: string, health: Health, timer = "on") => ({
  schema_version: 8,
  machine: { id, aqt_rig_version: "0.9.0", profile: "lin", os: "linux" },
  sync: { state: "ok", last_attempt_at: null },
  apply: { state: "ok", head: commit },
  timer: { state: timer },
  upgrade: { state: "ok" },
  skills: { agents: null },
  health,
});
// A body as the hub stored it, which may predate the current schema. Only the fields the poll reads are set.
const keep = (store: ReturnType<typeof hub>["store"], id: string, at: number, body: ReturnType<typeof status>) =>
  store.db
    .prepare("INSERT INTO reports (id, event, body) VALUES (?,?,?)")
    .run(id, JSON.stringify({ at, event: "sync", source: "scheduled", verdict: "ok", summary: "", head: "" }), JSON.stringify(body));
const polled = async (get: ReturnType<typeof hub>["get"]) =>
  Schema.decodeUnknownSync(hubData)(await (await get("/api/fleet")).json()).hosts;

await test("a Rig finding keeps its own severity next to a different verdict", async (t) => {
  const { time, store, get, enroll } = hub(t);
  enroll("atlas");
  store.heartbeat("atlas", beat(commit));
  const findings = [
    { severity: "attention", code: "timer-off", message: "The timer is off." },
    { code: "linger-off", message: "A report from before severities." },
    { severity: "failing", code: "sync-stopped", message: "The sync stopped on a conflict." },
  ];
  keep(store, "atlas", time.now, status("atlas", { verdict: "failing", findings }));
  const [atlas] = await polled(get);
  assert.ok(atlas.rig && !("failed" in atlas.rig));
  assert.equal(atlas.rig.verdict, "failing");
  assert.deepEqual(
    atlas.findings.map((f) => [f.source, f.code, f.severity, f.message]),
    [
      ["rig", "sync-stopped", "failing", "The sync stopped on a conflict."],
      ["rig", "timer-off", "attention", "The timer is off."],
      ["rig", "linger-off", "attention", "A report from before severities."],
    ],
  );
});

await test("an offline machine whose report is also overdue has one finding", async (t) => {
  const { time, store, get, enroll } = hub(t);
  for (const id of ["atlas", "haven"]) {
    enroll(id);
    keep(store, id, time.now, status(id, { verdict: "ok", findings: null }));
    store.heartbeat(id, beat(commit));
  }
  const seen = time.now;
  time.now += 3 * 3_600_000;
  store.heartbeat("haven", beat(commit));
  const [atlas, haven] = await polled(get);
  const raised = (host: typeof atlas) => host.findings.map((f) => [f.code, f.severity, f.since]);
  assert.deepEqual(raised(atlas), [["offline", "attention", seen]]);
  assert.deepEqual(raised(haven), [["report-overdue", "attention", seen]]);
});

await test("a rejected report raises report-rejected with the upgrade guide", async (t) => {
  const { time, store, app, get, enroll } = hub(t);
  const token = enroll("atlas");
  const rejected = await app.request("/api/worker/report", {
    method: "POST",
    headers: { authorization: `Bearer ${token}`, "X-Aqt-Rig-Event": "sync", "X-Aqt-Rig-Source": "scheduled" },
    body: JSON.stringify(uncollected(7, "0.5.0")),
  });
  assert.equal(rejected.status, 400);
  store.heartbeat("atlas", beat(commit));
  const [{ findings }] = await polled(get);
  assert.equal(findings.length, 1);
  assert.equal(findings[0]?.source === "hub" && findings[0].code, "report-rejected");
  assert.equal(findings[0]?.severity, "failing");
  assert.equal(findings[0]?.since, time.now);
  assert.equal(findings[0]?.check, "aqt-rig --version");
  assert.match(findings[0]?.guide ?? "", /v0\.6\.0\.md#upgrading-from-050$/);
});

await test("the hub raises status-failed, inventory-failed and disk-below-reserve with their severities", async (t) => {
  const { store, get, enroll } = hub(t);
  enroll("failed");
  enroll("low");
  store.report(uncollected(8, "0.9.0", "failed"), "sync", "scheduled");
  store.heartbeat("failed", beat(commit));
  store.heartbeat("low", beat(commit, [], { reserve: 100, inventoryError: "Could not read agent files." }));
  const raised = (await polled(get)).flatMap((host) =>
    host.findings.flatMap((f) => (f.source === "hub" ? [[f.code, f.severity]] : [])),
  );
  assert.deepEqual(raised, [
    ["status-failed", "failing"],
    ["inventory-failed", "attention"],
    ["disk-below-reserve", "attention"],
  ]);
});

await test("a pending reboot needs attention, and a hub takes heartbeats with and without a field it knows", async (t) => {
  const { get, post, enroll } = hub(t);
  const samples = { current: { ...sample, rebootRequired: true }, older: sample, newer: { ...sample, addedLater: true } };
  for (const [id, reading] of Object.entries(samples)) {
    const worker = { authorization: `Bearer ${enroll(id)}` };
    assert.equal((await post("/api/worker/heartbeat", { ...beat(commit), sample: reading }, worker)).status, 200);
  }
  const raised = (await polled(get)).map((host) => [host.id, host.findings.map((f) => [f.code, f.severity])]);
  assert.deepEqual(raised, [
    ["current", [["reboot-required", "attention"]]],
    ["newer", []],
    ["older", []],
  ]);
});

const inventory = [{ agent: "Claude",instructions: commit, skills: [{ name: "review", hash: other }] }];

await test("a worker's inventory stays until it sends another, and only its digest confirms it", (t) => {
  const { time, store } = hub(t);
  store.issue("worker", "atlas");
  const stored = () => {
    const { info, observed } = store.hosts()[0];
    return { inventory: info?.inventory, error: info?.inventoryError, observed };
  };
  const send = (extra: Partial<Heartbeat>) => {
    time.now += minute;
    return store.heartbeat("atlas", beat(commit, [], extra)).inventoryDigest;
  };
  assert.equal(send({ inventory, inventoryDigest: "a1" }), "a1");
  assert.equal(send({}), undefined);
  assert.equal(stored().observed, time.now - minute);
  assert.equal(send({ inventoryDigest: "a1" }), "a1");
  const confirmed = time.now;
  assert.deepEqual(stored(), { inventory, error: undefined, observed: confirmed });
  send({ inventoryError: "Could not read agent files." });
  assert.equal(send({ inventoryDigest: "b2" }), "a1");
  assert.deepEqual(stored(), { inventory, error: "Could not read agent files.", observed: confirmed });
  send({ inventoryDigest: "a1" });
  assert.deepEqual(stored(), { inventory, error: undefined, observed: time.now });
  send({ inventory: [] });
  assert.equal(send({ inventoryDigest: "a1" }), undefined);
  assert.deepEqual(stored(), { inventory: [], error: undefined, observed: time.now - minute });
});

await test("an inventory the hub refuses keeps the heartbeat and settles its digest until the inventory changes", async (t) => {
  const { time, store, post, enroll } = hub(t);
  const worker = { authorization: `Bearer ${enroll("atlas")}` };
  const blank = [{ ...inventory[0], skills: [{ name: "  ", hash: other }] }];
  const refused = "Invalid inventory.0.skills.0.name: Expected a value with a length of at least 1";
  const send = async (extra: Partial<Heartbeat>) => {
    time.now += minute;
    const reply = await post("/api/worker/heartbeat", beat(commit, [], extra), worker);
    const { observed, info } = store.hosts()[0];
    const seen = store.db.prepare("SELECT seen FROM machines WHERE id='atlas'").get()?.seen;
    assert.deepEqual([reply.status, seen], [200, time.now]);
    return { digest: (await reply.json()).inventoryDigest, observed, inventory: info?.inventory, error: info?.inventoryError };
  };
  const { observed } = await send({ inventory, inventoryDigest: "a1" });
  const held = (digest?: string, error = refused) => ({ digest, observed, inventory: undefined, error });
  assert.deepEqual(await send({ inventory: blank, inventoryDigest: "b2" }), held("b2"));
  assert.deepEqual(await send({}), held(undefined));
  assert.deepEqual(await send({ inventoryDigest: "b2" }), held("b2"));
  assert.deepEqual(await send({ inventory: blank, inventoryDigest: "c3" }), held("c3"));
  const failed = "Could not read agent files.";
  assert.deepEqual(await send({ inventoryError: failed }), held(undefined, failed));
  assert.deepEqual(await send({ inventoryDigest: "c3" }), held(undefined, failed), "the next scan sends the inventory again");
  assert.deepEqual(await send({ inventory, inventoryDigest: "a1" }), { digest: "a1", observed: time.now, inventory, error: undefined });
});

await test("an existing hub keeps each worker's inventory when it moves it out of the heartbeat it rewrites", async (t) => {
  const dir = await mkdtemp(join(tmpdir(), "rig-inventory-"));
  t.after(() => rm(dir, { recursive: true, force: true }));
  const file = join(dir, "hub.sqlite");
  const old = new DatabaseSync(file);
  old.exec(`
    CREATE TABLE clients (id TEXT, kind TEXT, hash TEXT UNIQUE, PRIMARY KEY (id,kind));
    CREATE TABLE machines (
      id TEXT PRIMARY KEY, reserved INTEGER DEFAULT 0, seen INTEGER, info TEXT, observed INTEGER, interval INTEGER DEFAULT 3600,
      badge TEXT, rejection TEXT
    );
    INSERT INTO clients VALUES ('atlas', 'worker', 'digest');
  `);
  const failed = { ...beat(commit), inventory, inventoryError: "Could not read agent files." };
  old.prepare("INSERT INTO machines (id, seen, info, observed) VALUES ('atlas', 1, ?, 1)").run(JSON.stringify(failed));
  old.close();
  const store = openStore(file, () => 2);
  t.after(() => store.db.close());
  store.approve("atlas", "demo", true);
  assert.deepEqual(store.hosts()[0].info, failed);
  assert.deepEqual(store.snapshot().hosts[0].agents, ["Claude"]);
  store.heartbeat("atlas", beat(other));
  assert.deepEqual(store.hosts()[0].info, { ...failed, offers: beat(other).offers });
});

await test("an existing hub names each worker's agents from the inventory it already holds", async (t) => {
  const dir = await mkdtemp(join(tmpdir(), "rig-agents-"));
  t.after(() => rm(dir, { recursive: true, force: true }));
  const file = join(dir, "hub.sqlite");
  const old = new DatabaseSync(file);
  old.exec(`
    CREATE TABLE clients (id TEXT, kind TEXT, hash TEXT UNIQUE, PRIMARY KEY (id,kind));
    CREATE TABLE machines (
      id TEXT PRIMARY KEY, reserved INTEGER DEFAULT 0, seen INTEGER, info TEXT, observed INTEGER, interval INTEGER DEFAULT 3600,
      badge TEXT, rejection TEXT
    );
    CREATE TABLE inventories (id TEXT PRIMARY KEY, inventory TEXT, digest TEXT, error TEXT);
    INSERT INTO clients VALUES ('atlas', 'worker', 'digest');
    INSERT INTO machines (id) VALUES ('atlas');
  `);
  old.prepare("INSERT INTO inventories (id, inventory) VALUES ('atlas', ?)").run(JSON.stringify(inventory));
  old.close();
  const store = openStore(file, () => 2);
  t.after(() => store.db.close());
  assert.deepEqual(store.snapshot().hosts[0].agents, ["Claude"]);
  store.heartbeat("atlas", { ...beat(commit), inventory: [{ ...inventory[0], agent: "Codex" }] });
  assert.deepEqual(store.snapshot().hosts[0].agents, ["Codex"]);
  store.db.prepare("UPDATE inventories SET inventory=?").run(JSON.stringify(inventory));
  const reopened = openStore(file, () => 3);
  t.after(() => reopened.db.close());
  assert.deepEqual(reopened.snapshot().hosts[0].agents, ["Claude"], "an older hub rewrote the inventory alone");
});

await test("the agents reply answers its own tag with 304 and a changed inventory with the new body", async (t) => {
  const { time, store, get, enroll } = hub(t);
  enroll("atlas");
  store.heartbeat("atlas", { ...beat(commit), inventory });
  const gzip = { "X-Rig-Hub-Proxy": "example", "X-Rig-Hub": "operator", "Accept-Encoding": "gzip" };
  const tag = (await get("/api/agents", gzip)).headers.get("ETag") ?? "";
  const unchanged = await get("/api/agents", { ...gzip, "If-None-Match": tag });
  assert.deepEqual([unchanged.status, (await unchanged.arrayBuffer()).byteLength], [304, 0]);
  time.now += minute;
  store.heartbeat("atlas", { ...beat(commit), inventory: [{ ...inventory[0], agent: "Codex" }] });
  const changed = await get("/api/agents", { ...gzip, "If-None-Match": tag });
  assert.equal(changed.status, 200);
  const { hosts } = Schema.decodeUnknownSync(agentHosts)(
    JSON.parse(gunzipSync(Buffer.from(await changed.arrayBuffer())).toString()),
  );
  assert.deepEqual(hosts[0].inventory?.map((held) => held.agent), ["Codex"]);
});

await test("a heartbeat says whether a claim could return a job for one of the worker's offers", (t) => {
  const { store, enroll } = hub(t);
  for (const id of ["atlas", "haven"]) {
    enroll(id, ["demo", "site"]);
  }
  const queued = (id: string, projects: Array<string>) => store.heartbeat(id, beat(commit, projects)).queued;
  assert.equal(queued("atlas", ["demo"]), false);
  assert.equal(queued("haven", ["demo", "site"]), false);
  const pinned = store.submit({ ...input(), pin: "haven" });
  assert.equal(queued("atlas", ["demo"]), false, "the job is pinned to the other worker");
  assert.equal(queued("haven", ["demo", "site"]), true);
  store.cancel(pinned.id);
  store.submit(input("site"));
  assert.equal(queued("atlas", ["demo"]), false, "the worker does not offer the job");
  assert.equal(queued("atlas", ["demo", "site"]), true);
});

await test("a worker gets jobs only for the projects the operator approved for it", async (t) => {
  const { store, post, enroll } = hub(t);
  enroll("trusted");
  const token = enroll("guesser", []);
  const guess = beat(commit, ["demo"], {
    slots: 8,
    offers: [{ project: "demo", task: "check", head: other, timeout: 10, fetch: true }],
  });
  const queued = () => store.heartbeat("guesser", guess).queued;
  store.heartbeat("trusted", beat(other));
  assert.equal(queued(), false);
  const submitter = { authorization: `Bearer ${store.issue("submitter", "agent")}` };
  assert.equal((await post("/api/submit/jobs", { ...input(), pin: "guesser" }, submitter)).status, 422);
  const job = store.submit({ ...input(), patch: Buffer.from("diff").toString("base64") });
  assert.equal(queued(), false, "the reply does not confirm a guessed project");
  assert.equal(store.claim("guesser", crypto.randomUUID()), null);
  assert.deepEqual(store.runners().find((r) => r.worker === "guesser")?.offers, []);
  assert.deepEqual(store.snapshot().hosts.find((h) => h.id === "guesser")?.awaiting, guess.offers);
  assert.equal(store.claim("trusted", crypto.randomUUID())?.id, job.id);

  const approve = (approved: boolean) => post("/api/approve", { id: "guesser", project: "demo", approved });
  assert.equal((await approve(true)).status, 204);
  const next = store.submit(input());
  assert.equal(queued(), true);
  assert.equal(store.claim("guesser", crypto.randomUUID())?.id, next.id);
  assert.deepEqual(store.snapshot().hosts.find((h) => h.id === "guesser")?.approved, ["demo"]);
  assert.equal((await approve(false)).status, 204);
  store.submit(input());
  assert.equal(queued(), false);

  await approve(true);
  store.revoke("worker", "guesser");
  assert.notEqual(store.issue("worker", "guesser"), token);
  assert.equal(queued(), false, "a new enrolment starts without approvals");
  assert.equal((await post("/api/approve", { id: "nobody", project: "demo", approved: true })).status, 404);
});

await test("revoking a worker or withdrawing its project cancels the queued jobs pinned to it and drops their patches", (t) => {
  const { store, enroll } = hub(t);
  enroll("atlas", ["demo", "site"]);
  store.heartbeat("atlas", beat(commit, ["demo", "site"]));
  const patch = Buffer.from("diff").toString("base64");
  const pinned = (project: string) => store.submit({ ...input(project), patch, pin: "atlas" }).id;
  const ended = (id: string) => {
    const { state, error } = store.getJob(id);
    const row = store.db.prepare("SELECT patch FROM jobs WHERE id=?").get(id);
    return { state, error, patch: row?.patch === null ? null : "kept" };
  };
  const demo = pinned("demo");
  const site = pinned("site");
  const anywhere = store.submit({ ...input(), patch }).id;
  store.approve("atlas", "demo", false);
  assert.deepEqual(ended(demo), { state: "cancelled", error: "Project withdrawn from the pinned worker", patch: null });
  assert.deepEqual([ended(site).state, ended(anywhere).state], ["queued", "queued"]);

  store.revoke("worker", "atlas");
  assert.deepEqual(ended(site), { state: "cancelled", error: "Pinned worker revoked", patch: null });
  enroll("atlas", ["demo", "site"]);
  store.heartbeat("atlas", beat(commit, ["demo", "site"]));
  assert.equal(store.claim("atlas", crypto.randomUUID())?.id, anywhere, "the enrolled worker gets only the unpinned job");
  assert.equal(store.claim("atlas", crypto.randomUUID()), null);
});

await test("a queued job ends after a day without a worker, and the sweep removes jobs finished 14 days ago", (t) => {
  const { time, store, enroll } = hub(t);
  enroll("atlas");
  store.heartbeat("atlas", beat(commit));
  const waiting = store.submit({ ...input(), patch: Buffer.from("diff").toString("base64") }).id;
  time.now += 24 * 60 * minute;
  store.sweep();
  assert.equal(store.getJob(waiting).state, "queued");
  time.now += 1;
  store.sweep();
  const { state, error, finished } = store.getJob(waiting);
  assert.deepEqual([state, error, finished], ["cancelled", "No worker took the job within a day", time.now]);
  assert.equal(store.db.prepare("SELECT patch FROM jobs WHERE id=?").get(waiting)?.patch, null);

  time.now += 14 * 24 * 60 * minute;
  store.sweep();
  assert.equal(store.getJob(waiting).state, "cancelled");
  time.now += 1;
  store.sweep();
  assert.throws(() => store.getJob(waiting), /Unknown job/);
});

await test("a cancel that races the end of a command keeps the result the worker reports", (t) => {
  const { store, enroll } = hub(t);
  enroll("build");
  store.heartbeat("build", beat(commit, ["demo"], { slots: 2 }));
  const done = store.submit(input()).id;
  const stopped = store.submit(input()).id;
  store.claim("build", crypto.randomUUID());
  store.claim("build", crypto.randomUUID());
  store.heartbeat("build", beat(commit, ["demo"], { slots: 2, active: [done, stopped] }));
  store.cancel(done);
  store.cancel(stopped);
  const cancelled = { state: "cancelled", exitCode: -1, error: "Cancelled" } as const;
  for (let attempt = 0; attempt < 2; attempt++) {
    store.finish("build", done, succeeded);
    store.finish("build", stopped, cancelled);
  }
  const result = (id: string) => {
    const { state, exitCode, error } = store.getJob(id);
    return { state, exitCode, error };
  };
  assert.deepEqual([result(done), result(stopped)], [succeeded, cancelled]);
});

await test("withdrawing a project ends its unacknowledged jobs and lets acknowledged ones finish", (t) => {
  const { store, enroll } = hub(t);
  enroll("build");
  store.heartbeat("build", beat(commit, ["demo"], { slots: 2 }));
  const patch = Buffer.from("diff").toString("base64");
  const running = store.submit({ ...input(), patch });
  assert.equal(store.claim("build", "first")?.id, running.id);
  assert.deepEqual(store.heartbeat("build", beat(commit, ["demo"], { slots: 2, active: [running.id] })).cancel, []);
  const unread = store.submit({ ...input(), patch });
  assert.equal(store.claim("build", "second")?.id, unread.id);

  store.approve("build", "demo", false);
  assert.equal(store.claim("build", "second"), null, "a repeated claim does not deliver the patch again");
  assert.equal(store.getJob(unread.id).state, "lost");
  const reply = store.heartbeat("build", beat(commit, ["demo"], { slots: 2, active: [running.id, unread.id] }));
  assert.deepEqual(reply.cancel, [unread.id], "a worker that did read the reply stops the job");
  store.finish("build", running.id, succeeded);
  assert.equal(store.getJob(running.id).state, "succeeded");
});

await test("a hub from before approvals leaves every offer waiting and keeps stored approvals", async (t) => {
  const dir = await mkdtemp(join(tmpdir(), "rig-approvals-"));
  t.after(() => rm(dir, { recursive: true, force: true }));
  const file = join(dir, "hub.sqlite");
  const old = openStore(file);
  old.issue("worker", "atlas");
  old.heartbeat("atlas", beat(commit, ["demo", "site"], { slots: 2 }));
  old.approve("atlas", "demo", true);
  const patch = Buffer.from("diff").toString("base64");
  const running = old.submit({ ...input(), patch });
  assert.equal(old.claim("atlas", "first")?.id, running.id);
  old.heartbeat("atlas", beat(commit, ["demo", "site"], { slots: 2, active: [running.id] }));
  const unread = old.submit({ ...input(), patch });
  assert.equal(old.claim("atlas", "second")?.id, unread.id);
  old.db.exec("DROP TABLE approvals");
  old.db.close();
  let store = openStore(file);
  t.after(() => store.db.close());
  assert.equal(store.claim("atlas", "second"), null, "a repeated claim does not deliver an unapproved patch");
  assert.equal(store.getJob(unread.id).state, "lost");
  assert.equal(store.getJob(running.id).state, "running");
  const atlas = () => store.snapshot().hosts.find((h) => h.id === "atlas");
  assert.equal(atlas()?.approved, undefined);
  assert.deepEqual(atlas()?.awaiting?.map((o) => o.project), ["demo", "site"]);
  store.approve("atlas", "site", true);
  store.db.close();
  store = openStore(file);
  assert.deepEqual(atlas()?.approved, ["site"]);
  assert.deepEqual(atlas()?.awaiting?.map((o) => o.project), ["demo"]);
});
