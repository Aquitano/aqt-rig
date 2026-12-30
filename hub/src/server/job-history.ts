import type { SQLOutputValue } from "node:sqlite";
import { Schema } from "effect";
import { job, minute, type HubData, type JobPage, type JobQuery } from "../contract/index.ts";
import { occupancy } from "../domain/job-history.ts";
import { busy, jobFields, newestFirst, type Clock, type Statements } from "./persistence.ts";

const pageSize = 30;
const sections = {
  All: "1",
  Running: "state IN ('running','cancelling')",
  Queued: "state='queued'",
  Publishing: "state='publishing'",
  Finished: "finished IS NOT NULL",
  Failed: "state IN ('failed','timed-out','lost')",
} satisfies Record<JobQuery["section"], string>;

const decode = Schema.decodeUnknownSync(job);
const decodePins = Schema.decodeUnknownSync(Schema.fromJsonString(Schema.mutable(Schema.Array(Schema.String))));
const nullable = (value: SQLOutputValue) => (value === null ? null : Number(value));

function* spans(rows: Iterable<Record<string, SQLOutputValue>>) {
  for (const row of rows) {
    yield { created: Number(row.created), started: nullable(row.started), finished: nullable(row.finished), count: Number(row.n) };
  }
}

export function jobHistory(sql: Statements, clock: Clock) {
  // Busy jobs are bounded by the workers' slots. A backlog is counted in stats() instead of sent whole.
  function recent() {
    return sql(
      `SELECT ${jobFields} FROM jobs WHERE state IN ${busy}
      OR rowid IN (SELECT rowid FROM jobs WHERE state='queued' ${newestFirst} LIMIT ${pageSize})
      OR rowid IN (SELECT rowid FROM jobs WHERE finished IS NOT NULL ${newestFirst} LIMIT ${pageSize}) ${newestFirst}`,
    )
      .all()
      .map((row) => decode(row));
  }

  // The cursor names the last row of a page by submission time and rowid, so equal times never skip or repeat a job.
  function page({ section, project, cursor, limit = pageSize }: JobQuery): JobPage {
    const where = [sections[section]];
    const values: Array<string | number> = [];
    if (project) {
      // The unary plus keeps SQLite on the state index for the open sections instead of a project's whole history.
      where.push(section === "All" || section === "Finished" ? "project=?" : "+project=?");
      values.push(project);
    }
    if (cursor) {
      where.push("(created, rowid) < (?, ?)");
      values.push(...cursor.split("-").map(Number));
    }
    const rows = sql(
      `SELECT ${jobFields}, rowid AS position FROM jobs WHERE ${where.join(" AND ")}
      ${newestFirst} LIMIT ?`,
    ).all(...values, limit + 1);
    const last = rows.length > limit ? rows[limit - 1] : null;
    return {
      jobs: rows.slice(0, limit).map((row) => decode(row)),
      nextCursor: last && `${last.created}-${last.position}`,
    };
  }

  // Jobs entering and leaving the same states in the same minutes contribute identical chart points.
  function stats(): NonNullable<HubData["jobStats"]> {
    const now = clock();
    const open = sql(
      `SELECT created, started, finished, count(*) AS n FROM jobs WHERE finished IS NULL OR finished>?
      GROUP BY floor(created/${minute}.0), floor(started/${minute}.0), floor(finished/${minute}.0)`,
    ).iterate((Math.floor(now / minute) - 58) * minute - 1);
    return {
      finishedByProject: sql("SELECT project, count FROM finished_jobs ORDER BY project")
        .all()
        .map((row) => ({ project: String(row.project), count: Number(row.count) })),
      queuedByProject: sql(
        `SELECT project, count(*) AS count, count(pin) AS pinned,
        json_group_array(DISTINCT pin) FILTER (WHERE pin IS NOT NULL) AS pins
        FROM jobs WHERE state='queued' GROUP BY project ORDER BY project`,
      )
        .all()
        .map((row) => ({
          project: String(row.project),
          count: Number(row.count),
          pinned: Number(row.pinned),
          pins: decodePins(row.pins),
        })),
      failed: Number(sql(`SELECT count(*) AS n FROM jobs WHERE ${sections.Failed} AND finished>?`).get(now - 60 * minute)?.n),
      ...occupancy(spans(open), now),
    };
  }

  return { recent, page, stats };
}
