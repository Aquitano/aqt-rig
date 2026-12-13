import type { HubData, Job } from "../contract/index.ts";
import { offline, osName, total, type Device, type OS } from "./fleet.ts";
import { sampleRecipes } from "./sample.ts";

export type Recipe = { project: string; label: string; command?: string; os?: OS; commit: string };

type Phase = "running" | "publishing" | "queued";

function phaseOf({ state }: Job): Phase | null {
  switch (state) {
    case "running":
    case "cancelling":
      return "running";
    case "publishing":
    case "queued":
      return state;
    case "cancelled":
    case "succeeded":
    case "failed":
    case "timed-out":
    case "lost":
      return null;
  }
}

const busy = (job: Job) => {
  const phase = phaseOf(job);
  return phase === "running" || phase === "publishing";
};

function workerState(machine: Device, assigned: number) {
  if (offline(machine)) {
    return "Offline";
  }
  if (assigned) {
    return "Busy";
  }
  return machine.reserved || machine.free < machine.reserve ? "Reserved" : "Ready";
}

function offered(devices: ReadonlyArray<Device>) {
  const recipes = devices
    .flatMap((machine) => machine.host?.info?.offers ?? [])
    .map((o): [string, Recipe] => [
      `${o.project}/${o.task}/${o.head}`,
      { project: o.project, label: o.task, commit: o.head },
    ]);
  return [...new Map(recipes).values()];
}

export function groupBy<T, K>(rows: ReadonlyArray<T>, key: (row: T) => K) {
  const groups = new Map<K, Array<T>>();
  for (const row of rows) {
    const id = key(row);
    const group = groups.get(id);
    if (group) {
      group.push(row);
    } else {
      groups.set(id, [row]);
    }
  }
  return groups;
}

export function work(
  devices: ReadonlyArray<Device>,
  jobs: ReadonlyArray<Job>,
  live: boolean,
  jobStats?: HubData["jobStats"],
) {
  const phases = groupBy(jobs, phaseOf);
  const inPhase = (phase: Phase) => phases.get(phase) ?? [];
  const byWorker = groupBy(jobs.filter(busy), (job) => job.worker);
  const byProject = groupBy(jobs, (job) => job.project);

  const workers = devices.flatMap((machine) => {
    if (machine.slots <= 0) {
      return [];
    }
    const assigned = byWorker.get(machine.name) ?? [];
    const state = workerState(machine, assigned.length);
    return [{ machine, assigned, state, free: Math.max(0, machine.slots - assigned.length) } as const];
  });

  const recipes = live ? offered(devices) : sampleRecipes;

  const finished = jobStats && new Map(jobStats.finishedByProject.map((p) => [p.project, p.count]));
  const names = new Set([
    ...recipes.map((recipe) => recipe.project),
    ...[...inPhase("running"), ...inPhase("publishing"), ...inPhase("queued")].map((job) => job.project),
  ]);
  const projects = Array.from(names, (name) => {
    const mine = byProject.get(name) ?? [];
    const queued = mine.filter((job) => job.state === "queued");
    const active = mine.filter(busy).length;
    // The snapshot holds every open job but only the latest finished ones, so the hub's count wins when it is there.
    const ended = Math.max(mine.filter((job) => job.finished !== null).length, finished?.get(name) ?? 0);
    return {
      name,
      waiting: queued.length,
      active,
      pins: queued.flatMap((job) => (job.pin === null ? [] : [job.pin])),
      progress: Math.round((100 * ended) / (ended + active + queued.length || 1)),
    };
  });

  const running = inPhase("running").length;
  const publishing = inPhase("publishing").length;
  return {
    workers,
    recipes,
    projects,
    running,
    publishing,
    queued: inPhase("queued").length,
    used: running + publishing,
    slots: total(
      workers.filter((w) => w.state !== "Offline"),
      (w) => w.machine.slots,
    ),
  };
}
export type Worker = ReturnType<typeof work>["workers"][number];
export type ProjectQueue = ReturnType<typeof work>["projects"][number];

export function blocked(worker: Worker, task: Recipe) {
  const { machine, free, state } = worker;
  if (task.os && task.os !== machine.os) {
    return `Needs ${osName[task.os]}`;
  }
  if (machine.host && !machine.host.info?.offers.some((o) => o.project === task.project && o.task === task.label)) {
    return "Job unavailable";
  }
  if (state === "Offline") {
    return "Worker offline";
  }
  if (machine.reserved) {
    return machine.host?.reserved ? "Reserved" : "Reserved on battery";
  }
  if (machine.free < machine.reserve) {
    return "Below disk reserve";
  }
  if (!free) {
    return "All slots in use";
  }
  return null;
}

export function choose(workers: ReadonlyArray<Worker>, task: Recipe): Device | undefined {
  return workers
    .filter((worker) => !blocked(worker, task))
    .sort((a, b) => b.free - a.free || (a.machine.cpu ?? 100) - (b.machine.cpu ?? 100))[0]?.machine;
}
