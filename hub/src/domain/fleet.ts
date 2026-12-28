import {
  minute,
  staleAfter,
  type BadgeChoice,
  type Finding,
  type HubCode,
  type Host,
  type ReportEvent,
  type ReportRejection,
  type Status,
} from "../contract/index.ts";
import { autoBadge, badgeOf, colors } from "./identity.ts";

const skillFolders = {
  "~/.agents/skills": ["Codex", "OpenCode"],
  "~/.claude/skills": ["Claude"],
  "~/.config/opencode/skills": ["OpenCode"],
  "~/.cursor/skills": ["Cursor"],
  "~/.pi/agent/skills": ["Pi"],
} as const;
export type Agent = (typeof skillFolders)[keyof typeof skillFolders][number];
const agentsByFolder = new Map<string, ReadonlyArray<Agent>>(Object.entries(skillFolders));

export type OS = Status["machine"]["os"] | "unknown";
export const osName = { linux: "Linux", mac: "macOS", windows: "Windows", unknown: "Unknown" } satisfies Record<
  OS,
  string
>;

const isOS = (os: string | undefined): os is OS => os !== undefined && Object.hasOwn(osName, os);

export type Device = ReturnType<typeof device>;

export const total = <T>(list: ReadonlyArray<T>, get: (item: T) => number) =>
  list.reduce((sum, item) => sum + get(item), 0);
export const count = (n: number) =>
  Intl.NumberFormat("en", { notation: "compact", maximumFractionDigits: 1 }).format(n);
export const capacity = (gib: number) => (gib >= 1024 ? `${(gib / 1024).toFixed(1)} TiB` : `${+gib.toFixed(1)} GiB`);
/** How full a volume is in percent. It reads 100 only when nothing is free, so a few GiB on a large disk still show. */
export const diskUsed = ({ free, total }: { free: number; total: number }) =>
  free > 0 ? Math.min(99, Math.round(100 - (100 * free) / total)) : 100;
/** How the dashboard writes a value a machine or service did not send. */
export const absent = "–";
export const rate = (kib: number | null) =>
  kib === null ? absent : kib >= 1024 ? `${+(kib / 1024).toFixed(1)} MiB/s` : `${+kib.toFixed(1)} KiB/s`;
export const percent = (n: number | null) => (n === null ? absent : `${Math.round(n)}%`);

export function age(seconds: number) {
  if (!Number.isFinite(seconds)) {
    return "Never";
  }
  if (seconds < 60) {
    return `${Math.max(0, Math.floor(seconds))}s ago`;
  }
  if (seconds < 3600) {
    return `${Math.floor(seconds / 60)}m ago`;
  }
  if (seconds < 86_400) {
    return `${Math.floor(seconds / 3600)}h ago`;
  }
  return `${Math.floor(seconds / 86_400)}d ago`;
}

export const lastHour = (now: number) =>
  Array.from({ length: 60 }, (_, i) => (Math.floor(now / minute) - 59 + i) * minute);
/** The newest accepted report's summary, unless its collection failed. */
export const rigStatus = ({ rig }: Pick<Host, "rig">) => (rig && !("failed" in rig) ? rig : null);
export const offline = (machine: Device) => machine.age >= staleAfter / 1000;
/** A machine that sends Rig reports, accepted or not, and has never run a worker, so it has no heartbeat to miss. */
export const reportsOnly = ({ seen, lastReport, reportRejection }: Pick<Host, "seen" | "lastReport" | "reportRejection">) =>
  seen === null && (lastReport !== null || reportRejection !== undefined);
/**
 * Splits a report log, newest first, into the reports worth reading and the repeats: an ok sync or apply with the
 * same event, verdict, config head and summary as the machine's previous report in the log. A report says nothing
 * about what its own run changed, so a repeat is only the same result, and a first report always stays in sight.
 */
export function eventful<R extends Pick<ReportEvent, "event" | "verdict" | "head" | "summary"> & { id: string }>(
  log: ReadonlyArray<R>,
) {
  const isQuiet = (report: R, i: number) => {
    const previous = log.slice(i + 1).find((older) => older.id === report.id);
    const routine = report.event === "sync" || report.event === "apply";
    return (
      routine &&
      report.verdict === "ok" &&
      previous !== undefined &&
      (["event", "verdict", "head", "summary"] as const).every((key) => previous[key] === report[key])
    );
  };
  return { shown: log.filter((report, i) => !isQuiet(report, i)), quiet: log.filter(isQuiet) };
}
/** A machine has profile, sync and apply values only from a full status. */
export const reported = (machine: Device) => rigStatus(machine.host) !== null;
/** The agents that read a skills folder, or the folder itself when no known agent does. */
export const agentsOf = (folder: string): ReadonlyArray<string> =>
  agentsByFolder.get(folder.replaceAll("\\", "/")) ?? [folder];
/** How a machine card names a skills folder no inventory entry covers, such as "Codex / OpenCode". */
export const folderLabel = (folder: string) => agentsOf(folder).join(" / ");
/** The agents a name from folderLabel or the inventory stands for. */
export const agentsIn = (label: string) => label.split(" / ");

/** The agents a machine card names: each one the inventory found, then each skills folder none of them reads. */
export function agentLabels(found: ReadonlyArray<string>, folders: ReadonlyArray<string>) {
  const inventory = new Set(found);
  const names = new Set(inventory);
  for (const folder of folders) {
    if (!agentsOf(folder).some((reader) => inventory.has(reader))) {
      names.add(folderLabel(folder));
    }
  }
  return [...names];
}

/** Each minute of the last hour with the machine's reading in it, or undefined when no heartbeat arrived in it. */
export function minutes({ readings: { from, read, write, busy } }: Pick<Host, "readings">, now: number) {
  return lastHour(now).map((at) => {
    const i = (at - from) / minute;
    const load = busy[i];
    return load === undefined || load === null ? undefined : { read: read[i] ?? null, write: write[i] ?? null, busy: load };
  });
}

/** CPU or memory use in percent for each minute of the last hour, or null for a minute without a reading. */
export const usage = ({ readings }: Pick<Host, "readings">, of: "cpu" | "ram", now: number) =>
  lastHour(now).map((at) => readings[of][(at - readings.from) / minute] ?? null);

const fullMemory = 95;
/** Whether at least 95% of the memory was in use in each of the last five minutes. One minute may lack a reading. */
function memoryFull(host: Host, now: number) {
  const recent = usage(host, "ram", now).slice(-6).filter((n) => n !== null).slice(-5);
  return recent.length === 5 && recent.every((n) => n >= fullMemory);
}

/** Since when a full memory is known to be full. Null means for the whole hour of readings. One minute may lack one. */
export function fullSince(host: Pick<Host, "readings">, now: number) {
  const ram = usage(host, "ram", now);
  let first = ram.length;
  for (let i = first - 1; i >= 0 && first - i <= 2; i--) {
    const reading = ram[i];
    if (reading !== null) {
      if (reading < fullMemory) {
        break;
      }
      first = i;
    }
  }
  return first <= 1 ? null : (lastHour(now)[first] ?? now);
}

export function io(machine: Device, now = Date.now()) {
  return minutes(machine.host, now).map((reading) => [reading?.read ?? null, reading?.write ?? null] as const);
}

export function device(host: Host, now: number) {
  const s = rigStatus(host);
  const info = host.info;
  const reading = info?.sample;
  const age = host.seen ? (now - host.seen) / 1000 : Infinity;
  // What the machine did when it was last heard is not what it does now. Its size and free space still hold.
  const current = age < staleAfter / 1000 ? reading : undefined;
  const os: OS = reading?.os ?? (isOS(s?.os) ? s.os : "unknown");
  const badge = badgeOf(host.id, host.badge);
  const ignored: NonNullable<Host["awaiting"]> = [];
  return {
    host,
    /** What it offers for projects the operator chose not to be asked about, which are then not under `awaiting`. */
    ignored,
    name: host.id,
    os,
    arch: reading?.arch ?? "",
    chip: reading?.chip ?? absent,
    system: reading?.system ?? (reportsOnly(host) ? "Reports only" : "No heartbeat yet"),
    cores: reading?.cores ?? 0,
    cpu: current?.cpu ?? null,
    gpu: current?.gpu ?? null,
    memory: reading?.memory ?? 0,
    ram: current?.ram ?? null,
    memoryFull: current !== undefined && memoryFull(host, now),
    volume: reading?.volume ?? absent,
    free: reading?.free ?? 0,
    total: reading?.total ?? 0,
    reserve: info?.reserve ?? 0,
    cpuTemp: current?.cpuTemp ?? null,
    gpuTemp: current?.gpuTemp ?? null,
    fan: current?.gpuFan ?? null,
    power: current?.power ?? absent,
    read: current?.read ?? null,
    write: current?.write ?? null,
    received: current?.received ?? null,
    sent: current?.sent ?? null,
    age,
    syncAt: s?.syncAt ? Date.parse(s.syncAt) : null,
    profile: s?.profile || "Unassigned",
    revision: s?.head.slice(0, 8) || absent,
    version: host.rig?.version || absent,
    sync: s?.sync ?? "never",
    timer: s?.timer ?? "unknown",
    upgrade: s?.upgrade ?? "never",
    slots: info?.offers.length ? info.slots : 0,
    reserved: host.reserved || !!(info?.sample.battery && !info.onBattery),
    agents: host.agents,
    badge,
    accent: colors[badge.color].value,
  };
}

export function chosenBadge(machine: Device): BadgeChoice | null {
  return machine.host.badge ? machine.badge : null;
}

export function rebadge(machine: Device, choice: BadgeChoice | null): Device {
  const badge = choice ? badgeOf(machine.name, choice) : autoBadge(machine.name);
  return { ...machine, badge, accent: colors[badge.color].value };
}

/** Where the rig reports stand, apart from the worker's heartbeat. `accepted` is when the hub last stored one. */
export type ReportState =
  | { kind: "none" }
  | { kind: "rejected"; rejection: ReportRejection; accepted: number | null }
  | { kind: "failed" | "stale" | "accepted"; accepted: number };

type Reporting = Pick<Host, "seen" | "rig" | "lastReport" | "reportRejection" | "interval">;

// A machine without a worker is usually a PC or laptop that is off at night and over a weekend.
const reportsOnlyLimit = 72 * 60 * minute;

function scheduled(host: Reporting) {
  const timer = rigStatus(host)?.timer;
  if (timer === "on" || timer === "outdated") {
    return true;
  }
  // Rig may add timer states. An older scheduled event may predate a removed timer.
  return timer !== "off" && host.lastReport?.source === "scheduled";
}

export function reportState(host: Reporting, now: number): ReportState {
  const accepted = host.lastReport?.at ?? null;
  if (host.reportRejection) {
    return { kind: "rejected", rejection: host.reportRejection, accepted };
  }
  if (accepted === null) {
    return { kind: "none" };
  }
  if (host.rig && "failed" in host.rig) {
    return { kind: "failed", accepted };
  }
  const intervals = host.interval * 3000;
  const limit = reportsOnly(host) ? Math.max(intervals, reportsOnlyLimit) : intervals;
  const overdue = scheduled(host) && now - accepted >= limit;
  return { kind: overdue ? "stale" : "accepted", accepted };
}

const reportRank = { none: 0, accepted: 1, stale: 2, failed: 3, rejected: 4 } satisfies Record<
  ReportState["kind"],
  number
>;

/** The worst report state across the fleet, so one refused machine is not hidden by the others. */
export const fleetReport = (hosts: ReadonlyArray<Reporting>, now: number) =>
  hosts.reduce<ReportState["kind"]>((worst, host) => {
    const kind = reportState(host, now).kind;
    return reportRank[kind] > reportRank[worst] ? kind : worst;
  }, "none");

type Advice = { message: string; check?: string; guide?: string };

/** Why the hub refused the latest report and what to do on the machine, or on the hub when the sender is newer. */
export function rejectionAdvice(rejection: ReportRejection, id: string, expected?: number): Advice {
  const sender = rejection.version ? `Rig ${rejection.version}` : "Rig";
  switch (rejection.reason) {
    case "schema": {
      const sent = rejection.schema;
      if (sent === undefined || expected === undefined) {
        const wants = expected === undefined ? "" : ` Argus expects schema ${expected}.`;
        return { message: `${sender} sent a schema Argus cannot read.${wants}`, check: "aqt-rig --version" };
      }
      if (sent === expected) {
        return {
          message: `Argus now reads schema ${sent} from ${sender}. Check for a fresh report after the next normal sync or apply on ${id}.`,
        };
      }
      const mismatch = `${sender} sent schema ${sent}. Argus expects schema ${expected}.`;
      if (sent > expected) {
        return { message: `${mismatch} Update Argus to a build that supports schema ${sent}.` };
      }
      if (sent === 7 && expected === 8) {
        return {
          message: `${mismatch} Upgrade Rig on ${id} to 0.6.0. The timer stores the binary path. If sync is scheduled, run aqt-rig timer off before upgrading and aqt-rig timer on with the new binary afterward.`,
          check: "aqt-rig --version",
          guide: "https://github.com/Aquitano/aqt-rig/blob/v0.6.0/docs/releases/v0.6.0.md#upgrading-from-050",
        };
      }
      // 0.6.0 is the only release known to send schema 8. Other schemas get advice without a version.
      const release = expected === 8 ? " to 0.6.0" : "";
      return {
        message: `${mismatch} Upgrade Rig on ${id}${release}, then check the next sync.`,
        check: "aqt-rig --version",
      };
    }
    case "headers":
      return {
        message: `${sender} sent a report without valid X-Aqt-Rig-Event or X-Aqt-Rig-Source headers. Check that any proxy in front of Argus forwards them.`,
      };
    case "body":
      return {
        message: `${sender} sent a report Argus cannot read. Run this on ${id} to see the status it sends.`,
        check: "aqt-rig status --json",
      };
    case "identity":
      return {
        message: `${sender} used the ${id} worker token but sent another machine.id. Set machine.id to ${id} on that machine, or give the other machine its own worker token.`,
        check: "aqt-rig status --json",
      };
  }
}

function severity(code: HubCode): Finding["severity"] {
  switch (code) {
    case "report-rejected":
    case "status-failed":
      return "failing";
    // The hub cannot tell a closed laptop from a dead machine, so an absent worker only needs attention.
    case "offline":
    case "report-overdue":
    case "inventory-failed":
    case "disk-below-reserve":
    case "disk-nearly-full":
    case "reboot-required":
      return "attention";
  }
}

const severityRank = { failing: 0, attention: 1 } satisfies Record<Finding["severity"], number>;

/** What issues() reads of a machine. The poll's query supplies all of it without loading a report body. */
export type Facts = Pick<Host, "id" | "seen" | "info" | "interval" | "rig" | "lastReport" | "reportRejection"> & {
  /** The findings of the newest accepted report. */
  reported: ReadonlyArray<{ severity: Finding["severity"]; code: string; message: string }>;
};

/** A machine's findings at `now`: the hub's own in a fixed order, then the report's, failing ones first. */
export function issues(facts: Facts, now: number, reportSchema?: number): Array<Finding> {
  const { id, seen, info, rig, lastReport } = facts;
  const found: Array<Finding> = [];
  const add = (code: HubCode, details: Advice & { since?: number }) =>
    found.push({ source: "hub", code, severity: severity(code), ...details });
  const report = reportState(facts, now);
  // The rejection is current, while the rest comes from the last report the hub accepted.
  if (report.kind === "rejected") {
    add("report-rejected", { since: report.rejection.at, ...rejectionAdvice(report.rejection, id, reportSchema) });
  }
  if (rig && "failed" in rig) {
    add("status-failed", { message: rig.failed, since: lastReport?.at, check: "aqt-rig status --json" });
  }
  const away = seen !== null && now - seen >= staleAfter;
  if (away) {
    add("offline", { message: "Check that argus-worker runs on the machine and can reach the hub.", since: seen });
  } else if (report.kind === "stale") {
    add("report-overdue", {
      message: reportsOnly(facts)
        ? "No rig report has arrived for at least three days. Check that the machine is on and its timer runs."
        : "Three sync intervals have passed since the last rig report.",
      since: report.accepted,
      check: "aqt-rig status",
    });
  }
  if (info?.inventoryError) {
    add("inventory-failed", { message: info.inventoryError });
  }
  if (info) {
    const { free, total, volume } = info.sample;
    if (free < info.reserve) {
      add("disk-below-reserve", {
        message: `${capacity(free)} free on ${volume}, and Forge needs at least ${capacity(info.reserve)}.`,
      });
    } else if (free < total / 10) {
      add("disk-nearly-full", {
        message: `${capacity(free)} of ${capacity(total)} free on ${volume}, less than 10%.`,
      });
    }
    if (info.sample.rebootRequired) {
      add("reboot-required", { message: "An installed update takes effect after the next reboot." });
    }
  }
  for (const { severity, code, message } of facts.reported) {
    found.push({ source: "rig", code, severity, message, check: "aqt-rig status" });
  }
  return found.toSorted((a, b) => severityRank[a.severity] - severityRank[b.severity]);
}
