import { minute, type HubData, type Job } from "../contract/index.ts";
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

export const hasFailed = ({ state }: Pick<Job, "state">) => state === "failed" || state === "timed-out" || state === "lost";

/** Whether two jobs ran the same code. Of a patch only the size is known, so a job with one is like no other. */
const sameRun = (a: Job, b: Job) =>
  a.project === b.project && a.task === b.task && a.commit === b.commit && !a.bytes && !b.bytes;
const ended = (job: Job) => job.finished ?? job.created;

/** The run that passed on the commit of a failed job after it. */
export const passedSince = (job: Job, jobs: ReadonlyArray<Job>) =>
  jobs.find((later) => later.state === "succeeded" && ended(later) > ended(job) && sameRun(later, job));

/** Whether another run of a failed job's commit failed too, so one more says little. */
export const failedToo = (job: Job, jobs: ReadonlyArray<Job>) => jobs.some((other) => other.id !== job.id && hasFailed(other) && sameRun(other, job));

const sameJob = (a: Job, b: Job) => a.project === b.project && a.task === b.task;

/** The newest run that passed on the commit of a failed job before it, which hints at a random cause or at the machine. */
export const passedBefore = (job: Job, jobs: ReadonlyArray<Job>) =>
  jobs.find((earlier) => earlier.state === "succeeded" && ended(earlier) <= ended(job) && sameRun(earlier, job));

/** The later failure of the same job that somebody dismissed, which settles the earlier ones too, whatever their commit. */
export const dismissedSince = (job: Job, jobs: ReadonlyArray<Job>, dismissed: ReadonlyArray<string>) =>
  jobs.find((later) => hasFailed(later) && ended(later) > ended(job) && sameJob(later, job) && dismissed.includes(later.id));

/**
 * The newest pass of a failed job on a commit first tried after its own. It may be another branch, so it settles nothing.
 * A pass of a commit tried before tells that the failed one broke something.
 */
export function overtakenBy(job: Job, jobs: ReadonlyArray<Job>) {
  const runs = jobs.filter((other) => sameJob(other, job));
  const firstTried = new Map([[job.commit, job.created]]);
  for (const { commit, created } of runs) {
    firstTried.set(commit, Math.min(created, firstTried.get(commit) ?? Infinity));
  }
  return runs.find((run) => run.state === "succeeded" && !run.bytes && firstTried.get(run.commit)! > firstTried.get(job.commit)!);
}

/** Whether a job ran clearly longer than its passes do, so a longer limit would not have helped. */
export function hung(job: Job, jobs: ReadonlyArray<Job>) {
  const usual = usualRun(job, jobs, 1);
  return job.started !== null && job.finished !== null && usual && job.finished - job.started > 1.5 * usual.longest ? usual : null;
}

/**
 * The jobs that failed in the last day and still ask for somebody, the last to fail first. A failure is settled when it
 * or a later failure of the same job was dismissed, or when that commit has passed since.
 */
export const unsettled = (jobs: ReadonlyArray<Job>, dismissed: ReadonlyArray<string>, now: number) =>
  jobs
    .filter(
      (job) =>
        hasFailed(job) &&
        now - ended(job) < 24 * 60 * minute &&
        !dismissed.includes(job.id) &&
        !passedSince(job, jobs) &&
        !dismissedSince(job, jobs, dismissed),
    )
    .toSorted((a, b) => ended(b) - ended(a));

/** The newest run that repeats a failed job, whatever became of it. */
export const newestRun = (job: Job, jobs: ReadonlyArray<Job>) =>
  jobs.filter((later) => later.created > job.created && sameRun(later, job)).toSorted((a, b) => b.created - a.created).at(0);

/** The run that repeats a failed job now, if one is under way. */
export const rerunOf = (job: Job, jobs: ReadonlyArray<Job>) =>
  jobs.find((later) => later.finished === null && later.created > job.created && sameRun(later, job));

/** Those failures as one entry per project and job, with the newest and how many there are. */
export const failures = (jobs: ReadonlyArray<Job>, dismissed: ReadonlyArray<string>, now: number) =>
  Array.from(groupBy(unsettled(jobs, dismissed, now), (job) => `${job.project}/${job.task}`).values(), (list) => ({
    job: list[0],
    times: list.length,
  }));

/** Reserved is the operator's hold. Paused is one that ends by itself: on battery, or disk below its reserve. */
export type WorkerState = "Offline" | "Busy" | "Ready" | "Paused" | "Reserved";
export type Pause = "battery" | "disk";

export function pauseOf(machine: Device): Pause | null {
  // A machine is reserved by the operator, or by its worker while it runs on battery.
  if (machine.reserved && !machine.host.reserved) {
    return "battery";
  }
  return machine.free < machine.reserve ? "disk" : null;
}

function workerState(machine: Device, assigned: number): WorkerState {
  if (offline(machine)) {
    return "Offline";
  }
  if (assigned) {
    return "Busy";
  }
  if (machine.host.reserved) {
    return "Reserved";
  }
  return pauseOf(machine) ? "Paused" : "Ready";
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
    const free = Math.max(0, slots - assigned.length);
    return [{ machine: { ...machine, slots }, assigned, state, pause: pauseOf(machine), free } as const];
  });
  const online = workers.filter((w) => w.state !== "Offline");

  const recipes = offered(devices);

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
    return {
      name,
      waiting: queued?.count ?? 0,
      active: mine.filter(busy).length,
      pins: queued?.pins ?? [],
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
    failed: jobStats?.failed ?? 0,
    used: total(online, (w) => w.assigned.length),
    slots: total(online, (w) => w.machine.slots),
  };
}
export type Worker = ReturnType<typeof work>["workers"][number];
export type ProjectQueue = ReturnType<typeof work>["projects"][number];

/** Whether a worker counts as `state`. A busy one that takes no new job counts as busy and as paused. */
export function isIn({ state, pause, machine }: Worker, wanted: WorkerState) {
  const paused = machine.host.reserved ? "Reserved" : pause ? "Paused" : null;
  return state === wanted || (state === "Busy" && paused === wanted);
}

/** Why a worker would not take a job now. */
export type Block = "unavailable" | "offline" | "reserved" | Pause | "full";

export function blocked(worker: Worker, task: Recipe): Block | null {
  const { machine, free, state, pause } = worker;
  if (!machine.host.info?.offers.some((o) => o.project === task.project && o.task === task.label)) {
    return "unavailable";
  }
  if (state === "Offline") {
    return "offline";
  }
  if (machine.host.reserved) {
    return "reserved";
  }
  return pause ?? (free ? null : "full");
}

/** Whether some machine still offers a finished job, on the machine it was pinned to if it was. */
export function offersAgain(job: Pick<Job, "project" | "task" | "pin">, devices: ReadonlyArray<Device>) {
  return devices.some(
    ({ name, host }) =>
      (!job.pin || job.pin === name) &&
      (!job.pin || !!host.approved?.includes(job.project)) &&
      !!host.info?.offers.some((o) => o.project === job.project && o.task === job.task),
  );
}

/** The workers that offer a queued job, each with what keeps it from taking the job now, or null when nothing does. */
export function takers(job: Pick<Job, "project" | "task" | "commit" | "pin">, workers: ReadonlyArray<Worker>) {
  return workers.flatMap((worker) => {
    const block = blocked(worker, { project: job.project, label: job.task, commit: job.commit });
    return block === "unavailable" || (job.pin !== null && job.pin !== worker.machine.name) ? [] : [{ worker, block }];
  });
}

/** Whether no worker would take a job now or once a slot is free: each one that offers it is paused, reserved or away. */
export const heldUp = (job: Pick<Job, "project" | "task" | "commit" | "pin">, workers: ReadonlyArray<Worker>) =>
  takers(job, workers).every(({ block }) => block && block !== "full");

/** What keeps each machine that offers a project's jobs from them, or null while one of the machines would take a job. */
export function holders(project: string, { workers, recipes }: { workers: ReadonlyArray<Worker>; recipes: ReadonlyArray<Recipe> }) {
  const offers = recipes.flatMap(({ label, commit, ...recipe }) =>
    recipe.project === project ? takers({ project, task: label, commit, pin: null }, workers) : [],
  );
  const held = offers.flatMap(({ worker, block }) => (block && block !== "full" ? [[worker.machine.name, block] as const] : []));
  return offers.length && held.length === offers.length ? new Map(held) : null;
}

const median = (sorted: ReadonlyArray<number>) => sorted[Math.floor(sorted.length / 2)];

/** How long the last ten successful runs of a job took in milliseconds, with the newest job first in `jobs`, or null with fewer than `least` to go by. */
export function usualRun(job: Pick<Job, "project" | "task">, jobs: ReadonlyArray<Job>, least = 3) {
  const runs = jobs
    .flatMap((j) =>
      j.state === "succeeded" && j.project === job.project && j.task === job.task && j.started !== null && j.finished !== null
        ? [j.finished - j.started]
        : [],
    )
    .slice(0, 10)
    .toSorted((a, b) => a - b);
  return runs.length < least ? null : { median: median(runs), longest: runs.at(-1)! };
}

/** Whether a job runs clearly longer than any of its recent successful runs did. */
export function overdue(job: Job, jobs: ReadonlyArray<Job>, now: number) {
  const usual = job.started !== null && job.finished === null ? usualRun(job, jobs) : null;
  return usual !== null && now - job.started! > 1.5 * usual.longest;
}
