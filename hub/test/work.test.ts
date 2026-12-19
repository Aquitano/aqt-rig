import assert from "node:assert/strict";
import test from "node:test";
import { Schema } from "effect";
import { report, type Heartbeat, type Host, type Job } from "../src/contract/index.ts";
import { device, fleetReport, issues, rejectionAdvice, reportState } from "../src/domain/fleet.ts";
import { inspect } from "../src/domain/inventory.ts";
import { work } from "../src/domain/work.ts";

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

const machines = ["Atlas", "Haven"].map((id) => ({ ...device(liveHost({ id }), now), slots: 3 }));
const job = (worker: string, created: number, state: Job["state"]): Job => {
  const queued = state === "queued";
  return {
    id: `job-${created}`,
    project: "aqt-rig",
    task: "Go tests",
    commit: "fe345cb0",
    state,
    created,
    started: queued ? null : created,
    finished: null,
    pin: queued ? worker : null,
    worker: queued ? null : worker,
    exitCode: null,
    error: null,
    bytes: 0,
  };
};
const finished = (created: number) => ({ ...job("Atlas", created, "succeeded"), finished: created + 1 });

const stats = (finishedByProject: Array<{ project: string; count: number }> = []) => ({
  finishedByProject,
  queuedByProject: [{ project: "aqt-rig", count: 1, pins: ["Atlas"] }],
  running: [],
  queued: [],
});

await test("project progress counts every finished and queued job the hub reports, not only the ones in the snapshot", () => {
  const jobs = [
    job("Atlas", 4, "running"),
    finished(2),
    finished(1),
  ];
  const project = (stats: Parameters<typeof work>[2]) =>
    work(machines, jobs, stats).projects.find((p) => p.name === "aqt-rig");

  assert.equal(project(stats())?.progress, 50);
  const counted = project(stats([{ project: "aqt-rig", count: 18 }]));
  assert.deepEqual(
    { progress: counted?.progress, active: counted?.active, waiting: counted?.waiting, pins: counted?.pins },
    { progress: 90, active: 1, waiting: 1, pins: ["Atlas"] },
  );
});

await test("a worker is busy with the running and publishing jobs assigned to it", () => {
  const jobs = [
    job("Atlas", 3, "running"),
    job("Atlas", 2, "publishing"),
    job("Haven", 1, "queued"),
  ];
  const { workers, running, publishing, queued, used } = work(machines, jobs, stats());
  const atlas = workers.find((w) => w.machine.name === "Atlas");
  const haven = workers.find((w) => w.machine.name === "Haven");

  assert.deepEqual([running, publishing, queued, used], [1, 1, 1, 2]);
  assert.deepEqual([atlas?.state, atlas?.assigned.length], ["Busy", 2]);
  assert.equal(haven?.assigned.length, 0);
});

await test("a worker without approved offers stays listed and full while its jobs run, and an offline one fills none", () => {
  const sample: Heartbeat["sample"] = {
    os: "linux",
    system: "Linux",
    arch: "arm64",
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
  const info: Heartbeat = { slots: 2, reserve: 1, onBattery: false, sample, active: [], offers: [] };
  const [atlas, haven] = machines;
  const withdrawn = { ...atlas, slots: 0, host: { ...atlas.host, info } };
  const away = { ...haven, age: 60 };
  const { workers, running, used, slots } = work([withdrawn, away], [job("Atlas", 2, "running"), job("Haven", 1, "running")]);

  assert.deepEqual(
    workers.map((w) => [w.machine.name, w.state, w.machine.slots, w.free]),
    [["Atlas", "Busy", 1, 0], ["Haven", "Offline", 3, 2]],
  );
  assert.deepEqual([running, used, slots], [2, 1, 1]);
  assert.equal(work([withdrawn], []).workers.length, 0, "a worker with no offers and no jobs is not listed");
});

await test("only a scheduled machine is overdue after three sync intervals", () => {
  const at = now - 3 * 3_600_000;
  const decode = Schema.decodeUnknownSync(report);
  for (const [timer, source, overdue] of [
    ["on", "manual", true],
    ["outdated", "manual", true],
    ["off", "manual", false],
    ["off", "scheduled", false],
    ["unknown", "manual", false],
    ["unknown", "scheduled", true],
  ] as const) {
    const host = liveHost({
      history: [{ ...event, at, source }, { ...event, at: 0 }],
      report: decode({
        schema_version: 8,
        machine: { id: "atlas", aqt_rig_version: "0.6.0", profile: "lin", os: "linux", aqt_rig_pin: "", aqt_rig_pin_verdict: "unpinned" },
        repo: { head: "a".repeat(40), branch: "main", unpushed: 0, behind: 0 },
        sync: { state: "ok", last_attempt_at: null, reason: null },
        waiting: { files: null },
        apply: { state: "ok", head: "a".repeat(40) },
        files: { differ: null },
        skills: { agents: null },
        upgrade: { state: "never", managers: null },
        timer: { state: timer },
        extensions: { failed: null },
        health: { verdict: "ok", findings: null },
      }),
    });
    const expected = overdue ? "stale" : "accepted";
    assert.deepEqual(reportState(host, now - 1), { kind: "accepted", accepted: at });
    assert.deepEqual(reportState(host, now), { kind: expected, accepted: at }, `${timer} / ${source}`);
    assert.equal(fleetReport([host], now), expected);
    assert.deepEqual(issues(device(host, now), now).map((f) => f.issue), overdue ? ["No recent report"] : []);
  }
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
  assert.match(older?.guide ?? "", /v0\.6\.0\/docs\/releases\/v0\.6\.0\.md#upgrading-from-050$/);
  for (const fact of [
    /Rig 0\.5\.2 sent schema 7\./,
    /Argus expects schema 8\./,
    /Upgrade Rig on atlas to 0\.6\.0/,
    /If sync is scheduled.*timer off before upgrading.*timer on with the new binary/,
  ]) {
    assert.match(older?.cause ?? "", fact);
  }
  const [newer] = findings(rejected(9, "0.7.0"));
  assert.match(newer?.cause ?? "", /Update Argus to a build that supports schema 9\./);
  assert.doesNotMatch(newer?.cause ?? "", /Upgrade Rig|downgrade/i);
  assert.equal(newer?.check, "");
  assert.equal(newer?.guide, undefined);
  assert.deepEqual(reportState(rejected(7, "0.5.2"), now), {
    kind: "rejected",
    rejection: { at: now - 60_000, reason: "schema", schema: 7, version: "0.5.2" },
    accepted,
  });
});

await test("a previous rejection now supported by Argus needs a fresh report", () => {
  const rejection = { at: now, reason: "schema", schema: 8 } as const;
  const advice = rejectionAdvice(rejection, "atlas", 8);
  assert.match(advice.cause, /now reads schema 8.*fresh report.*sync or apply/);
  assert.equal(advice.check, "");
  assert.equal(advice.guide, undefined);
  assert.doesNotMatch(rejectionAdvice({ at: now, reason: "schema" }, "atlas").cause, /now reads/);
});

await test("an unresolved rejection outranks an accepted, failed or stale report and is listed first", () => {
  const failed = liveHost({
    history: [{ ...event, verdict: "failing", at: 0 }],
    report: { schema_version: 8, machine: { id: "atlas", aqt_rig_version: "0.6.0" }, error: "git not found" },
  });
  const rejected: Host = { ...failed, reportRejection: { at: now - 1000, reason: "identity", version: "0.6.0" } };
  const stale: Host = { ...failed, id: "haven", report: null, history: [{ ...event, verdict: "failing", at: 0 }] };

  assert.equal(fleetReport([stale], now), "stale");
  assert.equal(fleetReport([stale, failed], now), "failed");
  assert.deepEqual(issues(device(failed, now), now).map((f) => f.issue), ["Status collection failed"]);
  assert.equal(fleetReport([stale, failed, rejected], now), "rejected");
  assert.deepEqual(
    issues(device(rejected, now), now, 8).map((f) => [f.issue, f.rejected ?? false]),
    [
      ["Rig report rejected for another machine ID", true],
      ["Status collection failed", false],
    ],
  );
});

await test("a machine that links the folder Codex and OpenCode share shows both and checks that folder", () => {
  const host = liveHost({
    report: Schema.decodeUnknownSync(report)({
      schema_version: 8,
      machine: { id: "atlas", aqt_rig_version: "0.9.0", profile: "lin", os: "linux", aqt_rig_pin: "", aqt_rig_pin_verdict: "unpinned" },
      repo: { head: "a".repeat(40), branch: "main", unpushed: 0, behind: 0 },
      sync: { state: "ok", last_attempt_at: null, reason: null },
      waiting: { files: null },
      apply: { state: "ok", head: "a".repeat(40) },
      files: { differ: null },
      skills: { agents: [{ name: "~/.agents/skills", dir: "/home/atlas/.agents/skills", linked: 3, not_linked: null, blocked: true }] },
      upgrade: { state: "never", managers: null },
      timer: { state: "on" },
      extensions: { failed: null },
      health: { verdict: "ok", findings: null },
    }),
  });
  const { profiles, label } = inspect(device(host, now));
  assert.deepEqual(
    profiles.map((p) => [p.agent, p.skills]),
    [["Codex / OpenCode", false]],
  );
  assert.equal(label, "Skills differ");
});
