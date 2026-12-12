import type { Job, JobDetail } from "./contract";
import { osName, total, type Device, type OS } from "./fleet";

export type Recipe = { project: string; label: string; command?: string; os?: OS; commit: string };
const sampleRecipes: Recipe[] = [
  { project: "aqt-rig", label: "Go tests", command: "mise run test", commit: "fe345cb0" },
  { project: "aqt-turnstash", label: "Type check", command: "bunx tsc --noEmit", commit: "da52c13e" },
  { project: "aqt-review", label: "Mac checks", command: "make check", os: "mac", commit: "ddfb135a" },
  { project: "dotfiles", label: "Mac validation", command: "aqt-rig validate", os: "mac", commit: "8fa488ca" },
  { project: "aqt-rig", label: "Windows checks", command: "mise run check", os: "windows", commit: "fe345cb0" },
];

export function sampleJob(task: Recipe, worker: string, created: number, state: Job["state"]): JobDetail {
  return {
    id: `sample-${created}`,
    state,
    created,
    project: task.project,
    task: task.label,
    commit: task.commit,
    started: state === "queued" ? null : created,
    finished: null,
    pin: state === "queued" ? worker : null,
    worker: state === "queued" ? null : worker,
    exitCode: null,
    error: null,
    bytes: 0,
    log: state === "queued" ? "Waiting for a pinned worker." : `Assigned to ${worker}\nRunning ${task.command}`,
  };
}

export function demoJobs() {
  let seq = Date.now() - 24_000;
  const jobs: JobDetail[] = [];
  for (const [i, targets] of [["Atlas", "Atlas", "Haven", "Juniper"], ["Atlas", "Ember", "Ember"], [], []].entries()) {
    const task = sampleRecipes[i];
    for (const dest of targets) jobs.push(sampleJob(task, dest, (seq -= 1500), "running"));
    const pin = ["Atlas", "Ember", "Selene", "Juniper"][i];
    for (let n = 0; n < [7, 12, 3, 2][i]; n++) jobs.push(sampleJob(task, pin, (seq -= 900), "queued"));
    for (let n = 0; n < [12, 3, 2, 4][i]; n++) {
      const completed = sampleJob(
        task,
        targets.length ? targets[n % targets.length] : pin,
        (seq -= 40_000),
        "succeeded",
      );
      completed.finished = seq + 14_000;
      completed.exitCode = 0;
      completed.log += "\nSample run passed.";
      jobs.push(completed);
    }
  }
  return jobs;
}

export function advance(job: JobDetail, now: number): JobDetail {
  if (!job.started || job.finished || !job.id.startsWith("handoff")) return job;
  const elapsed = now - job.started;
  if (elapsed < 12_000) return job;
  const log = job.log + "\nPublishing the task output";
  if (elapsed < 16_000) return { ...job, state: "publishing", log };
  return { ...job, state: "succeeded", exitCode: 0, finished: job.started + 16_000, log: log + "\nSample run passed." };
}

export function work(devices: Device[], jobs: Job[], live: boolean) {
  const running = jobs.filter((j) => j.state === "running" || j.state === "cancelling");
  const publishing = jobs.filter((j) => j.state === "publishing");
  const queued = jobs.filter((j) => j.state === "queued");
  const workers = devices
    .filter((m) => m.slots > 0)
    .map((machine) => {
      const assigned = [...running, ...publishing].filter((r) => r.worker === machine.name);
      const state =
        machine.age >= 45
          ? "Offline"
          : assigned.length
            ? "Busy"
            : machine.reserved || machine.free < machine.reserve
              ? "Reserved"
              : "Ready";
      return { machine, assigned, state, free: Math.max(0, machine.slots - assigned.length) } as const;
    });
  const targets = new Map<string, Recipe>();
  for (const m of devices)
    for (const o of m.host?.info?.offers ?? []) {
      targets.set(`${o.project}/${o.task}/${o.head}`, { project: o.project, label: o.task, commit: o.head });
    }
  const recipes = live ? Array.from(targets.values()) : sampleRecipes;
  const names = new Set([...recipes, ...running, ...publishing, ...queued].map((j) => j.project));
  const projects = Array.from(names, (name) => {
    const list = jobs.filter((j) => j.project === name);
    const waiting = queued.filter((j) => j.project === name);
    const ended = list.filter((j) => j.finished !== null).length;
    return {
      name,
      waiting: waiting.length,
      pins: waiting.map((j) => j.pin).filter((p) => p !== null),
      progress: Math.round((100 * ended) / (list.length || 1)),
    };
  });
  const slots = total(
    workers.filter((w) => w.state !== "Offline"),
    (w) => w.machine.slots,
  );
  return {
    workers,
    recipes,
    projects,
    running: running.length,
    publishing: publishing.length,
    queued: queued.length,
    used: running.length + publishing.length,
    slots,
  };
}
export type Worker = ReturnType<typeof work>["workers"][number];
export type ProjectQueue = ReturnType<typeof work>["projects"][number];

export function blocked(worker: Worker, task: Recipe) {
  const { machine, free, state } = worker;
  if (task.os && task.os !== machine.os) return `Needs ${osName[task.os]}`;
  if (machine.host && !machine.host.info?.offers.some((o) => o.project === task.project && o.task === task.label))
    return "Job unavailable";
  if (state === "Offline") return "Worker offline";
  if (machine.reserved) return machine.host?.reserved ? "Reserved" : "Reserved on battery";
  if (machine.free < machine.reserve) return "Below disk reserve";
  if (!free) return "All slots in use";
  return null;
}

export function choose(workers: Worker[], task: Recipe): Device | undefined {
  return workers
    .filter((worker) => !blocked(worker, task))
    .sort((a, b) => b.free - a.free || (a.machine.cpu ?? 100) - (b.machine.cpu ?? 100))[0]?.machine;
}
