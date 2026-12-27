import assert from "node:assert/strict";
import test from "node:test";
import { Schema } from "effect";
import {
  badge,
  completion,
  hostDetail,
  hubData,
  job,
  machineId,
  maxPatch,
  sample,
  sessions,
  submission,
  timelineQuery,
  type Heartbeat,
  type HubData,
} from "../src/contract/index.ts";
import { validReport } from "../src/server/reports.ts";
import schema from "../src/contract/report.schema.json" with { type: "json" };

const head = "a".repeat(40);
const id = "0190d5b2-7c1e-7a55-8f3e-1c2d3e4f5a6b";
const request = { project: "rig", task: "check", commit: head };
const reading: Heartbeat["sample"] = {
  os: "linux",
  system: "Ubuntu",
  arch: "x64",
  chip: "Ryzen",
  cores: 8,
  cpu: 12,
  memory: 16,
  ram: 40,
  gpu: null,
  cpuTemp: null,
  gpuTemp: null,
  power: null,
  battery: null,
  read: null,
  write: null,
  received: null,
  sent: null,
  volume: "/",
  free: 10,
  total: 100,
};
type Json = null | boolean | number | string | Array<Json> | { [key: string]: Json };
type Node = {
  $ref?: string;
  anyOf?: Array<Node>;
  oneOf?: Array<Node>;
  const?: Json;
  enum?: Array<Json>;
  type?: string | Array<string>;
  format?: string;
  properties?: Record<string, Node | undefined>;
  required?: Array<string>;
  items?: Node;
};
const definitions: Record<string, Node> = schema.$defs;

/** A report built from the release schema: the fewest keys with every list null, or every key with one row per list. */
function built(node: Node, full: boolean): Json {
  if (node.$ref) {
    return built(definitions[node.$ref.replace("#/$defs/", "")], full);
  }
  if (node.anyOf) {
    return built(node.anyOf[full ? 0 : node.anyOf.length - 1], full);
  }
  if (node.oneOf) {
    return built(node.oneOf[full ? 0 : node.oneOf.length - 1], full);
  }
  if (node.const !== undefined) {
    return node.const;
  }
  if (node.enum) {
    return node.enum[0];
  }
  const types = [node.type].flat();
  if (!full && types.includes("null")) {
    return null;
  }
  switch (types[0]) {
    case "object": {
      const keys = Object.keys(node.properties ?? {}).filter((key) => full || node.required?.includes(key));
      return Object.fromEntries(keys.map((key) => [key, built(node.properties?.[key] ?? {}, full)]));
    }
    case "array":
      return full && node.items ? [built(node.items, full)] : [];
    case "string":
      return node.format === "date-time" ? "2026-12-12T08:00:00Z" : "text";
    case "boolean":
      return true;
    default:
      return 1;
  }
}

const accepts = (schema: Schema.Codec<unknown, unknown>, value: unknown) =>
  Schema.decodeUnknownResult(schema)(value)._tag === "Success";

await test("a submission defaults its patch, rejects unknown fields and takes a 4 MiB patch", () => {
  const decode = Schema.decodeUnknownSync(submission);
  assert.deepEqual(decode(request), { ...request, patch: "" });
  assert.equal(decode({ ...request, pin: ".devbox" }).pin, ".devbox");
  assert.equal(accepts(submission, { ...request, extra: 1 }), false);
  assert.equal(accepts(submission, { ...request, patch: "abc" }), false);
  assert.equal(accepts(submission, { ...request, patch: "ab=c" }), false);
  const largest = Buffer.alloc(maxPatch).toString("base64");
  assert.equal(decode({ ...request, patch: largest }).patch.length, largest.length);
  assert.equal(accepts(submission, { ...request, patch: `${largest}AAAA` }), false);
});

await test("cross-field checks hold", () => {
  assert.equal(accepts(completion, { state: "succeeded", exitCode: 0, error: null }), true);
  assert.equal(accepts(completion, { state: "succeeded", exitCode: 1, error: null }), false);
  assert.equal(accepts(completion, { state: "failed", exitCode: 0, error: null }), false);
  assert.equal(Schema.decodeUnknownSync(sample)({ ...reading, chip: "  Ryzen " }).chip, "Ryzen");
  assert.equal(accepts(sample, { ...reading, free: 101 }), false);
  assert.equal(accepts(timelineQuery, { id, cursor: undefined, expectedVersion: undefined }), true);
  assert.equal(accepts(timelineQuery, { id, cursor: "tool:1" }), false);
  assert.equal(accepts(timelineQuery, { id, cursor: "tool:1", expectedVersion: "0".repeat(32) }), true);
});

await test("ids and badges keep their ranges", () => {
  assert.equal(accepts(machineId, ".devbox"), true);
  assert.equal(accepts(machineId, "a".repeat(65)), false);
  assert.equal(accepts(machineId, "dev box"), false);
  assert.equal(accepts(badge, { icon: 9, color: 0 }), true);
  assert.equal(accepts(badge, { icon: 10, color: 0 }), false);
  assert.equal(accepts(badge, { icon: 1.5, color: 0 }), false);
});

await test("a job decodes from a database row and drops fields outside the contract", () => {
  const row = Object.assign(Object.create(null), {
    ...request,
    id,
    pin: null,
    worker: ".devbox",
    state: "running",
    created: 1,
    started: 2,
    finished: null,
    exitCode: null,
    error: null,
    bytes: 0,
    lease: 3,
  });
  assert.equal("lease" in Schema.decodeUnknownSync(job)(row), false);
  const item = {
    id: "s1",
    provider: "codex",
    conversationKey: id,
    projectKey: null,
    startedAt: "",
    endedAt: "",
    messageCount: 1,
    requestCount: 1,
    machineIds: [],
    costUsd: 0,
  };
  assert.deepEqual(Schema.decodeUnknownSync(sessions)({ items: [{ ...item, prompt: "private" }] }).items, [item]);
});

await test("the fleet keeps hub codes closed and a machine's report checks the fields the dashboard reads", () => {
  const host = {
    id: ".devbox",
    reserved: false,
    seen: null,
    info: null,
    observed: null,
    rig: { version: "0.6.0", failed: "status failed" },
    lastReport: null,
    agents: [],
    findings: [
      { source: "hub", code: "status-failed", severity: "failing", message: "status failed" },
      { source: "rig", code: "a-code-rig-adds-later", severity: "attention", message: "" },
    ],
    interval: 600,
    readings: { from: 0, read: [], write: [], busy: [], cpu: [], ram: [] },
    badge: { icon: 1, color: 2 },
  };
  const data: HubData = Schema.decodeUnknownSync(hubData)({
    at: 1,
    hosts: [host],
    jobs: [],
    config: false,
    submitters: [],
    jobStats: {
      finishedByProject: [{ project: "rig", count: 2 }],
      queuedByProject: [{ project: "rig", count: 1, pinned: 0, pins: [] }],
      failed: 0,
      running: [0],
      queued: [1],
    },
  });
  assert.deepEqual(data.hosts[0].badge, { icon: 1, color: 2 });
  const unknown = { ...host, findings: [{ source: "hub", code: "a-code-rig-adds-later", severity: "failing", message: "" }] };
  assert.equal(accepts(hubData, { at: 1, hosts: [unknown], jobs: [], config: false, submitters: [] }), false);

  const detail = {
    id: ".devbox",
    history: [],
    report: { schema_version: 1, machine: { id: ".devbox", aqt_rig_version: "0.6.0" }, error: "status failed" },
  };
  assert.equal(accepts(hostDetail, detail), true);
  const broken = { ...detail, report: { ...detail.report, error: undefined, health: { verdict: "ok" } } };
  assert.equal(accepts(hostDetail, broken), false);

  const shown = (report: unknown) => accepts(hostDetail, { ...detail, report });
  for (const full of [false, true]) {
    const report = built(schema.oneOf[0], full);
    assert.equal(validReport(report), true);
    assert.equal(shown(report), true);
  }
  const beforeSeverities = { health: { verdict: "attention", findings: [{ code: "linger-off", message: "" }] } };
  assert.equal(shown(Object.assign({}, built(schema.oneOf[0], true), beforeSeverities)), true);
  for (const unreadable of [
    { files: undefined },
    { files: { differ: {} } },
    { waiting: {} },
    { waiting: { files: [null] } },
    { extensions: null },
    { extensions: { failed: [{ name: "audit" }] } },
    { upgrade: { state: "ok", managers: "none" } },
    { skills: { agents: [{ name: "~/.claude/skills", linked: 1, blocked: false, not_linked: {} }] } },
  ]) {
    assert.equal(shown(Object.assign({}, built(schema.oneOf[0], true), unreadable)), false, JSON.stringify(unreadable));
  }
});
