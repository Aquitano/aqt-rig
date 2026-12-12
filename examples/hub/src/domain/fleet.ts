import {
  minute,
  staleAfter,
  type BadgeChoice,
  type Host,
  type ReportRejection,
  type Status,
} from "../contract/index.ts";
import { autoBadge, badgeOf, colors, sameBadge } from "./identity.ts";
import { sampleIo, sampleMachines } from "./sample.ts";

const skillFolders = {
  "~/.agents/skills": "Codex",
  "~/.claude/skills": "Claude",
  "~/.config/opencode/skills": "OpenCode",
  "~/.cursor/skills": "Cursor",
  "~/.pi/agent/skills": "Pi",
} as const;
export type Agent = (typeof skillFolders)[keyof typeof skillFolders];
const agentByFolder = new Map<string, Agent>(Object.entries(skillFolders));

export type OS = Status["machine"]["os"] | "unknown";
export const osName = { linux: "Linux", mac: "macOS", windows: "Windows", unknown: "Unknown" } satisfies Record<
  OS,
  string
>;

export type Device = Omit<ReturnType<typeof device>, "host"> & { host?: Host };

export type Finding = {
  id: string;
  issue: string;
  cause: string;
  check: string;
  kind: "sync" | "disk" | "upgrade" | "timer" | "agent";
  rejected?: boolean;
  guide?: string;
};

export const total = <T>(list: ReadonlyArray<T>, get: (item: T) => number) =>
  list.reduce((sum, item) => sum + get(item), 0);
export const count = (n: number) =>
  Intl.NumberFormat("en", { notation: "compact", maximumFractionDigits: 1 }).format(n);
export const capacity = (gib: number) => (gib >= 1024 ? `${(gib / 1024).toFixed(1)} TiB` : `${+gib.toFixed(1)} GiB`);
export const rate = (kib: number | null) =>
  kib === null ? "N/A" : kib >= 1024 ? `${+(kib / 1024).toFixed(1)} MiB/s` : `${+kib.toFixed(1)} KiB/s`;
export const percent = (n: number | null) => (n === null ? "N/A" : `${Math.round(n)}%`);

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
export const status = (host?: Host) => (host?.report && "health" in host.report ? host.report : null);
export const offline = (machine: Device) => machine.age >= staleAfter / 1000;
/** A sample machine carries its own profile, sync and apply values. A live one has them only from a full status. */
export const reported = (machine: Device) => !machine.host || status(machine.host) !== null;
export const agentName = (folder: string) => agentByFolder.get(folder.replaceAll("\\", "/")) ?? folder;

export function io(machine: Device, offset = 0, now = Date.now()) {
  if (!machine.host) {
    return sampleIo(machine, offset);
  }
  const readings = new Map(machine.host.readings.map((reading) => [reading.at, reading]));
  return lastHour(now).map((at) => {
    const reading = readings.get(at);
    return [reading?.read ?? null, reading?.write ?? null] as const;
  });
}

export function device(host: Host, now: number) {
  const s = status(host);
  const info = host.info;
  const reading = info?.sample;
  const os: OS = reading?.os ?? s?.machine.os ?? "unknown";
  const badge = badgeOf(host.id, host.badge);
  const names = new Set<string>(info?.inventory?.map((a) => a.agent));
  for (const agent of s?.skills.agents ?? []) {
    names.add(agentName(agent.name));
  }
  return {
    host,
    name: host.id,
    os,
    arch: reading?.arch ?? "",
    chip: reading?.chip ?? "No hardware report",
    system: reading?.system ?? "Awaiting worker",
    cores: reading?.cores ?? 0,
    cpu: reading?.cpu ?? null,
    gpu: reading?.gpu ?? null,
    memory: reading?.memory ?? 0,
    ram: reading?.ram ?? 0,
    volume: reading?.volume ?? "No volume report",
    free: reading?.free ?? 0,
    total: reading?.total ?? 0,
    reserve: info?.reserve ?? 0,
    cpuTemp: reading?.cpuTemp ?? null,
    gpuTemp: reading?.gpuTemp ?? null,
    fan: reading?.gpuFan ?? null,
    power: reading?.power ?? "N/A",
    received: reading?.received ?? null,
    sent: reading?.sent ?? null,
    age: host.seen ? (now - host.seen) / 1000 : Infinity,
    syncMinutes: s?.sync.last_attempt_at ? (now - Date.parse(s.sync.last_attempt_at)) / minute : Infinity,
    profile: s?.machine.profile || "Unassigned",
    revision: s?.apply.head.slice(0, 8) || "Not applied",
    version: host.report?.machine.aqt_rig_version || "Unknown",
    sync: s?.sync.state ?? "never",
    timer: s?.timer.state ?? "unknown",
    upgrade: s?.upgrade.state ?? "never",
    slots: info?.offers.length ? info.slots : 0,
    reserved: host.reserved || !!(info?.sample.battery && !info.onBattery),
    agents: [...names],
    badge,
    accent: colors[badge.color].value,
  };
}

/** The look Auto gives: derived from the ID for a live machine, the original look for a sample one. */
export function defaultBadge(machine: Device): BadgeChoice {
  const sample = machine.host ? undefined : sampleMachines.find((m) => m.name === machine.name);
  return sample?.badge ?? autoBadge(machine.name);
}

export function chosenBadge(machine: Device): BadgeChoice | null {
  if (machine.host) {
    return machine.host.badge ? machine.badge : null;
  }
  return sameBadge(machine.badge, defaultBadge(machine)) ? null : machine.badge;
}

export function rebadge(machine: Device, choice: BadgeChoice | null): Device {
  const badge = choice ? badgeOf(machine.name, choice) : defaultBadge(machine);
  return { ...machine, badge, accent: colors[badge.color].value };
}

const findingKind = (code: string): Finding["kind"] =>
  code.startsWith("timer") ? "timer" : code.startsWith("upgrade") ? "upgrade" : "sync";

/** Where the rig reports stand, apart from the worker's heartbeat. `accepted` is when the hub last stored one. */
export type ReportState =
  | { kind: "none" }
  | { kind: "rejected"; rejection: ReportRejection; accepted: number | null }
  | { kind: "failed" | "stale" | "accepted"; accepted: number };

function scheduled(host: Host) {
  switch (status(host)?.timer.state ?? "unknown") {
    case "on":
    case "outdated":
      return true;
    case "off":
      return false;
    case "unknown":
      // Older scheduled events may predate a removed timer.
      return host.history[0]?.source === "scheduled";
  }
}

export function reportState(host: Host, now: number): ReportState {
  const accepted = host.history[0]?.at ?? null;
  if (host.reportRejection) {
    return { kind: "rejected", rejection: host.reportRejection, accepted };
  }
  if (accepted === null) {
    return { kind: "none" };
  }
  if (host.report && !("health" in host.report)) {
    return { kind: "failed", accepted };
  }
  const overdue = scheduled(host) && now - accepted >= host.interval * 3000;
  return { kind: overdue ? "stale" : "accepted", accepted };
}

/** An absent report is quiet because reporting is optional. Only an accepted one is healthy. */
export const reportTone = {
  none: "muted",
  accepted: "",
  stale: "amber",
  failed: "amber",
  rejected: "amber",
} as const satisfies Record<ReportState["kind"], string>;

const reportRank = { none: 0, accepted: 1, stale: 2, failed: 3, rejected: 4 } satisfies Record<
  ReportState["kind"],
  number
>;

/** The worst report state across the fleet, so one refused machine is not hidden by the others. */
export const fleetReport = (hosts: ReadonlyArray<Host>, now: number) =>
  hosts.reduce<ReportState["kind"]>((worst, host) => {
    const kind = reportState(host, now).kind;
    return reportRank[kind] > reportRank[worst] ? kind : worst;
  }, "none");

/** Why the hub refused the latest report and what to do on the machine, or on the hub when the sender is newer. */
export function rejectionAdvice(
  rejection: ReportRejection,
  id: string,
  expected?: number,
): Pick<Finding, "issue" | "cause" | "check" | "guide"> {
  const sender = rejection.version ? `Rig ${rejection.version}` : "Rig";
  switch (rejection.reason) {
    case "schema": {
      const sent = rejection.schema;
      if (sent === undefined || expected === undefined) {
        const wants = expected === undefined ? "" : ` Argus expects schema ${expected}.`;
        return {
          issue: "Rig report rejected for its schema",
          cause: `${sender} sent a schema Argus cannot read.${wants}`,
          check: "aqt-rig --version",
        };
      }
      if (sent === expected) {
        return {
          issue: `Earlier Rig report rejected for schema ${sent}`,
          cause: `Argus now reads schema ${sent} from ${sender}. Check for a fresh report after the next normal sync or apply on ${id}.`,
          check: "",
        };
      }
      const issue = `Rig report rejected for schema ${sent}`;
      const mismatch = `${sender} sent schema ${sent}. Argus expects schema ${expected}.`;
      if (sent > expected) {
        return { issue, cause: `${mismatch} Update Argus to a build that supports schema ${sent}.`, check: "" };
      }
      if (sent === 7 && expected === 8) {
        return {
          issue,
          cause: `${mismatch} Upgrade Rig on ${id} to 0.6.0. The timer stores the binary path. If sync is scheduled, run aqt-rig timer off before upgrading and aqt-rig timer on with the new binary afterward.`,
          check: "aqt-rig --version",
          guide: "https://github.com/Aquitano/aqt-rig/blob/v0.6.0/docs/releases/v0.6.0.md#upgrading-from-050",
        };
      }
      // 0.6.0 is the only release known to send schema 8. Other schemas get advice without a version.
      const release = expected === 8 ? " to 0.6.0" : "";
      return {
        issue,
        cause: `${mismatch} Upgrade Rig on ${id}${release}, then check the next sync.`,
        check: "aqt-rig --version",
      };
    }
    case "headers":
      return {
        issue: "Rig report rejected for its headers",
        cause: `${sender} sent a report without valid X-Aqt-Rig-Event or X-Aqt-Rig-Source headers. Check that any proxy in front of Argus forwards them.`,
        check: "",
      };
    case "body":
      return {
        issue: "Rig report rejected as invalid",
        cause: `${sender} sent a report Argus cannot read. Run this on ${id} to see the status it sends.`,
        check: "aqt-rig status --json",
      };
    case "identity":
      return {
        issue: "Rig report rejected for another machine ID",
        cause: `${sender} used the ${id} worker token but sent another machine.id. Set machine.id to ${id} on that machine, or give the other machine its own worker token.`,
        check: "aqt-rig status --json",
      };
  }
}

export function issues(machine: Device, now: number, reportSchema?: number) {
  const host = machine.host;
  if (!host) {
    return [];
  }
  const result: Array<Finding> = [];
  const add = (issue: string, cause: string, kind: Finding["kind"] = "sync", check = "aqt-rig status --json") =>
    result.push({ id: host.id, issue, cause, kind, check });
  // The rejection is current, while the findings below come from the last report the hub accepted.
  if (host.reportRejection) {
    result.push({
      id: host.id,
      kind: "sync",
      rejected: true,
      ...rejectionAdvice(host.reportRejection, host.id, reportSchema),
    });
  } else if (reportState(host, now).kind === "stale") {
    add("No recent report", "Three sync intervals have passed since the last rig report.");
  }
  if (host.info?.inventoryError) {
    add("Agent inventory failed", host.info.inventoryError, "agent", "");
  }
  if (host.report && !("health" in host.report)) {
    add("Status collection failed", host.report.error);
  }
  for (const f of status(host)?.health.findings ?? []) {
    add(f.code.replaceAll("-", " "), f.message, findingKind(f.code));
  }
  if (host.seen && offline(machine)) {
    add(
      "Worker offline",
      `Last telemetry received ${age(machine.age)}. Check the collector process and its connection to the hub.`,
      "sync",
      "",
    );
  }
  if (machine.total && machine.free < machine.reserve) {
    add(
      `${capacity(machine.free)} free on ${machine.volume}`,
      `Forge needs at least ${capacity(machine.reserve)} free.`,
      "disk",
      "",
    );
  }
  return result;
}
