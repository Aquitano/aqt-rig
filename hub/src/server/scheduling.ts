import { randomUUID } from "node:crypto";
import type { SQLOutputValue } from "node:sqlite";
import { Schema } from "effect";
import {
  held,
  jobDetail,
  maxLog,
  staleAfter,
  type Assignment,
  type Completion,
  type Heartbeat,
  type Submission,
} from "../contract/index.ts";
import { Conflict, NotFound, Unprocessable } from "./errors.ts";
import { busy, jobFields, type Clock, type Statements } from "./persistence.ts";

const lease = 90_000;
const retention = 14 * 86_400_000;
// A submitter waits on a job for minutes, so one still queued a day later has nobody waiting on it, and its
// revision and patch are stale. A worker that is off overnight still finds it the next morning.
const queueLimit = 86_400_000;
const full = "All slots in use";
const assigned = "id, project, task, [commit], CAST(patch AS BLOB) AS patch";
const detail = Schema.decodeUnknownSync(jobDetail);

type Runner = {
  worker: string;
  seen: number | null;
  reserved: boolean;
  blocked: string | null;
  os?: string;
  arch?: string;
  cpu?: number | null;
  used: number;
  slots: number;
  offers: Heartbeat["offers"];
};

type Offer = { runner: Runner; head: string; fetch?: boolean };
type Row = Record<string, SQLOutputValue>;

const queuedFor = "state='queued' AND (pin IS NULL OR pin=?)";
const load = ({ used, slots }: Runner) => used / slots;
const recipe = (project: SQLOutputValue, task: SQLOutputValue) => `${project}\0${task}`;
const group = (row: Row) => `${recipe(row.project, row.task)}\0${row.pin ?? ""}`;

// Only a runner's first offer for a project and task counts.
function offersByRecipe(fleet: ReadonlyArray<Runner>) {
  const index = new Map<string, Array<Offer>>();
  for (const runner of fleet) {
    for (const { project, task, head, fetch } of runner.offers) {
      const key = recipe(project, task);
      const offers = index.get(key) ?? [];
      if (offers.at(-1)?.runner !== runner) {
        offers.push({ runner, head, fetch });
        index.set(key, offers);
      }
    }
  }
  return index;
}

function destination(offers: ReadonlyArray<Offer>, commit: string | null) {
  const reach = ({ head, fetch }: Offer) => (head === commit ? 2 : fetch ? 1 : 0);
  // A worker that can reach the revision makes the others wait while it is free or working.
  // One that is offline, reserved or held back does not, or the job would wait on it for good.
  const known = offers.some((o) => reach(o) && (!o.runner.blocked || o.runner.blocked === full));
  const order = (a: Offer, b: Offer) =>
    reach(b) - reach(a) ||
    load(a.runner) - load(b.runner) ||
    (a.runner.cpu ?? 100) - (b.runner.cpu ?? 100) ||
    b.runner.slots - a.runner.slots;
  let best: Offer | undefined;
  for (const offer of offers) {
    // Of two equal offers the earlier one stays.
    if (!offer.runner.blocked && (!known || reach(offer)) && (!best || order(offer, best) < 0)) {
      best = offer;
    }
  }
  return best?.runner.worker;
}

function assignment(row: Row | undefined): Assignment | null {
  if (typeof row?.patch !== "object" || !row.patch) {
    return null;
  }
  return {
    id: String(row.id),
    project: String(row.project),
    task: String(row.task),
    commit: String(row.commit),
    patch: Buffer.from(row.patch).toString("base64"),
  };
}

export function jobQueue(sql: Statements, clock: Clock) {
  function end(error: string, where: string, ...values: Array<string | number>) {
    sql(`UPDATE jobs SET state='lost', error=?, finished=?, patch=NULL WHERE state IN ${busy} AND ${where}`).run(
      error,
      clock(),
      ...values,
    );
  }
  function drop(error: string, where: string, ...values: Array<string | number>) {
    sql(`UPDATE jobs SET state='cancelled', error=?, finished=?, patch=NULL WHERE state='queued' AND ${where}`).run(
      error,
      clock(),
      ...values,
    );
  }
  function expire() {
    end("Worker stopped renewing its job", "lease<?", clock());
    drop("No worker took the job within a day", "created<?", clock() - queueLimit);
  }
  function lose(worker: string) {
    end("Worker revoked", "worker=?", worker);
    drop("Pinned worker revoked", "pin=?", worker);
  }
  const unpin = (worker: string, project: string) =>
    drop("Project withdrawn from the pinned worker", "pin=? AND project=?", worker, project);
  // A job whose patch is still stored may have reached the worker or not, so it is neither sent again nor queued
  // again. Its worker stops it at the next heartbeat. A job the worker acknowledged keeps running. A hub from before
  // approvals has no withdrawal to call this, so a repeated claim calls it too.
  const withdraw = (worker: string) =>
    end(
      "Project not approved for the worker before it acknowledged the job",
      "worker=? AND patch IS NOT NULL AND project NOT IN (SELECT project FROM approvals WHERE id=jobs.worker)",
      worker,
    );

  function approvals() {
    const projects = new Map<string, Set<string>>();
    for (const { id, project } of sql("SELECT id, project FROM approvals ORDER BY project").iterate()) {
      projects.set(String(id), (projects.get(String(id)) ?? new Set()).add(String(project)));
    }
    return projects;
  }

  // A worker offers what its heartbeat names, but only the projects the operator approved for it count.
  function available(): Array<Runner> {
    const now = clock();
    const approved = approvals();
    return sql(
      `SELECT id, seen, reserved, info,
      (SELECT count(*) FROM jobs WHERE worker=m.id AND state IN ${busy}) AS used
      FROM machines m WHERE id IN (SELECT id FROM clients WHERE kind='worker') ORDER BY id`,
    )
      .all()
      .map((row) => {
        const info: Heartbeat | null = row.info ? JSON.parse(String(row.info)) : null;
        const seen = row.seen === null ? null : Number(row.seen);
        const used = Number(row.used);
        const blocked =
          !info || seen === null || seen <= now - staleAfter
            ? "Offline"
            : row.reserved
              ? "Reserved"
              : (held(info) ?? (used >= info.slots ? full : null));
        const projects = approved.get(String(row.id));
        return {
          worker: String(row.id),
          seen,
          reserved: !!row.reserved,
          blocked,
          used,
          slots: info?.slots ?? 0,
          os: info?.sample.os,
          arch: info?.sample.arch,
          cpu: info?.sample.cpu,
          offers: info?.offers.filter((o) => projects?.has(o.project)) ?? [],
        };
      });
  }

  function runners() {
    expire();
    return available();
  }

  function getJob(id: string, after = 0) {
    expire();
    const row = sql(`SELECT ${jobFields} FROM jobs WHERE id=?`).get(id);
    if (!row) {
      throw new NotFound({ message: "Unknown job" });
    }
    // A watcher is usually at the end. Seek backwards to the last complete part it has seen,
    // then join the rest in sequence order. A full read skips the backwards search.
    const parts = sql(
      `SELECT min(start) AS start, max(stop) AS stop, group_concat(text, '') AS log FROM (
        SELECT start, stop, text FROM job_log WHERE job=?1 AND stop>?2 AND seq > coalesce((
          SELECT seq FROM job_log WHERE job=?1 AND ?2>0 AND stop<=?2 ORDER BY seq DESC LIMIT 1
        ), 0) ORDER BY seq
      )`,
    ).get(id, after);
    const logEnd = Number(
      parts?.stop ?? sql("SELECT stop FROM job_log WHERE job=? ORDER BY seq DESC LIMIT 1").get(id)?.stop ?? 0,
    );
    return detail({
      ...row,
      log: parts?.log ?? "",
      logStart: Number(parts?.start ?? logEnd),
      logEnd,
    });
  }

  function submit(input: Submission) {
    const compatible = sql(
      `SELECT 1 FROM machines m, json_each(m.info, '$.offers') offer
      WHERE offer.value ->> 'project'=? AND offer.value ->> 'task'=? AND (? IS NULL OR m.id=?)
      AND (m.id, offer.value ->> 'project') IN (SELECT id, project FROM approvals) LIMIT 1`,
    ).get(input.project, input.task, input.pin ?? null, input.pin ?? null);
    if (!compatible) {
      throw new Unprocessable({ message: "No worker advertises that project and job" });
    }
    if (input.replaces) {
      // One that a worker took goes on until that worker hears of its end, and would run beside the new one.
      if (getJob(input.replaces).state !== "queued") {
        throw new Conflict({ message: "The job no longer waits, so it was not sent again" });
      }
      cancel(input.replaces);
    }
    const id = randomUUID();
    const patch = Buffer.from(input.patch, "base64");
    sql("INSERT INTO jobs(id, project, task, [commit], pin, patch, bytes, created) VALUES(?,?,?,?,?,?,?,?)").run(
      id,
      input.project,
      input.task,
      input.commit,
      input.pin ?? null,
      patch,
      patch.length,
      clock(),
    );
    return getJob(id);
  }

  // A job's commit matters only when some worker has it checked out, so each project, task and pin is judged
  // once per such commit, when the queue first shows it, and once for every other commit.
  // A worker that would not get a commit nobody has checked out cannot get another worker's commit either:
  // that worker is ahead of it, or if it is blocked the job goes where an unknown commit would, or nowhere.
  // Such a worker can only win its own commit, so SQLite leaves the rest of the queue out.
  function nextJob(worker: string) {
    const groups = sql(`SELECT DISTINCT project, task, pin FROM jobs WHERE ${queuedFor}`).all(worker);
    const index = offersByRecipe(groups.length ? available() : []);
    const wins = new Map<string, (commit: string) => boolean>();
    const own = new Set<string>();
    let anyCommit = false;
    for (const row of groups) {
      const known = index.get(recipe(row.project, row.task)) ?? [];
      const mine = known.find((o) => o.runner.worker === worker);
      if (!mine) {
        continue;
      }
      const offers = row.pin ? [mine] : known;
      const heads = new Set(offers.map((o) => o.head));
      const verdicts = new Map<string | null, boolean>();
      const goes = (commit: string | null) => {
        const key = commit !== null && heads.has(commit) ? commit : null;
        const verdict = verdicts.get(key) ?? destination(offers, key) === worker;
        verdicts.set(key, verdict);
        return verdict;
      };
      if (goes(null)) {
        anyCommit = true;
      } else if (goes(mine.head)) {
        own.add(mine.head);
      } else {
        continue;
      }
      wins.set(group(row), goes);
    }
    if (!wins.size) {
      return null;
    }
    const queue = sql(
      `SELECT id, project, task, pin, [commit] FROM jobs
      WHERE ${queuedFor} AND (? OR [commit] IN (SELECT value FROM json_each(?))) ORDER BY created, rowid`,
    );
    for (const row of queue.iterate(worker, Number(anyCommit), JSON.stringify([...own]))) {
      if (wins.get(group(row))?.(String(row.commit))) {
        return String(row.id);
      }
    }
    return null;
  }

  // The patch stays on a claimed job until its worker acknowledges it.
  // A worker that lost the reply repeats the request id and receives the same job, never a second one.
  // The id stays with its job for good: a repeat that arrives after the job ended or expired gets nothing,
  // so the worker takes a new id after every reply it reads.
  // A job cancelled before the acknowledgement is not delivered again. The repeat ends it as cancelled,
  // and if its worker did read the first reply, the next heartbeat stops the command.
  function claim(id: string, requestId: string): Assignment | null {
    expire();
    if (sql("SELECT 1 FROM jobs WHERE worker=? AND claimKey=?").get(id, requestId)) {
      sql(
        `UPDATE jobs SET state='cancelled', finished=?, patch=NULL
        WHERE worker=? AND claimKey=? AND state='cancelling' AND patch IS NOT NULL`,
      ).run(clock(), id, requestId);
      withdraw(id);
      return assignment(
        sql(
          `UPDATE jobs SET lease=? WHERE worker=? AND claimKey=? AND state IN ${busy} AND patch IS NOT NULL
          RETURNING ${assigned}`,
        ).get(clock() + lease, id, requestId),
      );
    }
    const next = nextJob(id);
    if (!next) {
      return null;
    }
    const now = clock();
    return assignment(
      sql(
        `UPDATE jobs SET state='running', worker=?, started=?, lease=?, claimKey=?
        WHERE id=? AND state='queued' AND patch IS NOT NULL RETURNING ${assigned}`,
      ).get(id, now, now + lease, requestId, next),
    );
  }

  // A worker claims only when this is true, so an idle fleet does not send a claim with every heartbeat.
  // It may be true when another worker wins the job; it is never false while a claim could succeed.
  function waiting(worker: string, offers: Heartbeat["offers"]) {
    return (
      offers.length > 0 &&
      sql(
        `SELECT DISTINCT project, task FROM jobs
        WHERE ${queuedFor} AND project IN (SELECT project FROM approvals WHERE id=?)`,
      )
        .all(worker, worker)
        .some((row) => offers.some((o) => o.project === row.project && o.task === row.task))
    );
  }

  function renew(worker: string, active: ReadonlyArray<string>) {
    const until = clock() + lease;
    const keep = sql(
      `UPDATE jobs SET lease=?, patch=NULL WHERE worker=? AND id=? AND state IN ${busy} RETURNING state`,
    );
    return active.filter((job) => {
      const row = keep.get(until, worker, job);
      return !row || row.state === "cancelling";
    });
  }

  function cancel(id: string) {
    sql("UPDATE jobs SET state='cancelled', finished=?, patch=NULL WHERE id=? AND state='queued'").run(clock(), id);
    sql("UPDATE jobs SET state='cancelling' WHERE id=? AND state IN ('running','publishing')").run(id);
    return getJob(id);
  }

  // logSeq, not the key of job_log, decides whether a part is new: a late repeat of a part the trim already removed
  // would pass a key check. Only whole parts are trimmed, so the newest part always stays.
  function output(worker: string, id: string, log: string, publishing: boolean, sequence: number) {
    const row = sql(`SELECT state, logSeq FROM jobs WHERE id=? AND worker=? AND state IN ${busy} AND lease>=?`).get(
      id,
      worker,
      clock(),
    );
    if (!row) {
      return { cancel: true };
    }
    if (Number(row.logSeq) < sequence && log !== "") {
      const start = Number(sql("SELECT stop FROM job_log WHERE job=? ORDER BY seq DESC LIMIT 1").get(id)?.stop ?? 0);
      const stop = start + log.length;
      sql("INSERT INTO job_log (job, seq, start, stop, text) VALUES (?,?,?,?,?)").run(id, sequence, start, stop, log);
      sql(
        `DELETE FROM job_log WHERE job=?1 AND seq < (
        SELECT seq FROM job_log WHERE job=?1 AND start >= ?2 ORDER BY seq LIMIT 1)`,
      ).run(id, stop - maxLog);
    }
    sql(
      `UPDATE jobs SET patch=NULL, logSeq=max(logSeq, ?),
      state=CASE WHEN ? AND state='running' THEN 'publishing' ELSE state END WHERE id=?`,
    ).run(sequence, Number(publishing), id);
    return { cancel: row.state === "cancelling" };
  }

  function finish(worker: string, id: string, result: Completion) {
    const now = clock();
    const row = sql(
      `UPDATE jobs SET state=?, patch=NULL, exitCode=?, error=?, finished=?
      WHERE id=? AND worker=? AND state IN ${busy} AND lease>=?`,
    ).run(result.state, result.exitCode, result.error, now, id, worker, now);
    if (!row.changes) {
      const recorded = sql(
        "SELECT 1 FROM jobs WHERE id=? AND worker=? AND state=? AND exitCode=? AND error IS ?",
      ).get(id, worker, result.state, result.exitCode, result.error);
      if (recorded) {
        return;
      }
      throw new Conflict({ message: "Job is no longer assigned to this worker" });
    }
  }

  // Requests expire leases and old queued jobs on their own, but a hub nobody calls still needs this pass.
  function sweep() {
    expire();
    sql("DELETE FROM jobs WHERE finished IS NOT NULL AND finished<?").run(clock() - retention);
  }

  return {
    approvals,
    expire,
    lose,
    withdraw,
    unpin,
    runners,
    getJob,
    submit,
    claim,
    waiting,
    renew,
    cancel,
    output,
    finish,
    sweep,
  };
}
