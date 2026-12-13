import { minute, staleAfter, type BadgeChoice, type Host, type Status } from "../contract/index.ts";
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

export function issues(machine: Device, now: number) {
  const host = machine.host;
  if (!host) {
    return [];
  }
  const result: Array<Finding> = [];
  const add = (issue: string, cause: string, kind: Finding["kind"] = "sync", check = "aqt-rig status --json") =>
    result.push({ id: host.id, issue, cause, kind, check });
  if (host.info?.inventoryError) {
    add("Agent inventory failed", host.info.inventoryError, "agent", "");
  }
  if (host.report && !("health" in host.report)) {
    add("Status collection failed", host.report.error);
  }
  for (const f of status(host)?.health.findings ?? []) {
    add(f.code.replaceAll("-", " "), f.message, findingKind(f.code));
  }
  if (host.history[0] && now - host.history[0].at >= host.interval * 3000) {
    add("No recent report", "Three sync intervals have passed since the last rig report.");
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
