import type { Job, JobDetail } from "../contract/index.ts";
import type { Agent, Device, Finding } from "./fleet.ts";
import { colors } from "./identity.ts";
import type { Alignment } from "./inventory.ts";
import type { Recipe } from "./work.ts";

const agents: Array<Agent> = ["Claude", "Codex", "OpenCode", "Cursor", "Pi"];
export const baseline = "8fa488ca";

const usual = {
  revision: baseline,
  version: "0.6.1",
  sync: "ok",
  timer: "on",
  upgrade: "ok",
  reserved: false,
  gpu: null,
  cpuTemp: null,
  gpuTemp: null,
  fan: null,
} satisfies Partial<Device>;

type Usual = keyof typeof usual;
type SampleDevice = Omit<Device, Usual | "badge" | "accent" | "host"> & Partial<Pick<Device, Usual>>;

const machines: Array<SampleDevice> = [
  {
    name: "Atlas",
    os: "linux",
    system: "Ubuntu 24.04 · VPS",
    arch: "x64",
    chip: "AMD EPYC",
    cores: 8,
    cpu: 67,
    memory: 16,
    ram: 61,
    volume: "/",
    free: 18.4,
    total: 160,
    reserve: 25,
    power: "Virtual",
    received: 312,
    sent: 4096,
    age: 4,
    syncMinutes: 2,
    profile: "build",
    agents: ["Claude", "Codex", "OpenCode"],
    slots: 3,
  },
  {
    name: "Haven",
    os: "linux",
    system: "Debian 13 · VPS",
    arch: "x64",
    chip: "Intel Xeon",
    cores: 4,
    cpu: 33,
    memory: 8,
    ram: 44,
    volume: "/data",
    free: 1458,
    total: 2048,
    reserve: 100,
    power: "Virtual",
    received: 912,
    sent: 183,
    age: 3,
    syncMinutes: 1,
    profile: "server",
    agents: ["Claude", "Codex", "Pi"],
    slots: 2,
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
    sync: "blocked",
    agents,
    slots: 2,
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
    power: "Battery · 39%",
    received: 37,
    sent: 4,
    age: 7,
    syncMinutes: 24,
    profile: "travel",
    version: "0.6.0",
    timer: "outdated",
    agents: ["Claude", "Codex", "Cursor"],
    slots: 1,
    reserved: true,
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
    upgrade: "failed",
    agents,
    slots: 3,
  },
];

export const sampleMachines: Array<Device> = machines.map((machine, look) => ({
  ...usual,
  ...machine,
  badge: { icon: look, color: look },
  accent: colors[look].value,
}));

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
] as const satisfies ReadonlyArray<Finding>;

export function waveform(seed: number, length = 60) {
  let index = seed;
  return Array.from({ length }, () => {
    index = (index * 16_807) % 2_147_483_647;
    return index / 2_147_483_647;
  });
}

export function sampleIo(machine: Device, offset: number) {
  const scale = machine.name === "Ember" ? 64 : machine.name === "Haven" ? 44 : 8;
  const seed = machine.name.charCodeAt(0) * 733 + offset;
  const writes = waveform(seed + 1921);
  return waveform(seed).map(
    (read, i) =>
      [
        Math.round(1024 * scale * (0.03 + read ** 2)),
        Math.round(1024 * scale * (0.015 + 0.63 * writes[i] ** 2)),
      ] as const,
  );
}

export function sampleAlignment(machine: Device, agent: string): Alignment {
  const files = machine.revision === baseline;
  const skills = (machine.name !== "Haven" || agent !== "Codex") && machine.name !== "Juniper";
  const skillNote = skills
    ? "Both managed skills match."
    : machine.name === "Haven"
      ? "pdf-tools needs pdftotext."
      : "The review skill differs.";
  return {
    agent,
    files,
    skills,
    observations: [files ? "AGENTS.md matches the baseline." : "AGENTS.md is on an older revision.", skillNote],
  };
}

export const sampleRecipes: Array<Recipe> = [
  { project: "aqt-rig", label: "Go tests", command: "mise run test", commit: "fe345cb0" },
  { project: "aqt-turnstash", label: "Type check", command: "bunx tsc --noEmit", commit: "da52c13e" },
  { project: "aqt-review", label: "Mac checks", command: "make check", os: "mac", commit: "ddfb135a" },
  { project: "dotfiles", label: "Mac validation", command: "aqt-rig validate", os: "mac", commit: "8fa488ca" },
  { project: "aqt-rig", label: "Windows checks", command: "mise run check", os: "windows", commit: "fe345cb0" },
];

export function sampleJob(task: Recipe, worker: string, created: number, state: Job["state"]): JobDetail {
  const queued = state === "queued";
  return {
    id: `sample-${created}`,
    state,
    created,
    project: task.project,
    task: task.label,
    commit: task.commit,
    started: queued ? null : created,
    finished: null,
    pin: queued ? worker : null,
    worker: queued ? null : worker,
    exitCode: null,
    error: null,
    bytes: 0,
    log: queued ? "Waiting for a pinned worker." : `Assigned to ${worker}\nRunning ${task.command}`,
  };
}

const demoPlan = [
  { running: ["Atlas", "Atlas", "Haven", "Juniper"], pin: "Atlas", queued: 7, succeeded: 12 },
  { running: ["Atlas", "Ember", "Ember"], pin: "Ember", queued: 12, succeeded: 3 },
  { running: [], pin: "Selene", queued: 3, succeeded: 2 },
  { running: [], pin: "Juniper", queued: 2, succeeded: 4 },
];

export function demoJobs() {
  let seq = Date.now() - 24_000;
  return demoPlan.flatMap(({ running, pin, queued, succeeded }, i) => {
    const task = sampleRecipes[i];
    return [
      ...running.map((worker) => sampleJob(task, worker, (seq -= 1500), "running")),
      ...Array.from({ length: queued }, () => sampleJob(task, pin, (seq -= 900), "queued")),
      ...Array.from({ length: succeeded }, (_, n) => {
        const job = sampleJob(task, running.length ? running[n % running.length] : pin, (seq -= 40_000), "succeeded");
        return { ...job, finished: seq + 14_000, exitCode: 0, log: `${job.log}\nSample run passed.` };
      }),
    ];
  });
}

const publishAfter = 12_000;
const succeedAfter = 16_000;
const handoffStart = (job: JobDetail) =>
  job.started && !job.finished && job.id.startsWith("handoff") ? job.started : null;

export function advance(job: JobDetail, now: number): JobDetail {
  const started = handoffStart(job);
  if (started === null || now - started < publishAfter) {
    return job;
  }
  const log = `${job.log}\nPublishing the task output`;
  if (now - started < succeedAfter) {
    return { ...job, state: "publishing", log };
  }
  const finished = started + succeedAfter;
  return { ...job, state: "succeeded", exitCode: 0, finished, log: `${log}\nSample run passed.` };
}

/** When advance next gives this sample job another state. Undefined once it has none left. */
export function nextAdvance(job: JobDetail, now: number) {
  const started = handoffStart(job);
  return started === null ? undefined : [started + publishAfter, started + succeedAfter].find((at) => at > now);
}
