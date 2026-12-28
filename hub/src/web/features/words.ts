import type { Change, Finding, Job, ReportEvent, Status, Timeline } from "../../contract";
import type { Device, ReportState } from "../../domain/fleet";
import { heldUp, pauseOf, takers, type Block, type Pause, type Worker, type WorkerState } from "../../domain/work";

/** A CSS class that colours a word by what it means. The empty tone is plain text. */
export type Tone = "green" | "blue" | "amber" | "red" | "muted" | "";
export type Word = { label: string; tone: Tone };

const word = (label: string, tone: Tone = ""): Word => ({ label, tone });

/** A code such as `not-linked`, as words. */
export const spoken = (code: string) => code.charAt(0).toUpperCase() + code.slice(1).replaceAll("-", " ");

/** How the page names a job everywhere. */
export const jobName = ({ project, task }: Pick<Job, "project" | "task">) => `${project} · ${task}`;

export const jobStates = {
  queued: word("Queued", "muted"),
  running: word("Running", "blue"),
  publishing: word("Sending output", "blue"),
  cancelling: word("Cancelling", "amber"),
  cancelled: word("Cancelled", "muted"),
  succeeded: word("Succeeded", "green"),
  failed: word("Failed", "red"),
  "timed-out": word("Timed out", "red"),
  lost: word("Lost", "red"),
} satisfies Record<Job["state"], Word>;

export const workerStates = {
  Busy: word("Busy", "blue"),
  Ready: word("Ready", "green"),
  Paused: word("Paused", "amber"),
  Reserved: word("Paused by you", "amber"),
  Offline: word("Offline", "amber"),
} satisfies Record<WorkerState, Word>;

const pauses = { battery: "on battery", disk: "low disk" } satisfies Record<Pause, string>;

export const blocks = {
  unavailable: "Job unavailable",
  offline: "Offline",
  reserved: workerStates.Reserved.label,
  battery: `Paused · ${pauses.battery}`,
  disk: `Paused · ${pauses.disk}`,
  full: "All slots in use",
} satisfies Record<Block, string>;

/** Queued jobs that nothing would start now: no machine offers them, or each one that does is paused or away. Of a long queue only the newest are known. */
export function standstill(jobs: ReadonlyArray<Job>, workers: ReadonlyArray<Worker>, total: number) {
  const known = jobs.filter((job) => job.state === "queued");
  const waiting = known.filter((job) => heldUp(job, workers));
  const stuck = waiting.filter((job) => !takers(job, workers).length).length;
  const held = waiting.length - stuck;
  const text = [stuck && `${stuck} cannot start`, held && `${held} on hold`].filter(Boolean).join(" · ");
  return text && total > known.length ? `at least ${text}` : text;
}

/** A queued job's wait in a few words, for a list. */
export function waitWord(job: Job, workers: ReadonlyArray<Worker>): Word & { reason: string } {
  const offers = takers(job, workers);
  if (!offers.length) {
    return { ...word("Cannot start", "amber"), reason: job.pin ? `${job.pin} does not offer it` : "No machine offers it" };
  }
  if (heldUp(job, workers)) {
    return { ...word("On hold", "amber"), reason: offers.map(({ worker, block }) => `${worker.machine.name}: ${block ? blocks[block] : ""}`).join(", ") };
  }
  const [{ worker: { machine } }] = offers;
  return offers.length === 1
    ? { ...word(machine.name, "muted"), reason: `Waits for ${machine.name}` }
    : { ...word(`First free of ${offers.length}`, "muted"), reason: "It goes to whichever is free first" };
}

/** A worker's state with the reason it is paused, such as "Paused · on battery". */
export function workerWord({ state, pause }: Pick<Worker, "state" | "pause">): Word {
  const { label, tone } = workerStates[state];
  return state === "Paused" && pause ? word(blocks[pause], tone) : word(label, tone);
}

/** What keeps a machine from new jobs also once its current ones end, such as "Paused · on battery". */
export function holdOf(machine: Device): Word | null {
  if (machine.host.reserved) {
    return workerStates.Reserved;
  }
  const pause = pauseOf(machine);
  return pause ? word(blocks[pause], workerStates.Paused.tone) : null;
}

export const severities = {
  failing: word("Failing", "red"),
  attention: word("Attention", "amber"),
} satisfies Record<Finding["severity"], Word>;

export const verdicts = {
  ok: word("OK", "green"),
  ...severities,
} satisfies Record<Status["health"]["verdict"], Word>;

export const reportStates = {
  none: word("No report yet", "muted"),
  accepted: word("Received"),
  stale: word("Overdue", "amber"),
  failed: word("Collection failed", "red"),
  rejected: word("Rejected", "red"),
} satisfies Record<ReportState["kind"], Word>;

export const syncStates = {
  ok: word("OK"),
  offline: word("No network", "amber"),
  conflict: word("Conflict", "red"),
  blocked: word("Blocked", "amber"),
  "push-failed": word("Push failed", "amber"),
  error: word("Error", "red"),
  never: word("Never run", "muted"),
} satisfies Record<Status["sync"]["state"], Word>;

export const applyStates = {
  ok: word("Applied"),
  failed: word("Failed", "red"),
  "held-back": word("Held back", "amber"),
  error: word("Error", "red"),
  never: word("Never run", "muted"),
} satisfies Record<Status["apply"]["state"], Word>;

export const timerStates = {
  on: word("On"),
  outdated: word("Outdated", "amber"),
  off: word("Off", "amber"),
  unknown: word("Unknown", "muted"),
} satisfies Record<Status["timer"]["state"], Word>;

export const upgradeStates = {
  ok: word("OK"),
  // Rig counts it as something to look at, not as a failing machine.
  failed: word("Failed", "amber"),
  never: word("Never run", "muted"),
} satisfies Record<Status["upgrade"]["state"], Word>;

export const managerOutcomes = {
  ran: word("Ran"),
  skipped: word("Skipped", "muted"),
  failed: word("Failed", "amber"),
} satisfies Record<NonNullable<Status["upgrade"]["managers"]>[number]["outcome"], Word>;

export const pinVerdicts = {
  unpinned: word("Unpinned", "muted"),
  matches: word("Matches"),
  mismatch: word("Mismatch", "amber"),
  satisfied: word("Satisfied"),
  "too-old": word("Too old", "amber"),
  dev: word("Development build", "muted"),
} satisfies Record<Status["machine"]["aqt_rig_pin_verdict"], Word>;

export const reportEvents = {
  init: word("Init"),
  sync: word("Sync"),
  apply: word("Apply"),
  upgrade: word("Upgrade"),
} satisfies Record<ReportEvent["event"], Word>;

export const reportSources = {
  scheduled: word("Scheduled", "muted"),
  manual: word("Manual"),
} satisfies Record<ReportEvent["source"], Word>;

export const changeStates = {
  open: word("Open", "blue"),
  merged: word("Merged", "green"),
  closed: word("Closed", "muted"),
} satisfies Record<Change["state"], Word>;

export const toolStates = {
  ok: word("OK", "green"),
  error: word("Error", "amber"),
  unknown: word("Unknown", "muted"),
} satisfies Record<NonNullable<Timeline["items"][number]["toolStatus"]>, Word>;

/** Whether an agent's files match the config repository. */
export const alignments = {
  aligned: word("Aligned", "green"),
  differs: word("Differs", "amber"),
  unknown: word("Not compared", "muted"),
  absent: word("Not configured", "muted"),
} as const satisfies Record<string, Word>;

/**
 * A value from a set the page reads as a plain string, such as a Rig state from a stored report. A value this page
 * does not know yet is named after itself.
 */
export function named(words: Partial<Record<string, Word>>, value: string): Word {
  const known = Object.hasOwn(words, value) ? words[value] : undefined;
  return known ?? word(spoken(value));
}
