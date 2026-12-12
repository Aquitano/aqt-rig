import type { HubData, Job, JobDetail } from "../contract";
import { osName, total, type Device, type OS } from "./fleet.ts";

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

const publishAfter = 12_000;
const succeedAfter = 16_000;
const handoffStart = (job: JobDetail) =>
  job.started && !job.finished && job.id.startsWith("handoff") ? job.started : null;

export function advance(job: JobDetail, now: number): JobDetail {
  const started = handoffStart(job);
  if (started === null) return job;
  const elapsed = now - started;
  if (elapsed < publishAfter) return job;
  const log = job.log + "\nPublishing the task output";
  if (elapsed < succeedAfter) return { ...job, state: "publishing", log };
  return { ...job, state: "succeeded", exitCode: 0, finished: started + succeedAfter, log: log + "\nSample run passed." };
}

/** When advance next gives this sample job another state. Undefined once it has none left. */
export function nextAdvance(job: JobDetail, now: number) {
  const started = handoffStart(job);
  if (started === null) return undefined;
  return [started + publishAfter, started + succeedAfter].find((at) => at > now);
}

type Tally = { active: number; ended: number; pins: string[] };

export function work(devices: Device[], jobs: Job[], live: boolean, jobStats?: HubData["jobStats"]) {
  const byWorker = new Map<string, Job[]>();
  const tallies = new Map<string, Tally>();
  const active: Record<"running" | "publishing" | "queued", string[]> = { running: [], publishing: [], queued: [] };
  for (const job of jobs) {
    let tally = tallies.get(job.project);
    if (!tally) tallies.set(job.project, (tally = { active: 0, ended: 0, pins: [] }));
    if (job.finished !== null) tally.ended++;
    const phase =
      job.state === "cancelling" ? "running" : job.state === "running" || job.state === "publishing" ? job.state : null;
    if (phase) {
      active[phase].push(job.project);
      tally.active++;
      if (job.worker !== null) {
        const assigned = byWorker.get(job.worker);
        if (assigned) assigned.push(job);
        else byWorker.set(job.worker, [job]);
      }
    } else if (job.state === "queued") {
      active.queued.push(job.project);
      if (job.pin !== null) tally.pins.push(job.pin);
    }
  }
  const workers = devices
    .filter((m) => m.slots > 0)
    .map((machine) => {
      const assigned = byWorker.get(machine.name) ?? [];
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
  const waiting = new Map<string, number>();
  for (const name of active.queued) waiting.set(name, (waiting.get(name) ?? 0) + 1);
  const finished = jobStats && new Map(jobStats.finishedByProject.map((p) => [p.project, p.count]));
  const names = new Set([...recipes.map((r) => r.project), ...active.running, ...active.publishing, ...active.queued]);
  const projects = Array.from(names, (name) => {
    const tally = tallies.get(name);
    const queued = waiting.get(name) ?? 0;
    const open = (tally?.active ?? 0) + queued;
    // The snapshot holds every open job but only the latest finished ones, so the hub's count wins when it is there.
    const ended = Math.max(tally?.ended ?? 0, finished?.get(name) ?? 0);
    return {
      name,
      waiting: queued,
      active: tally?.active ?? 0,
      pins: tally?.pins ?? [],
      progress: Math.round((100 * ended) / (ended + open || 1)),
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
    running: active.running.length,
    publishing: active.publishing.length,
    queued: active.queued.length,
    used: active.running.length + active.publishing.length,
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
