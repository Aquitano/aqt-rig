import type { HubData, Job } from "../contract/index.ts";
import { offline, total, type Device } from "./fleet.ts";

export type Recipe = { project: string; label: string; commit: string };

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
    .flatMap((machine) => machine.host.info?.offers ?? [])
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
  jobStats?: HubData["jobStats"],
) {
  const phases = groupBy(jobs, phaseOf);
  const inPhase = (phase: Phase) => phases.get(phase) ?? [];
  const byWorker = groupBy(jobs.filter(busy), (job) => job.worker);
  const byProject = groupBy(jobs, (job) => job.project);

  const workers = devices.flatMap((machine) => {
    const assigned = byWorker.get(machine.name) ?? [];
    // A worker without approved offers still runs the jobs it took, so it stays listed, full, until they end.
    const slots = machine.slots || assigned.length;
    if (slots <= 0) {
      return [];
    }
    const state = workerState(machine, assigned.length);
    return [{ machine: { ...machine, slots }, assigned, state, free: Math.max(0, slots - assigned.length) } as const];
  });
  const online = workers.filter((w) => w.state !== "Offline");

  const recipes = offered(devices);

  const finished = jobStats && new Map(jobStats.finishedByProject.map((p) => [p.project, p.count]));
  // The snapshot holds only the newest queued jobs, so the queues come from the hub's counts.
  const queues = jobStats?.queuedByProject ?? [];
  const waiting = new Map(queues.map((queue) => [queue.project, queue]));
  const names = new Set([
    ...recipes.map((recipe) => recipe.project),
    ...[...inPhase("running"), ...inPhase("publishing")].map((job) => job.project),
    ...waiting.keys(),
  ]);
  const projects = Array.from(names, (name) => {
    const mine = byProject.get(name) ?? [];
    const queued = waiting.get(name);
    const count = queued?.count ?? 0;
    const active = mine.filter(busy).length;
    // The snapshot holds only the latest finished jobs, so the hub's count wins when it is there.
    const ended = Math.max(mine.filter((job) => job.finished !== null).length, finished?.get(name) ?? 0);
    return {
      name,
      waiting: count,
      active,
      pins: queued?.pins ?? [],
      progress: Math.round((100 * ended) / (ended + active + count || 1)),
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
    queued: total(queues, (queue) => queue.count),
    used: total(online, (w) => w.assigned.length),
    slots: total(online, (w) => w.machine.slots),
  };
}
export type Worker = ReturnType<typeof work>["workers"][number];
export type ProjectQueue = ReturnType<typeof work>["projects"][number];

export function blocked(worker: Worker, task: Recipe) {
  const { machine, free, state } = worker;
  if (!machine.host.info?.offers.some((o) => o.project === task.project && o.task === task.label)) {
    return "Job unavailable";
  }
  if (state === "Offline") {
    return "Worker offline";
  }
  if (machine.reserved) {
    return machine.host.reserved ? "Reserved" : "Reserved on battery";
  }
  if (machine.free < machine.reserve) {
    return "Below disk reserve";
  }
  if (!free) {
    return "All slots in use";
  }
  return null;
}
