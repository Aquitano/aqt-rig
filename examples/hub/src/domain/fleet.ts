import type { BadgeChoice, Host, Status } from "../contract";
import { autoBadge, badgeOf, colors, sameBadge } from "./identity.ts";

export const agents = ["Claude", "Codex", "OpenCode", "Cursor", "Pi"] as const;
export type Agent = (typeof agents)[number];
export type OS = Status["machine"]["os"] | "unknown";
export const osName = { linux: "Linux", mac: "macOS", windows: "Windows", unknown: "Unknown" } satisfies Record<
  OS,
  string
>;

export type Device = {
  name: string;
  os: OS;
  system: string;
  arch: string;
  chip: string;
  cores: number;
  cpu: number | null;
  gpu: number | null;
  memory: number;
  ram: number;
  volume: string;
  free: number;
  total: number;
  reserve: number;
  cpuTemp: number | null;
  gpuTemp: number | null;
  fan: number | null;
  power: string;
  received: number | null;
  sent: number | null;
  age: number;
  syncMinutes: number;
  profile: string;
  revision: string;
  version: string;
  sync: Status["sync"]["state"];
  timer: Status["timer"]["state"];
  upgrade: Status["upgrade"]["state"];
  agents: readonly string[];
  slots: number;
  reserved: boolean;
  badge: BadgeChoice;
  accent: string;
  host?: Host;
};

export const baseline = "8fa488ca";
export const sampleMachines: Device[] = [
  {
    name: "Atlas",
    os: "linux",
    system: "Ubuntu 24.04 · VPS",
    arch: "x64",
    chip: "AMD EPYC",
    cores: 8,
    cpu: 67,
    gpu: null,
    memory: 16,
    ram: 61,
    volume: "/",
    free: 18.4,
    total: 160,
    reserve: 25,
    cpuTemp: null,
    gpuTemp: null,
    fan: null,
    power: "Virtual",
    received: 312,
    sent: 4096,
    age: 4,
    syncMinutes: 2,
    profile: "build",
    revision: baseline,
    version: "0.6.1",
    sync: "ok",
    timer: "on",
    upgrade: "ok",
    agents: ["Claude", "Codex", "OpenCode"],
    slots: 3,
    reserved: false,
    badge: { icon: 0, color: 0 },
    accent: colors[0].value,
  },
  {
    name: "Haven",
    os: "linux",
    system: "Debian 13 · VPS",
    arch: "x64",
    chip: "Intel Xeon",
    cores: 4,
    cpu: 33,
    gpu: null,
    memory: 8,
    ram: 44,
    volume: "/data",
    free: 1458,
    total: 2048,
    reserve: 100,
    cpuTemp: null,
    gpuTemp: null,
    fan: null,
    power: "Virtual",
    received: 912,
    sent: 183,
    age: 3,
    syncMinutes: 1,
    profile: "server",
    revision: baseline,
    version: "0.6.1",
    sync: "ok",
    timer: "on",
    upgrade: "ok",
    agents: ["Claude", "Codex", "Pi"],
    slots: 2,
    reserved: false,
    badge: { icon: 1, color: 1 },
    accent: colors[1].value,
  },
  {
    name: "Juniper",
    os: "mac",
    system: "MacBook Pro · macOS",
    arch: "arm64",
    chip: "Apple M4 Pro",
    cores: 14,
    cpu: 48,
    gpu: 24,
    memory: 48,
    ram: 56,
    volume: "Macintosh HD",
    free: 295,
    total: 994,
    reserve: 80,
    cpuTemp: 63,
    gpuTemp: 49,
    fan: 2140,
    power: "Charging",
    received: 316,
    sent: 75,
    age: 5,
    syncMinutes: 14,
    profile: "mac",
    revision: "c28770ed",
    version: "0.6.1",
    sync: "blocked",
    timer: "on",
    upgrade: "ok",
    agents,
    slots: 2,
    reserved: false,
    badge: { icon: 2, color: 2 },
    accent: colors[2].value,
  },
  {
    name: "Selene",
    os: "mac",
    system: "MacBook Air · macOS",
    arch: "arm64",
    chip: "Apple M2",
    cores: 8,
    cpu: 8,
    gpu: 5,
    memory: 16,
    ram: 36,
    volume: "Macintosh HD",
    free: 182,
    total: 494,
    reserve: 50,
    cpuTemp: 41,
    gpuTemp: 38,
    fan: null,
    power: "Battery · 39%",
    received: 37,
    sent: 4,
    age: 7,
    syncMinutes: 24,
    profile: "travel",
    revision: baseline,
    version: "0.6.0",
    sync: "ok",
    timer: "outdated",
    upgrade: "ok",
    agents: ["Claude", "Codex", "Cursor"],
    slots: 1,
    reserved: true,
    badge: { icon: 3, color: 3 },
    accent: colors[3].value,
  },
  {
    name: "Ember",
    os: "windows",
    system: "Windows 11 · Desktop",
    arch: "x64",
    chip: "AMD Ryzen 9",
    cores: 16,
    cpu: 54,
    gpu: 78,
    memory: 64,
    ram: 72,
    volume: "C:\\",
    free: 421.2,
    total: 1863,
    reserve: 150,
    cpuTemp: 68,
    gpuTemp: 72,
    fan: 1330,
    power: "AC power",
    received: 1235,
    sent: 281,
    age: 2,
    syncMinutes: 3,
    profile: "desktop",
    revision: baseline,
    version: "0.6.1",
    sync: "ok",
    timer: "on",
    upgrade: "failed",
    agents,
    slots: 3,
    reserved: false,
    badge: { icon: 4, color: 4 },
    accent: colors[4].value,
  },
];

export const total = <T>(list: readonly T[], get: (item: T) => number) =>
  list.reduce((sum, item) => sum + get(item), 0);
export const count = (n: number) =>
  Intl.NumberFormat("en", { notation: "compact", maximumFractionDigits: 1 }).format(n);
export const capacity = (gib: number) => (gib >= 1024 ? `${(gib / 1024).toFixed(1)} TiB` : `${+gib.toFixed(1)} GiB`);
export const rate = (kib: number | null) =>
  kib === null ? "N/A" : kib >= 1024 ? `${+(kib / 1024).toFixed(1)} MiB/s` : `${+kib.toFixed(1)} KiB/s`;

export function waveform(seed: number, length = 60) {
  let index = seed;
  return Array.from({ length }, () => {
    index = (index * 16807) % 2147483647;
    return index / 2147483647;
  });
}

export function io(machine: Device, offset = 0, now = Date.now()) {
  if (machine.host) {
    const readings = new Map(machine.host.readings.map((r) => [r.at, r]));
    return lastHour(now).map((at) => {
      const sample = readings.get(at);
      return [sample?.read ?? null, sample?.write ?? null] as const;
    });
  }
  const scale = machine.name === "Ember" ? 64 : machine.name === "Haven" ? 44 : 8;
  const seed = machine.name.charCodeAt(0) * 733 + offset;
  const reads = waveform(seed);
  const writes = waveform(seed + 1921);
  return reads.map(
    (r, i) =>
      [Math.round(1024 * scale * (0.03 + r ** 2)), Math.round(1024 * scale * (0.015 + 0.63 * writes[i] ** 2))] as const,
  );
}

export const sampleFindings = [
  {
    id: "Juniper",
    issue: "Sync blocked on a local branch",
    cause: "The config checkout is on feature/editor. Sync follows main. Finish the local work and return to main.",
    check: "aqt-rig status",
    kind: "sync",
  },
  {
    id: "Atlas",
    issue: "18.4 GiB free on /",
    cause: "Free space is below the 25 GiB reserve. Forge will let current tasks finish and stop assigning new ones.",
    check: "df -h /",
    kind: "disk",
  },
  {
    id: "Ember",
    issue: "Tool upgrade failed",
    cause: "The last mise upgrade could not reach the registry. The next scheduled sync will retry when due.",
    check: "aqt-rig upgrade --dry-run",
    kind: "upgrade",
  },
  {
    id: "Selene",
    issue: "Timer needs updating",
    cause: "The existing timer still points to an earlier rig binary. Review the job before running aqt-rig timer on.",
    check: "aqt-rig status",
    kind: "timer",
  },
  {
    id: "Haven",
    issue: "Codex is missing pdf-tools",
    cause: "The skill requires pdftotext. After it is installed, the next apply can link pdf-tools.",
    check: "aqt-rig status --json",
    kind: "agent",
  },
] as const;

export type Finding = {
  id: string;
  issue: string;
  cause: string;
  check: string;
  kind: (typeof sampleFindings)[number]["kind"];
};

export function age(seconds: number) {
  if (!Number.isFinite(seconds)) return "Never";
  if (seconds < 60) return `${Math.max(0, Math.floor(seconds))}s ago`;
  if (seconds < 3600) return `${Math.floor(seconds / 60)}m ago`;
  if (seconds < 86400) return `${Math.floor(seconds / 3600)}h ago`;
  return `${Math.floor(seconds / 86400)}d ago`;
}

export const lastHour = (now: number) =>
  Array.from({ length: 60 }, (_, i) => (Math.floor(now / 60000) - 59 + i) * 60000);
export const status = (host?: Host) => (host?.report && "health" in host.report ? host.report : null);
export const percent = (n: number | null) => (n === null ? "N/A" : `${Math.round(n)}%`);

export function agentName(folder: string) {
  const locations: Record<string, string> = {
    "~/.agents/skills": "Codex",
    "~/.claude/skills": "Claude",
    "~/.config/opencode/skills": "OpenCode",
    "~/.cursor/skills": "Cursor",
    "~/.pi/agent/skills": "Pi",
  };
  return locations[folder.replaceAll("\\", "/")] ?? folder;
}

export function device(host: Host, now: number): Device {
  const s = status(host);
  const info = host.info;
  const reading = info?.sample;
  const badge = badgeOf(host.id, host.badge);
  const names = new Set(info?.inventory?.map((a) => a.agent));
  for (const agent of s?.skills.agents ?? []) names.add(agentName(agent.name));
  return {
    host,
    name: host.id,
    os: reading?.os ?? s?.machine.os ?? "unknown",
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
    syncMinutes: s?.sync.last_attempt_at ? (now - Date.parse(s.sync.last_attempt_at)) / 60000 : Infinity,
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
  if (machine.host) return autoBadge(machine.name);
  return sampleMachines.find((m) => m.name === machine.name)?.badge ?? autoBadge(machine.name);
}

export function chosenBadge(machine: Device): BadgeChoice | null {
  if (machine.host) return machine.host.badge ? machine.badge : null;
  return sameBadge(machine.badge, defaultBadge(machine)) ? null : machine.badge;
}

export function rebadge(machine: Device, choice: BadgeChoice | null): Device {
  const badge = choice ? badgeOf(machine.name, choice) : defaultBadge(machine);
  return { ...machine, badge, accent: colors[badge.color].value };
}

export function issues(machine: Device, now: number) {
  const h = machine.host;
  if (!h) return [];
  const result: Finding[] = [];
  const add = (issue: string, cause: string, kind: Finding["kind"] = "sync", check = "aqt-rig status --json") =>
    result.push({ id: h.id, issue, cause, kind, check });
  if (h.info?.inventoryError) add("Agent inventory failed", h.info.inventoryError, "agent", "");
  if (h.report && !("health" in h.report)) add("Status collection failed", h.report.error);
  for (const f of status(h)?.health.findings ?? []) {
    add(
      f.code.replaceAll("-", " "),
      f.message,
      f.code.startsWith("timer") ? "timer" : f.code.startsWith("upgrade") ? "upgrade" : "sync",
    );
  }
  if (h.history[0] && now - h.history[0].at >= h.interval * 3000)
    add("No recent report", "Three sync intervals have passed since the last rig report.");
  if (h.seen && machine.age >= 45)
    add(
      "Worker offline",
      `Last telemetry received ${age(machine.age)}. Check the collector process and its connection to the hub.`,
      "sync",
      "",
    );
  if (machine.total && machine.free < machine.reserve)
    add(
      `${capacity(machine.free)} free on ${machine.volume}`,
      `Forge needs at least ${capacity(machine.reserve)} free.`,
      "disk",
      "",
    );
  return result;
}
