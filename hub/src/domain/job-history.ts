import { minute } from "../contract/index.ts";

type Span = { created: number; started: number | null; finished: number | null; count?: number };

/**
 * Counts the jobs running and waiting at the end of each of the last 60 minutes, the last being now.
 * Each job adds one at the minute it enters a state and takes one away at the minute it leaves.
 */
export function occupancy(jobs: Iterable<Span>, now: number) {
  const base = Math.floor(now / minute) - 59;
  // The clock can step back. Recorded events already happened, even if they now look like future dates.
  const point = (at: number | null) => (at === null ? 60 : Math.min(59, Math.max(0, Math.floor(at / minute) - base)));
  const running = new Array<number>(61).fill(0);
  const queued = new Array<number>(61).fill(0);
  for (const job of jobs) {
    const count = job.count ?? 1;
    const end = point(job.finished);
    const start = Math.min(point(job.started), end);
    queued[Math.min(point(job.created), start)] += count;
    queued[start] -= count;
    running[start] += count;
    running[end] -= count;
  }
  for (let i = 1; i < 60; i++) {
    running[i] += running[i - 1];
    queued[i] += queued[i - 1];
  }
  return { running: running.slice(0, 60), queued: queued.slice(0, 60) };
}
