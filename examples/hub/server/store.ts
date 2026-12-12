import { randomBytes, randomUUID, createHash } from "node:crypto";
import { DatabaseSync } from "node:sqlite";
import { HTTPException } from "hono/http-exception";
import {
  held,
  job,
  jobDetail,
  maxLog,
  minute,
  staleAfter,
  type Assignment,
  type Completion,
  type Heartbeat,
  type Host,
  type Report,
  type ReportEvent,
  type Submission,
} from "../contract.ts";
import { describe } from "./reports.ts";

const digest = (token: string) => createHash("sha256").update(token).digest("hex");
const fields = "id, project, task, [commit], pin, worker, state, created, started, finished, exitCode, error, bytes";
const busy = "('running','publishing','cancelling')";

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
  const known = choices.some((c) => c.match && c.runner.blocked !== "Offline");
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

export function openStore(file: string, clock = Date.now) {
  const db = new DatabaseSync(file);
  db.exec(`
    PRAGMA journal_mode = WAL;
    PRAGMA busy_timeout = 3000;
    CREATE TABLE IF NOT EXISTS clients (
      id TEXT, kind TEXT, hash TEXT UNIQUE, PRIMARY KEY (id,kind)
    );
    CREATE TABLE IF NOT EXISTS machines (
      id TEXT PRIMARY KEY, reserved INTEGER DEFAULT 0, seen INTEGER, info TEXT, observed INTEGER, interval INTEGER DEFAULT 3600
    );
    CREATE TABLE IF NOT EXISTS reports (
      seq INTEGER PRIMARY KEY, id TEXT, event TEXT, body TEXT
    );
    CREATE INDEX IF NOT EXISTS history ON reports (id,seq);
    CREATE TABLE IF NOT EXISTS readings (
      id TEXT, at INTEGER, read REAL, write REAL, busy REAL, PRIMARY KEY (id,at)
    );
    CREATE TABLE IF NOT EXISTS jobs (
      id TEXT PRIMARY KEY, project TEXT, task TEXT, [commit] TEXT, pin TEXT,
      worker TEXT, state TEXT DEFAULT 'queued', created INTEGER, started INTEGER, finished INTEGER,
      exitCode INTEGER, error TEXT, patch BLOB, bytes INTEGER, log TEXT DEFAULT '', lease INTEGER
    );
    CREATE INDEX IF NOT EXISTS by_state ON jobs (state,created);
    CREATE TABLE IF NOT EXISTS changes (repo TEXT, number INTEGER, body TEXT, PRIMARY KEY(repo,number));
  `);
  if (!db.prepare("SELECT 1 FROM pragma_table_info('jobs') WHERE name='logSeq'").get()) {
    db.exec("ALTER TABLE jobs ADD COLUMN logSeq INTEGER NOT NULL DEFAULT 0");
  }

  function issue(kind: "worker" | "submitter", id: string) {
    const token = randomBytes(32).toString("base64url");
    const result = db.prepare("INSERT OR IGNORE INTO clients VALUES(?,?,?)").run(id, kind, digest(token));
    if (!result.changes)
      throw new HTTPException(409, { message: "Already registered. Revoke the old token before issuing another." });
    if (kind === "worker") db.prepare("INSERT OR IGNORE INTO machines(id) VALUES(?)").run(id);
    return token;
  }

  function identify(token: string) {
    const row = db.prepare("SELECT kind, id FROM clients WHERE hash=?").get(digest(token));
    return row && { id: String(row.id), kind: String(row.kind) };
  }

  function revoke(kind: string, id: string) {
    db.prepare("DELETE FROM clients WHERE kind=? AND id=?").run(kind, id);
    if (kind === "worker") {
      db.prepare("UPDATE machines SET seen=NULL, info=NULL, observed=NULL WHERE id=?").run(id);
      db.prepare(
        `UPDATE jobs SET state='lost', error='Worker revoked', finished=? WHERE worker=? AND state IN ${busy}`,
      ).run(clock(), id);
    }
  }

  function report(data: Report, event: ReportEvent["event"], source: ReportEvent["source"]) {
    const { id } = data.machine;
    if ("health" in data && data.sync.interval_seconds > 0) {
      db.prepare("UPDATE machines SET interval=? WHERE id=?").run(data.sync.interval_seconds, id);
    }
    const meta = describe(data, event, source, clock());
    db.prepare("INSERT INTO reports(id, event, body) VALUES(?,?,?)").run(
      id,
      JSON.stringify(meta),
      JSON.stringify(data),
    );
    db.prepare(
      "DELETE FROM reports WHERE id=? AND seq < (SELECT seq FROM reports WHERE id=? ORDER BY seq DESC LIMIT 1 OFFSET 95)",
    ).run(id, id);
  }

  function reserved(id: string) {
    return !!db.prepare("SELECT reserved FROM machines WHERE id=?").get(id)?.reserved;
  }

  function reserve(id: string, value: boolean) {
    const result = db.prepare("UPDATE machines SET reserved=? WHERE id=?").run(Number(value), id);
    if (!result.changes) throw new HTTPException(404, { message: "Unknown worker" });
  }

  function expire() {
    const now = clock();
    db.prepare(
      `UPDATE jobs SET state='lost', error='Worker stopped renewing its job', finished=? WHERE state IN ${busy} AND lease<?`,
    ).run(now, now);
  }

  function heartbeat(id: string, value: Heartbeat) {
    const now = clock();
    expire();
    const old = db.prepare("SELECT info,observed FROM machines WHERE id=?").get(id);
    const observed = value.inventory ? now : (old?.observed ?? null);
    if (!value.inventory && old?.info) {
      const previous: Heartbeat = JSON.parse(String(old.info));
      value.inventory = previous.inventory;
      value.inventoryError ??= previous.inventoryError;
    }
    db.prepare("UPDATE machines SET seen=?, info=?, observed=? WHERE id=?").run(
      now,
      JSON.stringify(value),
      observed,
      id,
    );
    const cancel: string[] = [];
    for (const job of value.active) {
      const row = db
        .prepare(`UPDATE jobs SET lease=? WHERE worker=? AND id=? AND state IN ${busy} RETURNING state`)
        .get(now + 90_000, id, job);
      if (!row || row.state === "cancelling") cancel.push(job);
    }
    db.prepare("INSERT OR REPLACE INTO readings VALUES(?,?,?,?,?)").run(
      id,
      now,
      value.sample.read,
      value.sample.write,
      Math.min(1, value.active.length / value.slots),
    );
    db.prepare("DELETE FROM readings WHERE id=? AND at<?").run(id, now - 61 * minute);
    return { reserved: reserved(id), cancel };
  }

  function hosts(): Host[] {
    const rows = db
      .prepare(
        `SELECT id, reserved, seen, info, observed, interval FROM machines
      WHERE id IN (SELECT id FROM clients WHERE kind='worker') ORDER BY id COLLATE NOCASE`,
      )
      .all();
    return rows.map((row) => {
      const id = String(row.id);
      const latest = db.prepare("SELECT body FROM reports WHERE id=? ORDER BY seq DESC LIMIT 1").get(id);
      const readings = db
        .prepare(
          `SELECT at - at % ? AS bucket, avg(read) AS r, avg(write) AS w, avg(busy) AS load
        FROM readings WHERE id=? AND at>=? GROUP BY bucket ORDER BY bucket`,
        )
        .all(minute, id, clock() - 60 * minute);
      return {
        id,
        interval: Number(row.interval),
        reserved: !!row.reserved,
        seen: row.seen === null ? null : Number(row.seen),
        observed: row.observed === null ? null : Number(row.observed),
        info: row.info ? JSON.parse(String(row.info)) : null,
        report: latest ? JSON.parse(String(latest.body)) : null,
        history: db
          .prepare("SELECT event FROM reports WHERE id=? ORDER BY seq DESC")
          .all(id)
          .map((r) => JSON.parse(String(r.event))),
        readings: readings.map((r) => ({
          at: Number(r.bucket),
          busy: Number(r.load),
          read: r.r === null ? null : Number(r.r),
          write: r.w === null ? null : Number(r.w),
        })),
      };
    });
  }

  function submit(input: Submission) {
    const compatible = db
      .prepare(
        `SELECT 1 FROM machines m, json_each(m.info, '$.offers') offer
      WHERE offer.value ->> 'project'=? AND offer.value ->> 'task'=? AND (? IS NULL OR m.id=?) LIMIT 1`,
      )
      .get(input.project, input.task, input.pin ?? null, input.pin ?? null);
    if (!compatible) throw new HTTPException(422, { message: "No worker advertises that project and job" });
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
              : (held(info) ?? (used >= info.slots ? "All slots in use" : null));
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

  function claim(id: string): Assignment | null {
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
    const pending = db
      .prepare("SELECT CAST(patch AS BLOB) AS patch FROM jobs WHERE id=? AND state='queued'")
      .get(next.id);
    if (!(pending?.patch instanceof Uint8Array)) return null;
    const claimed = db
      .prepare(
        "UPDATE jobs SET state='running', worker=?, started=?, lease=?, patch=NULL WHERE id=? AND state='queued'",
      )
      .run(id, now, now + 90_000, next.id);
    return claimed.changes
      ? {
          id: String(next.id),
          project: String(next.project),
          task: String(next.task),
          commit: String(next.commit),
          patch: Buffer.from(pending.patch).toString("base64"),
        }
      : null;
  }

  function getJob(id: string) {
    expire();
    const row = db.prepare(`SELECT ${fields}, log FROM jobs WHERE id=?`).get(id);
    if (!row) throw new HTTPException(404, { message: "Unknown job" });
    return jobDetail.parse(row);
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
        `UPDATE jobs SET log=CASE WHEN logSeq < ? THEN substr(log || ?, -?) ELSE log END,
      logSeq=max(logSeq, ?), state=CASE WHEN ? AND state='running' THEN 'publishing' ELSE state END
      WHERE id=? AND worker=? AND state IN ${busy} AND lease>=? RETURNING state`,
      )
      .get(sequence, log, maxLog, sequence, Number(publishing), id, worker, clock());
    return { cancel: !row || row.state === "cancelling" };
  }

  function finish(worker: string, id: string, result: Completion) {
    const row = db
      .prepare(
        `UPDATE jobs SET state=CASE WHEN state='cancelling' THEN 'cancelled' ELSE ? END,
      exitCode=?, error=?, finished=? WHERE id=? AND worker=? AND state IN ${busy} AND lease>=?`,
      )
      .run(result.state, result.exitCode, result.error, clock(), id, worker, clock());
    if (!row.changes) {
      const recorded = db
        .prepare("SELECT 1 FROM jobs WHERE id=? AND worker=? AND state IN (?, 'cancelled') AND exitCode=? AND error IS ?")
        .get(id, worker, result.state, result.exitCode, result.error);
      if (recorded) return;
      throw new HTTPException(409, { message: "Job is no longer assigned to this worker" });
    }
    db.prepare("DELETE FROM jobs WHERE finished IS NOT NULL AND finished<?").run(clock() - 14 * 86400_000);
  }

  function snapshot() {
    expire();
    return {
      at: clock(),
      hosts: hosts(),
      jobs: db
        .prepare(`SELECT ${fields} FROM jobs ORDER BY created DESC, rowid DESC`)
        .all()
        .map((row) => job.parse(row)),
      submitters: db
        .prepare("SELECT id FROM clients WHERE kind='submitter' ORDER BY id")
        .all()
        .map((r) => String(r.id)),
    };
  }
  return {
    db,
    issue,
    identify,
    revoke,
    reserve,
    report,
    heartbeat,
    submit,
    runners,
    claim,
    getJob,
    cancel,
    output,
    finish,
    snapshot,
  };
}

export type Store = ReturnType<typeof openStore>;
