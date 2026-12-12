import type { DatabaseSync } from "node:sqlite";
import { Effect, Schema } from "effect";
import { job, minute, name, type HubData, type JobPage } from "../contract/index.ts";
import { jobFields, newestFirst, type Clock } from "./persistence.ts";

const pageSize = 30;
const sections = {
  All: "1",
  Queued: "state='queued'",
  Running: "state IN ('running','cancelling')",
  Publishing: "state='publishing'",
  Finished: "finished IS NOT NULL",
};
const section = Schema.Literals(["All", "Queued", "Running", "Publishing", "Finished"]);
export const jobQuery = Schema.Struct({
  section: section.pipe(Schema.withDecodingDefault(Effect.succeed("All" as const))),
  project: Schema.optional(name),
  cursor: Schema.optional(Schema.String.check(Schema.isPattern(/^\d{1,16}-\d{1,16}$/))),
});
export type JobQuery = typeof jobQuery.Type;

const decode = Schema.decodeUnknownSync(job);
const nullable = (value: unknown) => (value === null ? null : Number(value));

export function jobHistory(db: DatabaseSync, clock: Clock) {
  function recent() {
    return db
      .prepare(
        `SELECT ${jobFields} FROM jobs WHERE finished IS NULL OR rowid IN
        (SELECT rowid FROM jobs WHERE finished IS NOT NULL ${newestFirst} LIMIT ${pageSize}) ${newestFirst}`,
      )
      .all()
      .map((row) => decode(row));
  }

  // The cursor names the last row of a page by submission time and rowid, so equal times never skip or repeat a job.
  function page({ section, project, cursor }: JobQuery): JobPage {
    const where = [sections[section]];
    const values: (string | number)[] = [];
    if (project) {
      where.push("project=?");
      values.push(project);
    }
    if (cursor) {
      where.push("(created, rowid) < (?, ?)");
      values.push(...cursor.split("-").map(Number));
    }
    const rows = db
      .prepare(
        `SELECT ${jobFields}, rowid AS position FROM jobs WHERE ${where.join(" AND ")}
        ${newestFirst} LIMIT ${pageSize + 1}`,
      )
      .all(...values);
    const last = rows.length > pageSize ? rows[pageSize - 1] : null;
    return {
      jobs: rows.slice(0, pageSize).map((row) => decode(row)),
      nextCursor: last && `${last.created}-${last.position}`,
    };
  }

  // Counts the jobs running and waiting at the end of each of the last 60 minutes, the last being now.
  // Each job adds one at the minute it enters a state and takes one away at the minute it leaves.
  function stats(): NonNullable<HubData["jobStats"]> {
    const now = clock();
    const base = Math.floor(now / minute) - 59;
    const point = (at: number | null) => (at === null || at > now ? 60 : Math.max(0, Math.floor(at / minute) - base));
    const running = new Array<number>(61).fill(0);
    const queued = new Array<number>(61).fill(0);
    const window = db
      .prepare("SELECT created, started, finished FROM jobs WHERE finished IS NULL OR finished>?")
      .iterate(base * minute + minute - 1);
    for (const row of window) {
      const end = point(nullable(row.finished));
      const start = Math.min(point(nullable(row.started)), end);
      queued[point(Number(row.created))]++;
      queued[start]--;
      running[start]++;
      running[end]--;
    }
    for (let i = 1; i < 60; i++) {
      running[i] += running[i - 1];
      queued[i] += queued[i - 1];
    }
    return {
      finishedByProject: db
        .prepare(
          "SELECT project, count(*) AS count FROM jobs WHERE finished IS NOT NULL GROUP BY project ORDER BY project",
        )
        .all()
        .map((row) => ({ project: String(row.project), count: Number(row.count) })),
      running: running.slice(0, 60),
      queued: queued.slice(0, 60),
    };
  }

  return { recent, page, stats };
}
