import { randomUUID } from "node:crypto";
import type { DatabaseSync, SQLOutputValue } from "node:sqlite";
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
import { busy, jobFields, type Clock } from "./persistence.ts";

const lease = 90_000;
const retention = 14 * 86400_000;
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

function destination(runners: Runner[], project: string, task: string, revision: string, pin: string | null) {
  const choices = runners.flatMap((runner) => {
    if (pin && runner.worker !== pin) return [];
    const offer = runner.offers.find((o) => o.project === project && o.task === task);
    if (!offer) return [];
    return [{ runner, match: offer.head === revision ? 2 : offer.fetch ? 1 : 0 }];
  });
  // A worker that can reach the revision makes the others wait while it is free or working.
  // One that is offline, reserved or held back does not, or the job would wait on it for good.
  const known = choices.some((c) => c.match && (!c.runner.blocked || c.runner.blocked === full));
  return choices
    .filter((c) => !c.runner.blocked && (!known || c.match))
    .sort(
      (a, b) =>
        b.match - a.match ||
        a.runner.used / a.runner.slots - b.runner.used / b.runner.slots ||
        (a.runner.cpu ?? 100) - (b.runner.cpu ?? 100) ||
        b.runner.slots - a.runner.slots,
    )[0]?.runner.worker;
}

function assignment(row: Record<string, SQLOutputValue> | undefined): Assignment | null {
  if (!(row?.patch instanceof Uint8Array)) return null;
  return {
    id: String(row.id),
    project: String(row.project),
    task: String(row.task),
    commit: String(row.commit),
    patch: Buffer.from(row.patch).toString("base64"),
  };
}

export function jobQueue(db: DatabaseSync, clock: Clock) {
  function end(error: string, where: string, ...values: (string | number)[]) {
    db.prepare(
      `UPDATE jobs SET state='lost', error=?, finished=?, patch=NULL WHERE state IN ${busy} AND ${where}`,
    ).run(error, clock(), ...values);
  }
  const expire = () => end("Worker stopped renewing its job", "lease<?", clock());
  const lose = (worker: string) => end("Worker revoked", "worker=?", worker);

  function runners(): Runner[] {
    const now = clock();
    expire();
    return db
      .prepare(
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
          offers: info?.offers ?? [],
        };
      });
  }

  function getJob(id: string) {
    expire();
    const row = db.prepare(`SELECT ${jobFields}, log FROM jobs WHERE id=?`).get(id);
    if (!row) throw new NotFound({ message: "Unknown job" });
    return detail(row);
  }

  function submit(input: Submission) {
    const compatible = db
      .prepare(
        `SELECT 1 FROM machines m, json_each(m.info, '$.offers') offer
      WHERE offer.value ->> 'project'=? AND offer.value ->> 'task'=? AND (? IS NULL OR m.id=?) LIMIT 1`,
      )
      .get(input.project, input.task, input.pin ?? null, input.pin ?? null);
    if (!compatible) throw new Unprocessable({ message: "No worker advertises that project and job" });
    const id = randomUUID();
    const patch = Buffer.from(input.patch, "base64");
    db.prepare("INSERT INTO jobs(id, project, task, [commit], pin, patch, bytes, created) VALUES(?,?,?,?,?,?,?,?)").run(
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

  // The patch stays on a job claimed under a request id until its worker acknowledges it.
  // A worker that lost the reply repeats the id and receives the same job, never a second one.
  // The id stays with its job for good: a repeat that arrives after the job ended or expired gets nothing,
  // so the worker takes a new id after every reply it reads.
  // A job cancelled before the acknowledgement is not delivered again. The repeat ends it as cancelled,
  // and if its worker did read the first reply, the next heartbeat stops the command.
  function claim(id: string, requestId?: string): Assignment | null {
    expire();
    if (requestId && db.prepare("SELECT 1 FROM jobs WHERE worker=? AND claimKey=?").get(id, requestId)) {
      db.prepare(
        `UPDATE jobs SET state='cancelled', finished=?, patch=NULL
        WHERE worker=? AND claimKey=? AND state='cancelling' AND patch IS NOT NULL`,
      ).run(clock(), id, requestId);
      return assignment(
        db
          .prepare(
            `UPDATE jobs SET lease=? WHERE worker=? AND claimKey=? AND state IN ${busy} AND patch IS NOT NULL
          RETURNING ${assigned}`,
          )
          .get(clock() + lease, id, requestId),
      );
    }
    if (!db.prepare("SELECT 1 FROM jobs WHERE state='queued' LIMIT 1").get()) return null;
    const available = runners();
    const next = db
      .prepare(
        `SELECT id, project, task, [commit], pin FROM jobs
      WHERE state='queued' AND (pin IS NULL OR pin=?) ORDER BY created, rowid`,
      )
      .all(id)
      .find(
        (row) =>
          destination(
            available,
            String(row.project),
            String(row.task),
            String(row.commit),
            row.pin ? String(row.pin) : null,
          ) === id,
      );
    if (!next) return null;
    const now = clock();
    const claimed = assignment(
      db
        .prepare(
          `UPDATE jobs SET state='running', worker=?, started=?, lease=?, claimKey=?
        WHERE id=? AND state='queued' AND patch IS NOT NULL RETURNING ${assigned}`,
        )
        .get(id, now, now + lease, requestId ?? null, next.id),
    );
    if (claimed && !requestId) db.prepare("UPDATE jobs SET patch=NULL WHERE id=?").run(claimed.id);
    return claimed;
  }

  function renew(worker: string, active: readonly string[]) {
    const until = clock() + lease;
    const keep = db.prepare(
      `UPDATE jobs SET lease=?, patch=NULL WHERE worker=? AND id=? AND state IN ${busy} RETURNING state`,
    );
    return active.filter((job) => {
      const row = keep.get(until, worker, job);
      return !row || row.state === "cancelling";
    });
  }

  function cancel(id: string) {
    db.prepare("UPDATE jobs SET state='cancelled', finished=?, patch=NULL WHERE id=? AND state='queued'").run(
      clock(),
      id,
    );
    db.prepare("UPDATE jobs SET state='cancelling' WHERE id=? AND state IN ('running','publishing')").run(id);
    return getJob(id);
  }

  function output(worker: string, id: string, log: string, publishing: boolean, sequence: number) {
    const row = db
      .prepare(
        `UPDATE jobs SET log=CASE WHEN logSeq < ? THEN substr(log || ?, -?) ELSE log END, patch=NULL,
      logSeq=max(logSeq, ?), state=CASE WHEN ? AND state='running' THEN 'publishing' ELSE state END
      WHERE id=? AND worker=? AND state IN ${busy} AND lease>=? RETURNING state`,
      )
      .get(sequence, log, maxLog, sequence, Number(publishing), id, worker, clock());
    return { cancel: !row || row.state === "cancelling" };
  }

  function finish(worker: string, id: string, result: Completion) {
    const now = clock();
    const row = db
      .prepare(
        `UPDATE jobs SET state=CASE WHEN state='cancelling' THEN 'cancelled' ELSE ? END, patch=NULL,
      exitCode=?, error=?, finished=? WHERE id=? AND worker=? AND state IN ${busy} AND lease>=?`,
      )
      .run(result.state, result.exitCode, result.error, now, id, worker, now);
    if (!row.changes) {
      const recorded = db
        .prepare("SELECT 1 FROM jobs WHERE id=? AND worker=? AND state IN (?, 'cancelled') AND exitCode=? AND error IS ?")
        .get(id, worker, result.state, result.exitCode, result.error);
      if (recorded) return;
      throw new Conflict({ message: "Job is no longer assigned to this worker" });
    }
    db.prepare("DELETE FROM jobs WHERE finished IS NOT NULL AND finished<?").run(now - retention);
  }

  return { expire, lose, runners, getJob, submit, claim, renew, cancel, output, finish };
}
