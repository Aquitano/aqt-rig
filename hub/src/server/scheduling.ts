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

type Offer = { runner: Runner; project: string; task: string; head: string; fetch?: boolean };
type Row = Record<string, SQLOutputValue>;

const load = ({ used, slots }: Runner) => used / slots;
const recipe = (project: SQLOutputValue, task: SQLOutputValue) => `${project}\0${task}`;

// Only a runner's first offer for a project and task counts.
function offersByRecipe(fleet: ReadonlyArray<Runner>) {
  const index = new Map<string, Array<Offer>>();
  for (const runner of fleet) {
    for (const { project, task, head, fetch } of runner.offers) {
      const key = recipe(project, task);
      const offers = index.get(key) ?? [];
      if (offers.at(-1)?.runner !== runner) {
        offers.push({ runner, project, task, head, fetch });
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
      `SELECT min(start) AS start, max(stop) AS stop, group_concat(text, '' ORDER BY seq) AS log FROM (
        SELECT seq, start, stop, text FROM job_log WHERE job=?1 AND stop>?2 AND seq > coalesce((
          SELECT seq FROM job_log WHERE job=?1 AND ?2>0 AND stop<=?2 ORDER BY seq DESC LIMIT 1
        ), 0)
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

  // Bind null too. With a literal IS NULL, SQLite can choose the state index and scan unrelated jobs.
  const queued = (pin: string | null) => !!sql("SELECT 1 FROM jobs WHERE state='queued' AND pin IS ? LIMIT 1").get(pin);
  const first = `SELECT id, created, rowid AS position, [commit] FROM jobs
    WHERE state='queued' AND pin IS ? AND project=? AND task=?`;
  const oldest = "ORDER BY created, rowid LIMIT 1";
  const front = () =>
    sql("SELECT id, project, task, pin, [commit] FROM jobs WHERE state='queued' ORDER BY created, rowid LIMIT 2").all();

  // If a worker loses the first job, it can still win a later one at its own revision, or one
  // without a better match. Leave the skipped revisions in SQLite even for a long queue.
  function unpinned(mine: Offer, offers: ReadonlyArray<Offer>) {
    const { project, task, runner, head } = mine;
    const row = sql(`${first} ${oldest}`).get(null, project, task);
    const wins = (revision: string | null) => destination(offers, revision) === runner.worker;
    if (!row || wins(String(row.commit))) {
      return row;
    }
    if (!wins(null)) {
      return wins(head) ? sql(`${first} AND [commit]=? ${oldest}`).get(null, project, task, head) : undefined;
    }
    const heads = new Set(offers.map((offer) => offer.head));
    const other = [...heads].filter((revision) => !wins(revision));
    return sql(`${first} AND [commit] NOT IN (SELECT value FROM json_each(?)) ${oldest}`).get(
      null,
      project,
      task,
      JSON.stringify(other),
    );
  }

  // Each lookup follows the queue for one offer and pin. The earliest match across them
  // wins, including when several jobs were submitted in the same millisecond.
  function nextJob(worker: string, index: Map<string, Array<Offer>>, pinned: boolean, open: boolean) {
    // The usual case is one job and many offers. Only look up its recipe.
    const [job, more] = front();
    const known = job && index.get(recipe(job.project, job.task));
    if (known && (!job.pin || job.pin === worker)) {
      const eligible = job.pin ? known.filter((o) => o.runner.worker === worker) : known;
      if (destination(eligible, String(job.commit)) === worker) {
        return String(job.id);
      }
    }
    if (!more) {
      return null;
    }
    let best: Row | undefined;
    for (const offers of index.values()) {
      const mine = offers.find((o) => o.runner.worker === worker);
      if (!mine || mine.runner.blocked) {
        continue;
      }
      const own = pinned && sql(`${first} ${oldest}`).get(worker, mine.project, mine.task);
      for (const row of [own, open && unpinned(mine, offers)]) {
        if (
          row &&
          (!best ||
            Number(row.created) < Number(best.created) ||
            (row.created === best.created && Number(row.position) < Number(best.position)))
        ) {
          best = row;
        }
      }
    }
    return best ? String(best.id) : null;
  }

  const hasClaim = (worker: string, requestId: string) =>
    !!sql("SELECT 1 FROM jobs WHERE worker=? AND claimKey=?").get(worker, requestId);

  // The patch stays on a claimed job until its worker acknowledges it.
  // A worker that lost the reply repeats the request id and receives the same job, never a second one.
  // The id stays with its job for good: a repeat that arrives after the job ended or expired gets nothing,
  // so the worker takes a new id after every reply it reads.
  // A job cancelled before the acknowledgement is not delivered again. The repeat ends it as cancelled,
  // and if its worker did read the first reply, the next heartbeat stops the command.
  function replay(id: string, requestId: string) {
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

  // Held claims run together in one synchronous pass. Share the fleet until a claim changes its load.
  function claimBatch() {
    let index: Map<string, Array<Offer>> | undefined;
    return (id: string, requestId: string): Assignment | null => {
      if (!index) {
        expire();
      }
      if (hasClaim(id, requestId)) {
        index = undefined;
        return replay(id, requestId);
      }
      const pinned = queued(id);
      const open = queued(null);
      if (!pinned && !open) {
        return null;
      }
      index ??= offersByRecipe(available());
      const next = nextJob(id, index, pinned, open);
      if (!next) {
        return null;
      }
      index = undefined;
      const now = clock();
      return assignment(
        sql(
          `UPDATE jobs SET state='running', worker=?, started=?, lease=?, claimKey=?
          WHERE id=? AND state='queued' AND patch IS NOT NULL RETURNING ${assigned}`,
        ).get(id, now, now + lease, requestId, next),
      );
    };
  }

  // A worker claims only when this is true, so an idle fleet does not send a claim with every heartbeat.
  // It may be true when another worker wins the job; it is never false while a claim could succeed.
  function waiting(worker: string, offers: Heartbeat["offers"]) {
    if (!offers.length || (!queued(null) && !queued(worker))) {
      return false;
    }
    if (offers.length > 1) {
      const [job, more] = front();
      if (job && !more) {
        return (
          offers.some((o) => o.project === job.project && o.task === job.task) &&
          !!sql("SELECT 1 FROM approvals WHERE id=? AND project=?").get(worker, job.project)
        );
      }
    }
    const match = "SELECT 1 FROM jobs WHERE state='queued' AND project=?2 AND task=?3";
    const approved = sql(`SELECT 1 FROM approvals WHERE id=?1 AND project=?2
      AND (EXISTS (${match} AND pin IS ?4) OR EXISTS (${match} AND pin=?1))`);
    return offers.some(({ project, task }) => approved.get(worker, project, task, null));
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
    claim: (worker: string, requestId: string) => claimBatch()(worker, requestId),
    claimBatch,
    hasClaim,
    waiting,
    renew,
    cancel,
    output,
    finish,
    sweep,
  };
}
