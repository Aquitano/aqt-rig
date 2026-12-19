import type { Block, Pause, Worker, WorkerState } from "../../domain/work";

/** A CSS class that colours a word by what it means. The empty tone is plain text. */
export type Tone = "green" | "blue" | "amber" | "red" | "muted" | "";
export type Word = { label: string; tone: Tone };

const word = (label: string, tone: Tone = ""): Word => ({ label, tone });

export const workerStates = {
  Busy: word("Busy", "blue"),
  Ready: word("Ready", "green"),
  Paused: word("Paused", "amber"),
  Reserved: word("Reserved by you", "muted"),
  Offline: word("Offline", "amber"),
} satisfies Record<WorkerState, Word>;

const pauses = { battery: "on battery", disk: "disk below reserve" } satisfies Record<Pause, string>;

export const blocks = {
  unavailable: "Job unavailable",
  offline: "Offline",
  reserved: workerStates.Reserved.label,
  battery: `Paused · ${pauses.battery}`,
  disk: `Paused · ${pauses.disk}`,
  full: "All slots in use",
} satisfies Record<Block, string>;

/** A worker's state with the reason it is paused, such as "Paused · on battery". */
export function workerWord({ state, pause }: Pick<Worker, "state" | "pause">): Word {
  const { label, tone } = workerStates[state];
  return state === "Paused" && pause ? word(blocks[pause], tone) : word(label, tone);
}
