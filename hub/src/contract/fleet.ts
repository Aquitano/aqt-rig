import { Schema, Struct } from "effect";
import type { Status } from "./status.ts";
import { count, list, machineId, name, record } from "./core.ts";
import { job } from "./jobs.ts";
import { heartbeat, inventory, offer } from "./worker.ts";

export type { Status };
export type Report =
  | Status
  | {
      schema_version: number;
      machine: Pick<Status["machine"], "id" | "aqt_rig_version">;
      error: string;
    };

export const events = Schema.Literals(["init", "sync", "apply", "upgrade"]);
export const reportSource = Schema.Literals(["scheduled", "manual"]);
const verdict = Schema.Literals(["ok", "attention", "failing"]);
const severity = Schema.Literals(["failing", "attention"]);

const machine = { id: Schema.String, aqt_rig_version: Schema.String };
const failed = Schema.Struct({ schema_version: Schema.Number, machine: Schema.Struct(machine), error: Schema.String });
const rows = <const Fields extends Schema.Struct.Fields>(fields: Fields) =>
  Schema.NullOr(Schema.Array(Schema.Struct(fields)));
export const skillAgents = rows({
  name: Schema.String,
  dir: Schema.optional(Schema.String),
  linked: Schema.Number,
  blocked: Schema.Boolean,
  not_linked: rows({ skill: Schema.String, why: Schema.String, command: Schema.optional(Schema.String) }),
});
const displayed = Schema.Struct({
  schema_version: Schema.Number,
  machine: Schema.Struct({
    ...machine,
    profile: Schema.String,
    os: Schema.String,
    aqt_rig_pin: Schema.String,
    aqt_rig_pin_verdict: Schema.String,
  }),
  repo: Schema.Struct({ head: Schema.String, branch: Schema.String, unpushed: Schema.Number, behind: Schema.Number }),
  sync: Schema.Struct({
    state: Schema.String,
    last_attempt_at: Schema.NullOr(Schema.String),
    reason: Schema.NullOr(Schema.Struct({ message: Schema.String })),
  }),
  waiting: Schema.Struct({ files: rows({ path: Schema.String, why: Schema.String }) }),
  apply: Schema.Struct({ state: Schema.String, head: Schema.String }),
  files: Schema.Struct({ differ: rows({ path: Schema.String, difference: Schema.String }) }),
  skills: Schema.Struct({ agents: skillAgents }),
  upgrade: Schema.Struct({
    state: Schema.String,
    managers: rows({ manager: Schema.String, outcome: Schema.String, message: Schema.optional(Schema.String) }),
  }),
  timer: Schema.Struct({ state: Schema.String }),
  extensions: Schema.Struct({ failed: rows({ name: Schema.String, error: Schema.String }) }),
  health: Schema.Struct({
    verdict,
    findings: rows({ severity: Schema.optional(severity), code: Schema.String, message: Schema.String }),
  }),
});
const readable = Schema.is(Schema.Union([displayed, failed]));

// The server validates a report against report.schema.json before storing it. This only proves the fields the
// dashboard reads, so a bad response fails at the decoder instead of in a view.
export const report = Schema.declare<Report>((value): value is Report => readable(value), {
  expected: "a rig report",
});

const reportEventFields = {
  at: Schema.Finite,
  event: events,
  source: reportSource,
  verdict,
  summary: Schema.String,
  head: Schema.String,
};
export const reportEvent = record(reportEventFields);
export type ReportEvent = typeof reportEvent.Type;

export const schemaVersion = Schema.Int.check(Schema.isBetween({ minimum: 1, maximum: 999 }));
export const release = Schema.String.check(Schema.isPattern(/^v?\d{1,4}\.\d{1,4}\.\d{1,4}$/));
export const reportRejection = record({
  at: Schema.Finite,
  reason: Schema.Literals(["schema", "headers", "body", "identity"]),
  schema: Schema.optional(schemaVersion),
  version: Schema.optional(release),
});
export type ReportRejection = typeof reportRejection.Type;

const digit = Schema.Int.check(Schema.isBetween({ minimum: 0, maximum: 9 }));
export const badge = record({ icon: digit, color: digit });
export type BadgeChoice = typeof badge.Type;

const clientFields = { id: machineId, kind: Schema.Literals(["worker", "submitter"]) };
export const clientRef = record(clientFields);
export type ClientRef = typeof clientRef.Type;
export const registration = record({ ...clientFields, badge: Schema.optional(badge) });
export type Registration = typeof registration.Type;
export const reservation = record({ id: machineId, reserved: Schema.Boolean });
export const approval = record({ id: machineId, project: name, approved: Schema.Boolean });
export const badgeChange = record({ id: machineId, badge: Schema.NullOr(badge) });

export const hubCode = Schema.Literals([
  "report-rejected",
  "status-failed",
  "offline",
  "report-overdue",
  "inventory-failed",
  "disk-below-reserve",
]);
export type HubCode = typeof hubCode.Type;
const findingFields = {
  severity,
  message: Schema.String,
  // When the condition started, if the hub knows it. A message never says how long ago, so a stale reply stays right.
  since: Schema.optional(Schema.Finite),
  check: Schema.optional(Schema.String),
  guide: Schema.optional(Schema.String),
};
/** Something on a machine that needs the operator, raised by the hub or carried over from the last rig report. */
export const finding = Schema.Union([
  record({ ...findingFields, source: Schema.Literal("hub"), code: hubCode }),
  record({ ...findingFields, source: Schema.Literal("rig"), code: Schema.String }),
]);
export type Finding = typeof finding.Type;

/** The fields of the newest accepted report that the poll carries, or the error a failed collection sent. */
const rig = Schema.Union([
  record({ version: Schema.String, failed: Schema.String }),
  record({
    version: Schema.String,
    profile: Schema.String,
    os: Schema.String,
    head: Schema.String,
    sync: Schema.String,
    syncAt: Schema.NullOr(Schema.String),
    apply: Schema.String,
    timer: Schema.String,
    upgrade: Schema.String,
    verdict,
  }),
]);
export type Rig = typeof rig.Type;

const host = record({
  id: machineId,
  reserved: Schema.Boolean,
  seen: Schema.NullOr(Schema.Finite),
  // The inventory is fetched from /api/agents. Its error stays here, since it raises a finding.
  info: Schema.NullOr(heartbeat.mapFields(Struct.omit(["inventory"]))),
  observed: Schema.NullOr(Schema.Finite),
  rig: Schema.NullOr(rig),
  lastReport: Schema.NullOr(reportEvent),
  agents: list(Schema.String),
  findings: list(finding),
  reportRejection: Schema.optional(reportRejection),
  interval: Schema.Finite,
  // One entry per minute from `from`. Busy is null for a minute without a heartbeat, read and write also for one
  // without that sample.
  readings: record({
    from: Schema.Finite,
    read: list(Schema.NullOr(Schema.Finite)),
    write: list(Schema.NullOr(Schema.Finite)),
    busy: list(Schema.NullOr(Schema.Finite)),
  }),
  badge: Schema.optional(badge),
  // The heartbeat's offers hold only the approved projects. The rest wait here for the operator.
  approved: Schema.optional(list(name)),
  awaiting: Schema.optional(list(offer)),
});
export type Host = typeof host.Type;

const buckets = list(count);
export const hubData = record({
  at: Schema.Finite,
  hosts: list(host),
  jobs: list(job),
  config: Schema.Boolean,
  reportSchema: Schema.optional(schemaVersion),
  submitters: list(Schema.String),
  jobStats: Schema.optional(
    record({
      finishedByProject: list(record({ project: Schema.String, count })),
      queuedByProject: list(record({ project: Schema.String, count, pinned: count, pins: list(Schema.String) })),
      running: buckets,
      queued: buckets,
    }),
  ),
});
export type HubData = typeof hubData.Type;

/** A machine's newest accepted report and its history, newest first. Fetched when the machine is opened. */
export const hostDetail = record({ id: machineId, report: Schema.NullOr(report), history: list(reportEvent) });
export type HostDetail = typeof hostDetail.Type;
/** What each worker's agents hold and what the newest report says about their skill folders. */
export const agentHosts = record({
  hosts: list(record({ id: machineId, inventory: Schema.NullOr(inventory), skills: skillAgents })),
});
export type AgentHosts = typeof agentHosts.Type;

/** A worker and the named jobs it currently advertises to submitters. */
export const runner = record({
  worker: machineId,
  seen: Schema.NullOr(Schema.Finite),
  reserved: Schema.Boolean,
  blocked: Schema.NullOr(Schema.String),
  os: Schema.optional(Schema.String),
  arch: Schema.optional(Schema.String),
  cpu: Schema.optional(Schema.NullOr(Schema.Finite)),
  used: Schema.Int.check(Schema.isGreaterThanOrEqualTo(0)),
  slots: Schema.Int.check(Schema.isGreaterThanOrEqualTo(0)),
  offers: list(offer),
});
export const runners = list(runner);
export type Runner = typeof runner.Type;
