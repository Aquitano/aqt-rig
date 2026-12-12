import assert from "node:assert/strict";
import test from "node:test";
import { sampleJob, sampleMachines } from "../src/domain/sample.ts";
import { work, type Recipe } from "../src/domain/work.ts";

const recipe: Recipe = { project: "aqt-rig", label: "Go tests", command: "mise run test", commit: "fe345cb0" };
const finished = (created: number) => ({ ...sampleJob(recipe, "Atlas", created, "succeeded"), finished: created + 1 });

await test("project progress counts every finished job the hub reports, not only the ones in the snapshot", () => {
  const jobs = [
    sampleJob(recipe, "Atlas", 4, "running"),
    sampleJob(recipe, "Atlas", 3, "queued"),
    finished(2),
    finished(1),
  ];
  const project = (stats?: Parameters<typeof work>[3]) =>
    work(sampleMachines, jobs, false, stats).projects.find((p) => p.name === "aqt-rig");

  assert.equal(project()?.progress, 50);
  const counted = project({ finishedByProject: [{ project: "aqt-rig", count: 18 }], running: [], queued: [] });
  assert.deepEqual(
    { progress: counted?.progress, active: counted?.active, waiting: counted?.waiting, pins: counted?.pins },
    { progress: 90, active: 1, waiting: 1, pins: ["Atlas"] },
  );
});

await test("a worker is busy with the running and publishing jobs assigned to it", () => {
  const jobs = [
    sampleJob(recipe, "Atlas", 3, "running"),
    sampleJob(recipe, "Atlas", 2, "publishing"),
    sampleJob(recipe, "Haven", 1, "queued"),
  ];
  const { workers, running, publishing, queued, used } = work(sampleMachines, jobs, false);
  const atlas = workers.find((w) => w.machine.name === "Atlas");
  const haven = workers.find((w) => w.machine.name === "Haven");

  assert.deepEqual([running, publishing, queued, used], [1, 1, 1, 2]);
  assert.deepEqual([atlas?.state, atlas?.assigned.length], ["Busy", 2]);
  assert.equal(haven?.assigned.length, 0);
});
