import assert from "node:assert/strict";
import test from "node:test";
import { planUpgrade, type UpgradeTask } from "../src/client/upgrade.ts";
import type { Runner } from "../src/contract/index.ts";

const offer = (task: string, head: string) => ({ project: "aqt-rig", task, head, timeout: 600 });
const worker = (id: string, offers: Runner["offers"], blocked: string | null = null): Runner => ({
  worker: id,
  seen: Date.now(),
  reserved: false,
  blocked,
  used: 0,
  slots: 1,
  offers,
});

const tasks: ReadonlyArray<UpgradeTask> = [
  { phase: "sync", task: "sync" },
  { phase: "tools", task: "upgrade" },
];

await test("upgrade planning preserves each worker's advertised revision and phase order", () => {
  const jobs = planUpgrade(
    [worker("laptop", [offer("sync", "a".repeat(40),), offer("upgrade", "b".repeat(40))]), worker("server", [offer("sync", "c".repeat(40)), offer("upgrade", "d".repeat(40))])],
    { project: "aqt-rig", tasks, pins: [] },
  );
  assert.deepEqual(
    jobs.map(({ phase, worker: id, commit }) => [phase, id, commit]),
    [
      ["sync", "laptop", "a".repeat(40)],
      ["sync", "server", "c".repeat(40)],
      ["tools", "laptop", "b".repeat(40)],
      ["tools", "server", "d".repeat(40)],
    ],
  );
});

await test("upgrade planning excludes blocked workers and requires pinned workers", () => {
  const runners = [worker("laptop", [offer("sync", "a".repeat(40))]), worker("server", [offer("sync", "b".repeat(40))], "Offline")];
  assert.deepEqual(planUpgrade(runners, { project: "aqt-rig", tasks: tasks.slice(0, 1), pins: [] }).map((job) => job.worker), ["laptop"]);
  assert.throws(
    () => planUpgrade(runners, { project: "aqt-rig", tasks: tasks.slice(0, 1), pins: ["server"] }),
    /sync needs aqt-rig\/sync on server/,
  );
});
