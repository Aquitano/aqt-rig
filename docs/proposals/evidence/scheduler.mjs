import assert from "node:assert/strict";
import { randomUUID } from "node:crypto";
import { join, resolve } from "node:path";
import { pathToFileURL } from "node:url";

const hub = resolve(process.env.RIG_PROBE_HUB ?? join(import.meta.dirname, "../../../hub"));
const { openStore } = await import(pathToFileURL(join(hub, "src/server/store.ts")));
const commit = "a".repeat(40);
const sample = {
  os: "linux", arch: "arm64", system: "Linux", chip: "ARM", cores: 4, cpu: 20,
  memory: 16, ram: 50, gpu: null, cpuTemp: null, gpuTemp: null, power: null, battery: false,
  read: 512, write: 0, received: null, sent: null, volume: "/", free: 24, total: 128,
};
const offers = ["test", "build", "check"].map(task => ({ project: "demo", task, head: commit, timeout: 60 }));
const beat = { slots: 1, reserve: 1, onBattery: false, sample, active: [], offers };
const unrelated = { ...beat, offers: offers.map(offer => ({ ...offer, project: "other" })) };
const submit = { project: "demo", task: "test", commit, patch: "" };
const success = { state: "succeeded", exitCode: 0, error: null };

function measure(action) {
  const values = [];
  for (let i = 0; i < 220; i++) {
    const start = performance.now();
    action(i);
    if (i >= 20) values.push(1000 * (performance.now() - start));
  }
  values.sort((a, b) => a - b);
  return { median_us: Math.round((values[99] + values[100]) / 2), p95_us: Math.round(values[189]) };
}

// Isolate the synchronous queue and storage work. No HTTP, disk flushes, workers or commands.
for (const count of [10, 100, 500]) {
  const store = openStore(":memory:", () => 1_800_000_000_000);
  try {
    const ids = Array.from({ length: count }, (_, i) => "worker-" + String(i).padStart(4, "0"));
    const winner = ids.at(-1);
    for (const id of ids) {
      store.issue("worker", id);
      store.approve(id, "demo", true);
      store.heartbeat(id, id === winner ? { ...beat, sample: { ...sample, cpu: 1 } } : beat);
    }
    const other = i => ids[i % (count - 1)];
    const heartbeat = measure(i => store.heartbeat(other(i), beat));
    const empty = measure(i => assert.equal(store.claim(other(i), randomUUID()), null));
    const job = store.submit(submit);
    const queuedClaim = () => assert.equal(store.claim(ids[0], randomUUID()), null);
    const queued = measure(queuedClaim);
    // Keep the job and three offers per machine, but leave only two candidates.
    for (const id of ids.slice(1, -1)) {
      store.approve(id, "demo", false);
      store.approve(id, "other", true);
      store.heartbeat(id, unrelated);
    }
    const sparse = measure(queuedClaim);
    const request = randomUUID();
    assert.equal(store.claim(winner, request)?.id, job.id);
    assert.equal(store.claim(winner, request)?.id, job.id);
    store.finish(winner, job.id, success);
    for (const id of ids.slice(1, -1)) {
      store.approve(id, "other", false);
      store.approve(id, "demo", true);
      store.heartbeat(id, beat);
    }
    const cycle = measure(() => {
      const job = store.submit(submit);
      assert.equal(store.claim(winner, randomUUID())?.id, job.id);
      store.finish(winner, job.id, success);
    });
    console.log(JSON.stringify({ workers: count, heartbeat, empty, queued, cycle, sparse }));
  } finally {
    store.db.close();
  }
}
