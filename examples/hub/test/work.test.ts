import assert from "node:assert/strict";
import test from "node:test";
import type { Host } from "../src/contract/index.ts";
import { device, fleetReport, issues, reportState } from "../src/domain/fleet.ts";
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

const now = 10 * 3_600_000;
const event = { event: "sync", source: "scheduled", verdict: "ok", summary: "", head: "" } as const;
const liveHost = (overrides: Partial<Host>): Host => ({
  id: "atlas",
  reserved: false,
  seen: now - 5000,
  info: null,
  observed: null,
  history: [],
  report: null,
  interval: 3600,
  readings: [],
  ...overrides,
});

await test("a rejected report replaces the overdue alert and says what to upgrade", () => {
  const accepted = now - 4 * 3_600_000;
  const host = liveHost({ history: [{ ...event, at: accepted }] });
  const rejected = (schema: number, version: string) =>
    liveHost({ ...host, reportRejection: { at: now - 60_000, reason: "schema", schema, version } });
  const findings = (h: Host) => issues(device(h, now), now, 8);

  assert.deepEqual(findings(host).map((f) => f.issue), ["No recent report"]);
  const [older, ...others] = findings(rejected(7, "0.5.2"));
  assert.equal(others.length, 0);
  assert.equal(older?.issue, "Rig report rejected for schema 7");
  assert.equal(older?.check, "aqt-rig --version");
  for (const fact of [/Rig 0\.5\.2 sent schema 7\./, /Argus expects schema 8\./, /Upgrade Rig on atlas to 0\.6\.0/]) {
    assert.match(older?.cause ?? "", fact);
  }
  const [newer] = findings(rejected(9, "0.7.0"));
  assert.match(newer?.cause ?? "", /Update Argus to a build that supports schema 9\./);
  assert.doesNotMatch(newer?.cause ?? "", /Upgrade Rig|downgrade/i);
  assert.equal(newer?.check, "");
  assert.deepEqual(reportState(rejected(7, "0.5.2"), now), {
    kind: "rejected",
    rejection: { at: now - 60_000, reason: "schema", schema: 7, version: "0.5.2" },
    accepted,
  });
});

await test("an unresolved rejection outranks an accepted, failed or stale report and is listed first", () => {
  const failed = liveHost({
    history: [{ ...event, verdict: "failing", at: now - 60_000 }],
    report: { schema_version: 8, machine: { id: "atlas", aqt_rig_version: "0.6.0" }, error: "git not found" },
  });
  const rejected: Host = { ...failed, reportRejection: { at: now - 1000, reason: "identity", version: "0.6.0" } };
  const stale: Host = { ...failed, id: "haven", report: null, history: [{ ...event, verdict: "failing", at: 0 }] };

  assert.equal(fleetReport([stale], now), "stale");
  assert.equal(fleetReport([stale, failed], now), "failed");
  assert.equal(fleetReport([stale, failed, rejected], now), "rejected");
  assert.deepEqual(
    issues(device(rejected, now), now, 8).map((f) => [f.issue, f.rejected ?? false]),
    [
      ["Rig report rejected for another machine ID", true],
      ["Status collection failed", false],
    ],
  );
});
