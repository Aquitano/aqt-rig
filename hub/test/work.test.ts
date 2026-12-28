import assert from "node:assert/strict";
import test from "node:test";
import type { Heartbeat, Host, Job, ReportEvent, Rig, Sample } from "../src/contract/index.ts";
import { agentLabels, device, diskUsed, eventful, fleetReport, fullSince, issues, rejectionAdvice, reportState } from "../src/domain/fleet.ts";
import { inspect } from "../src/domain/inventory.ts";
import { brief, firstError } from "../src/domain/brief.ts";
import { isIn, heldUp, hung, overdue, overtakenBy, passedBefore, takers, failures, work } from "../src/domain/work.ts";

const now = 10 * 3_600_000;
const event = { event: "sync", source: "scheduled", verdict: "ok", summary: "", head: "" } as const;
const liveHost = (overrides: Partial<Host>): Host => ({
  id: "atlas",
  reserved: false,
  seen: now - 5000,
  info: null,
  observed: null,
  rig: null,
  lastReport: null,
  agents: [],
  findings: [],
  interval: 3600,
  readings: { from: 0, read: [], write: [], busy: [], cpu: [], ram: [] },
  ...overrides,
});
const findings = (host: Host, schema?: number) => issues({ ...host, reported: [] }, now, schema);
const summary = (timer: string): Rig => ({
  version: "0.6.0",
  profile: "lin",
  os: "linux",
  head: "a".repeat(40),
  sync: "ok",
  syncAt: null,
  apply: "ok",
  timer,
  upgrade: "never",
  verdict: "ok",
});

const sample: Sample = {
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

const info = (over: Partial<Sample>, onBattery = false) => ({
  slots: 2,
  reserve: 20,
  onBattery,
  active: [],
  offers: [{ project: "aqt-rig", task: "test", head: "a".repeat(40), timeout: 900, fetch: true }],
  sample: { ...sample, ...over },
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
  queuedByProject: [{ project: "aqt-rig", count: 1, pinned: 1, pins: ["Atlas"] }],
  failed: 0,
  running: [],
  queued: [],
});

await test("a project counts every queued job the hub reports, not only the ones in the snapshot", () => {
  const jobs = [job("Atlas", 4, "running"), finished(2), finished(1)];
  const counted = work(machines, jobs, stats()).projects.find((p) => p.name === "aqt-rig");
  assert.deepEqual(
    { active: counted?.active, waiting: counted?.waiting, pins: counted?.pins },
    { active: 1, waiting: 1, pins: ["Atlas"] },
  );
});

await test("a worker that takes no new job says whether the operator reserved it or why it paused", () => {
  const states = [
    liveHost({ id: "reserved", reserved: true, info: info({}) }),
    liveHost({ id: "battery", info: info({ battery: true }) }),
    liveHost({ id: "allowed", info: info({ battery: true }, true) }),
    liveHost({ id: "disk", info: info({ free: 5 }) }),
  ].map((host) => work([device(host, now)], [], stats()).workers[0]);
  assert.deepEqual(
    states.map((w) => [w.machine.name, w.state, w.pause]),
    [
      ["reserved", "Reserved", null],
      ["battery", "Paused", "battery"],
      ["allowed", "Ready", null],
      ["disk", "Paused", "disk"],
    ],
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

const pinned = (pin: string | null) => ({ project: "aqt-rig", task: "test", commit: "a".repeat(40), pin });

await test("a queued job names each worker that offers it and what keeps it from starting there", () => {
  const { workers } = work(
    [
      liveHost({ id: "free", info: info({}) }),
      liveHost({ id: "battery", info: info({ battery: true }) }),
      liveHost({ id: "other", info: { ...info({}), offers: [] } }),
    ].map((host) => device(host, now)),
    [],
    stats(),
  );
  const waits = (pin: string | null) => takers(pinned(pin), workers).map((t) => [t.worker.machine.name, t.block]);
  assert.deepEqual(waits(null), [["free", null], ["battery", "battery"]]);
  assert.deepEqual(waits("battery"), [["battery", "battery"]]);
  assert.deepEqual([heldUp(pinned(null), workers), heldUp(pinned("battery"), workers)], [false, true]);
});

await test("a job runs late once it takes clearly longer than its last three or more successful runs", () => {
  const running = job("Atlas", now - 20, "running");
  const runs = [1, 2, 3].map((created) => ({ ...finished(created), finished: created + 10 }));
  assert.equal(overdue(running, runs, now), true);
  assert.equal(overdue(running, runs, now - 5), false);
  assert.equal(overdue(running, runs.slice(1), now), false);
});

await test("an offline machine shows no current readings but keeps its size and free space", () => {
  const { cpu, ram, received, cores, free } = device(liveHost({ seen: now - 60_000, info: info({ received: 5 }) }), now);
  assert.deepEqual({ cpu, ram, received, cores, free }, { cpu: null, ram: null, received: null, cores: 4, free: 24 });
});

await test("only a scheduled machine is overdue after three sync intervals", () => {
  const at = now - 3 * 3_600_000;
  for (const [timer, source, overdue] of [
    ["on", "manual", true],
    ["outdated", "manual", true],
    ["off", "manual", false],
    ["off", "scheduled", false],
    ["unknown", "manual", false],
    ["unknown", "scheduled", true],
  ] as const) {
    const host = liveHost({ lastReport: { ...event, at, source }, rig: summary(timer) });
    const expected = overdue ? "stale" : "accepted";
    assert.deepEqual(reportState(host, now - 1), { kind: "accepted", accepted: at });
    assert.deepEqual(reportState(host, now), { kind: expected, accepted: at }, `${timer} / ${source}`);
    assert.equal(fleetReport([host], now), expected);
    assert.deepEqual(findings(host).map((f) => f.code), overdue ? ["report-overdue"] : []);
  }
});

await test("a machine without a worker is overdue only after three days, or three longer intervals", () => {
  const hour = 3_600_000;
  const kind = (hours: number, over: Partial<Host> = {}) => {
    const host = liveHost({ seen: null, lastReport: { ...event, at: 0 }, rig: summary("on"), ...over });
    return reportState(host, hours * hour).kind;
  };
  assert.deepEqual([kind(71), kind(72)], ["accepted", "stale"]);
  assert.deepEqual([kind(72, { interval: 48 * 3600 }), kind(144, { interval: 48 * 3600 })], ["accepted", "stale"]);
  assert.equal(kind(3, { seen: 0 }), "stale", "a machine that ran a worker keeps the short limit");
  const refused = liveHost({ seen: null, reportRejection: { at: now, reason: "schema", schema: 7 } });
  assert.equal(device(refused, now).system, "Reports only", "a refused first report is a report too");
});

await test("a volume with less than 10% free needs attention, and one below its reserve has only that finding", () => {
  const raised = [46, 45.9, 19].map((free) =>
    findings(liveHost({ info: info({ free, total: 460 }) })).map((f) => [f.code, f.severity]),
  );
  assert.deepEqual(raised, [[], [["disk-nearly-full", "attention"]], [["disk-below-reserve", "attention"]]]);
});

await test("a rejected report replaces the overdue alert and says what to upgrade", () => {
  const accepted = now - 4 * 3_600_000;
  const host = liveHost({ lastReport: { ...event, at: accepted } });
  const rejected = (schema: number, version: string) =>
    liveHost({ ...host, reportRejection: { at: now - 60_000, reason: "schema", schema, version } });

  assert.deepEqual(findings(host, 8).map((f) => f.code), ["report-overdue"]);
  const [older, ...others] = findings(rejected(7, "0.5.2"), 8);
  assert.equal(others.length, 0);
  assert.equal(older?.code, "report-rejected");
  assert.equal(older?.check, "aqt-rig --version");
  assert.match(older?.guide ?? "", /v0\.6\.0\/docs\/releases\/v0\.6\.0\.md#upgrading-from-050$/);
  for (const fact of [
    /Rig 0\.5\.2 sent schema 7\./,
    /Argus expects schema 8\./,
    /Upgrade Rig on atlas to 0\.6\.0/,
    /If sync is scheduled.*timer off before upgrading.*timer on with the new binary/,
  ]) {
    assert.match(older?.message ?? "", fact);
  }
  const [newer] = findings(rejected(9, "0.7.0"), 8);
  assert.match(newer?.message ?? "", /Update Argus to a build that supports schema 9\./);
  assert.doesNotMatch(newer?.message ?? "", /Upgrade Rig|downgrade/i);
  assert.equal(newer?.check, undefined);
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
  assert.match(advice.message, /now reads schema 8.*fresh report.*sync or apply/);
  assert.equal(advice.check, undefined);
  assert.equal(advice.guide, undefined);
  assert.doesNotMatch(rejectionAdvice({ at: now, reason: "schema" }, "atlas").message, /now reads/);
});

await test("an unresolved rejection outranks an accepted, failed or stale report and is listed first", () => {
  const failed = liveHost({
    lastReport: { ...event, verdict: "failing", at: 0 },
    rig: { version: "0.6.0", failed: "git not found" },
  });
  const rejected: Host = { ...failed, reportRejection: { at: now - 1000, reason: "identity", version: "0.6.0" } };
  const stale: Host = { ...failed, id: "haven", rig: null };

  assert.equal(fleetReport([stale], now), "stale");
  assert.equal(fleetReport([stale, failed], now), "failed");
  assert.deepEqual(findings(failed).map((f) => [f.code, f.message]), [["status-failed", "git not found"]]);
  assert.equal(fleetReport([stale, failed, rejected], now), "rejected");
  assert.deepEqual(
    findings(rejected, 8).map((f) => f.code),
    ["report-rejected", "status-failed"],
  );
});

const report = (id: string, head: string, over: Partial<ReportEvent> = {}) => ({ ...event, id, head, ...over });

await test("the report log folds an ok sync or apply that repeats its machine's previous result", () => {
  const log = [
    report("atlas", "a"),
    report("atlas", "a"),
    report("haven", "b"),
    report("atlas", "a", { verdict: "attention" }),
    report("haven", "a"),
    report("haven", "a", { summary: "Pulled 2 commits" }),
    report("haven", "a", { summary: "Pulled 2 commits" }),
    report("haven", "a", { event: "apply", summary: "Pulled 2 commits" }),
    report("atlas", "a"),
  ];
  const { shown, quiet } = eventful(log);
  assert.deepEqual(shown, [log[1], log[2], log[3], log[4], log[6], log[7], log[8]]);
  assert.deepEqual(quiet, [log[0], log[5]]);
});

await test("partial agent data says whether the worker or the config repo is missing", () => {
  const bare = inspect(device(liveHost({}), now));
  assert.deepEqual([bare.label, bare.gap], ["Partial data", "worker reports no agent folders"]);
  const unlinked = inspect(device(liveHost({ agents: ["Claude"] }), now), { id: "atlas", inventory: null, skills: null });
  assert.deepEqual([unlinked.label, unlinked.gap], ["Partial data", "no config repo linked"]);
});

await test("a machine that links the folder Codex and OpenCode share shows both and checks that folder", () => {
  const host = liveHost({ agents: agentLabels([], ["~/.agents/skills"]) });
  const skills = [{ name: "~/.agents/skills", linked: 3, not_linked: null, blocked: true }];
  const { profiles, label } = inspect(device(host, now), { id: "atlas", inventory: null, skills });
  assert.deepEqual(
    profiles.map((p) => [p.agent, p.skills]),
    [["Codex / OpenCode", false]],
  );
  assert.equal(label, "Skills differ");
});

await test("a skill in a group folder is compared under its own name", () => {
  const machine = device(liveHost({ agents: ["Claude"] }), now);
  const [same, changed] = ["a", "b"].map((digit) => digit.repeat(40));
  const paths = ["AGENTS.md", "skills/one/SKILL.md", "skills/group/two/SKILL.md"].map((path) => `common/agents/${path}`);
  const catalog = { repo: "me/rig", base: same, files: paths.map((path) => ({ path, sha: same })), changes: [] };
  const label = (two: string) => {
    const skills = [{ name: "~/.claude/skills", linked: 2, blocked: false, not_linked: [] }];
    const found = [{ name: "one", hash: same }, { name: "two", hash: two }];
    const inventory = [{ agent: "Claude", instructions: same, skills: found }];
    return inspect(machine, { id: "atlas", inventory, skills }, catalog).label;
  };
  assert.deepEqual([label(same), label(changed)], ["In sync", "Skills differ"]);
});

await test("a skill Rig skipped for a missing command is listed apart and is no difference", () => {
  const machine = device(liveHost({ agents: ["Claude"] }), now);
  const missing = { skill: "deploy", why: "command-missing", command: "kubectl" };
  const inspected = (...not_linked: Array<{ skill: string; why: string; command?: string }>) => {
    const skills = [{ name: "~/.claude/skills", linked: 3, blocked: false, not_linked }];
    const { label, profiles } = inspect(machine, { id: "atlas", inventory: null, skills });
    const [{ skills: aligned, skipped, observations }] = profiles;
    return { label, aligned, skipped, observations };
  };
  assert.deepEqual(inspected(missing), {
    label: "Partial data",
    aligned: null,
    skipped: ["deploy (kubectl)"],
    observations: ["3 linked by Rig."],
  });
  const blocked = inspected(missing, { skill: "review", why: "in-the-way" });
  assert.equal(blocked.label, "Skills differ");
  assert.deepEqual(blocked.observations, ["review · in-the-way", "3 linked by Rig."]);
});

void test("a disk reads as full only when nothing is free", () => {
  assert.equal(diskUsed({ free: 61, total: 7300 }), 99);
  assert.equal(diskUsed({ free: 0, total: 7300 }), 100);
  assert.equal(diskUsed({ free: 7300, total: 7300 }), 0);
});

void test("memory counts as nearly full after five minutes, not after one peak or while the machine is away", () => {
  const minute = 60_000;
  const full = (ram: Array<number>, over: Partial<Host> = {}) =>
    device(
      liveHost({
        info: info({ ram: 97 }),
        readings: { from: now - (ram.length - 1) * minute, read: [], write: [], busy: [], cpu: [], ram },
        ...over,
      }),
      now,
    ).memoryFull;
  assert.equal(full([60, 96, 97, 96, 98, 97]), true);
  assert.equal(full([60, 60, 60, 60, 97]), false);
  assert.equal(full([97]), false);
  assert.equal(full([96, 96, 97]), false);
  assert.equal(full([96, 97, 96, 98, 97], { seen: now - 10 * minute }), false);
  const since = (ram: Array<number>) => fullSince({ readings: { from: now - (ram.length - 1) * minute, read: [], write: [], busy: [], cpu: [], ram } }, now);
  assert.equal(since([97, 60, 96, 97, 96, 98, 97]), now - 4 * minute);
  assert.equal(since([96, 97, 96, 98, 97]), now - 4 * minute);
  assert.equal(since(Array.from({ length: 60 }, () => 97)), null);
});

await test("a machine paused by the operator counts as paused while it still runs a job", () => {
  const host = device(liveHost({ id: "Atlas", reserved: true, info: info({}) }), now);
  const [busy] = work([host], [job("Atlas", 1, "running")], stats()).workers;
  assert.deepEqual([isIn(busy, "Busy"), isIn(busy, "Reserved"), isIn(busy, "Paused")], [true, true, false]);
});

const failed = (created: number, over: Partial<Job> = {}) => ({
  ...job("Atlas", created, "failed"),
  finished: created + 1,
  ...over,
});

await test("a failed job asks for attention until somebody dismisses it, and again when it fails anew", () => {
  const jobs = [failed(now - 1), { ...finished(now - 2), commit: "0dd" }, failed(now - 3), failed(now - 4, { task: "Lint" }), failed(1, { task: "Old" })];
  const later = now + 20 * 3_600_000;
  const rows = (dismissed: Array<string>) => failures(jobs, dismissed, later).map(({ job: { task, id }, times }) => [task, id, times]);
  assert.deepEqual(rows([]), [["Go tests", `job-${now - 1}`, 2], ["Lint", `job-${now - 4}`, 1]]);
  assert.deepEqual(rows([`job-${now - 3}`, `job-${now - 4}`]), [["Go tests", `job-${now - 1}`, 1]]);
  assert.deepEqual(rows([`job-${now - 1}`, `job-${now - 4}`]), []);
  assert.deepEqual(failures([finished(now), failed(now - 1)], [], later), []);
  const patched = failed(now - 1, { bytes: 7 });
  assert.equal(failures([{ ...finished(now), bytes: 7 }, patched], [], later).length, 1, "another patch of the same size may have passed");
  const other = failed(now - 5, { commit: "0dd" });
  assert.deepEqual(failures([failed(now - 1), other], [`job-${now - 1}`], later), []);
  assert.deepEqual(failures([failed(now - 1), other], [other.id], later), [{ job: failed(now - 1), times: 1 }]);
  assert.equal(overtakenBy(other, [failed(now - 1), finished(now - 3), other])?.id, `job-${now - 3}`);
  assert.equal(overtakenBy(other, [finished(now - 9), other]), undefined);
  assert.equal(overtakenBy(other, [finished(now - 3), other, finished(now - 9)]), undefined, "a commit that passed before is no newer one");
  assert.equal(overtakenBy(other, [{ ...finished(now - 3), bytes: 7 }, other]), undefined, "its patch passed, not the commit");
  assert.equal(passedBefore(failed(now - 1), [failed(now - 1), finished(now - 3)])?.id, `job-${now - 3}`);
  assert.equal(passedBefore(failed(now - 3), [finished(now - 1), failed(now - 3)]), undefined);
  const again = failed(now - 1, { commit: other.commit });
  assert.equal(overtakenBy(again, [again, finished(now - 3), other])?.id, `job-${now - 3}`, "the old commit failed once more");
  const ran = (created: number, minutes: number, over: Partial<Job> = {}) => ({ ...finished(created), started: created, finished: created + minutes * 60_000, ...over });
  const passes = [ran(3, 28), ran(2, 27), ran(1, 28)];
  assert.equal(hung(ran(4, 30, { state: "timed-out" }), passes), null, "it needed a little longer than usual");
  assert.ok(hung(ran(4, 60, { state: "timed-out" }), passes));
  const slow = { ...failed(now - 9), finished: now };
  assert.equal(failures([failed(now - 2), slow], [`job-${now - 2}`], later)[0]?.job.id, slow.id);
});

await test("the first error of an output is found among lines that only mention errors", () => {
  assert.equal(firstError("ok   sync\n  0 errors, errors.go ok\nFAIL conflict: want 0\nFAIL build"), "FAIL conflict: want 0");
  assert.equal(firstError("src/a.ts(3,1): error TS2304: no name\n"), "src/a.ts(3,1): error TS2304: no name");
  assert.equal(firstError("building\nall checks passed"), undefined);
});

await test("a failed job copied for an agent keeps the end of a long output whole, even with a fence in it", () => {
  const log = [...Array.from({ length: 300 }, (_, i) => `line ${i}`), "````", "FAIL conflict"].join("\n");
  const text = brief({ ...job("Atlas", 1, "failed"), exitCode: 1, log }, { state: "Failed", system: "Ubuntu 26.04", notes: ["Another commit passed."] });
  assert.match(text, /fix it\.\nAnother commit passed\.\n\n- Project/);
  assert.match(text, /- Machine: Atlas \(Ubuntu 26\.04\)\n- Result: Failed, exit code 1\n/);
  assert.match(text, /Last 200 lines/);
  assert.ok(text.endsWith("\n````\nFAIL conflict\n`````\n"));
  assert.ok(!text.includes("line 101\n") && text.includes("line 102\n"));
});
