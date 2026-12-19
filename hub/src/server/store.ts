import { createHash, randomBytes } from "node:crypto";
import { Option, Schema } from "effect";
import {
  badge as badgeChoice,
  minute,
  reportRejection,
  type BadgeChoice,
  type Heartbeat,
  type Host,
  type JobQuery,
  type Report,
  type ReportEvent,
  type ReportRejection,
} from "../contract/index.ts";
import { Conflict, Invalid, NotFound } from "./errors.ts";
import { jobHistory } from "./job-history.ts";
import { openDatabase, type Clock } from "./persistence.ts";
import { describe } from "./reports.ts";
import { jobQueue } from "./scheduling.ts";

const digest = (token: string) => createHash("sha256").update(token).digest("hex");
const storedBadge = Schema.decodeUnknownOption(Schema.fromJsonString(badgeChoice));
const storedRejection = Schema.decodeUnknownOption(Schema.fromJsonString(reportRejection));

export function openStore(file: string, clock: Clock = Date.now) {
  const { db, sql } = openDatabase(file);
  const queue = jobQueue(sql, clock);
  const history = jobHistory(sql, clock);

  function issue(kind: "worker" | "submitter", id: string, badge?: BadgeChoice) {
    if (badge && kind !== "worker") {
      throw new Invalid({ message: "Only a worker has a badge" });
    }
    const token = randomBytes(32).toString("base64url");
    if (!sql("INSERT OR IGNORE INTO clients VALUES(?,?,?)").run(id, kind, digest(token)).changes) {
      throw new Conflict({ message: "Already registered. Revoke the old token before issuing another." });
    }
    if (kind === "worker") {
      sql("INSERT OR IGNORE INTO machines(id) VALUES(?)").run(id);
    }
    if (badge) {
      setBadge(id, badge);
    }
    return token;
  }

  function identify(token: string) {
    const row = sql("SELECT kind, id FROM clients WHERE hash=?").get(digest(token));
    return row && { id: String(row.id), kind: String(row.kind) };
  }

  function revoke(kind: string, id: string) {
    sql("DELETE FROM clients WHERE kind=? AND id=?").run(kind, id);
    if (kind === "worker") {
      sql("UPDATE machines SET seen=NULL, info=NULL, observed=NULL, rejection=NULL WHERE id=?").run(id);
      sql("DELETE FROM inventories WHERE id=?").run(id);
      sql("DELETE FROM approvals WHERE id=?").run(id);
      queue.lose(id);
    }
  }

  function transaction<T>(work: () => T) {
    db.exec("BEGIN");
    try {
      const result = work();
      db.exec("COMMIT");
      return result;
    } catch (error) {
      if (db.isTransaction) {
        db.exec("ROLLBACK");
      }
      throw error;
    }
  }

  /** Commits without an fsync. Only for writes that a later request repairs after a power cut. */
  function relaxed<T>(work: () => T) {
    db.exec("PRAGMA synchronous=NORMAL");
    try {
      return transaction(work);
    } finally {
      db.exec("PRAGMA synchronous=FULL");
    }
  }

  function report(data: Report, event: ReportEvent["event"], source: ReportEvent["source"]) {
    const { id } = data.machine;
    const interval = "health" in data && data.sync.interval_seconds > 0 ? data.sync.interval_seconds : null;
    const meta = describe(data, event, source, clock());
    transaction(() => {
      sql("UPDATE machines SET interval=coalesce(?, interval), rejection=NULL WHERE id=?").run(interval, id);
      sql("INSERT INTO reports(id, event, body) VALUES(?,?,?)").run(id, JSON.stringify(meta), JSON.stringify(data));
      sql(
        "DELETE FROM reports WHERE id=? AND seq < (SELECT seq FROM reports WHERE id=? ORDER BY seq DESC LIMIT 1 OFFSET 95)",
      ).run(id, id);
    });
  }

  function rejectReport(id: string, rejection: Omit<ReportRejection, "at">) {
    sql("UPDATE machines SET rejection=? WHERE id=?").run(JSON.stringify({ at: clock(), ...rejection }), id);
  }

  function update(id: string, column: "reserved" | "badge", value: number | string | null) {
    if (!sql(`UPDATE machines SET ${column}=? WHERE id=?`).run(value, id).changes) {
      throw new NotFound({ message: "Unknown worker" });
    }
  }
  function approve(id: string, project: string, approved: boolean) {
    if (!sql("SELECT 1 FROM clients WHERE kind='worker' AND id=?").get(id)) {
      throw new NotFound({ message: "Unknown worker" });
    }
    if (approved) {
      sql("INSERT OR IGNORE INTO approvals VALUES(?,?)").run(id, project);
      return;
    }
    transaction(() => {
      sql("DELETE FROM approvals WHERE id=? AND project=?").run(id, project);
      queue.withdraw(id);
      queue.unpin(id, project);
    });
  }
  const reserve = (id: string, value: boolean) => update(id, "reserved", Number(value));
  const setBadge = (id: string, badge: BadgeChoice | null) => update(id, "badge", badge && JSON.stringify(badge));

  // A worker omits its inventory from most heartbeats, so the inventory has its own table and the machine row
  // written on every heartbeat stays small. One transaction commits the heartbeat's writes together.
  // A refusal says why the hub could not read the inventory the heartbeat carried.
  const heartbeat = (id: string, value: Heartbeat, refusal?: string) =>
    relaxed(() => beat(id, value, refusal?.slice(0, 512)));
  function beat(id: string, { inventory, inventoryError, inventoryDigest, ...info }: Heartbeat, refusal?: string) {
    const now = clock();
    queue.expire();
    // A refused inventory is held as its digest alone, so its worker stops sending it until it changes.
    const old = sql(
      `SELECT reserved, digest, error, inventory IS NULL AND digest IS NOT NULL AS refused
      FROM machines LEFT JOIN inventories USING (id) WHERE id=?`,
    ).get(id);
    const stored = old?.error ?? null;
    const arrived = inventory !== undefined || refusal !== undefined;
    // The Hub cannot reproduce the bytes a worker digests, so an inventory from an older worker is held without one.
    // A scan error replaces a refusal, and its digest goes too, so the next scan sends the inventory again.
    const held = arrived
      ? (inventoryDigest ?? null)
      : old?.refused && inventoryError !== undefined
        ? null
        : (old?.digest ?? null);
    const matched = !arrived && inventoryDigest !== undefined && inventoryDigest === held;
    const confirmed = inventory !== undefined || (matched && !old?.refused);
    const error = (refusal ?? (confirmed ? inventoryError : (inventoryError ?? stored))) ?? null;
    if (arrived || error !== stored || held !== (old?.digest ?? null)) {
      sql(
        `INSERT INTO inventories (id, inventory, digest, error) VALUES(?,?,?,?) ON CONFLICT(id) DO UPDATE SET
        inventory=CASE WHEN ? THEN NULL ELSE coalesce(excluded.inventory, inventory) END,
        digest=excluded.digest, error=excluded.error`,
      ).run(id, inventory ? JSON.stringify(inventory) : null, held, error, Number(refusal !== undefined));
    }
    sql("UPDATE machines SET seen=?, info=?, observed=CASE WHEN ? THEN ? ELSE observed END WHERE id=?").run(
      now,
      JSON.stringify(info),
      Number(confirmed),
      now,
      id,
    );
    const cancel = queue.renew(id, info.active);
    sql("INSERT OR REPLACE INTO readings VALUES(?,?,?,?,?)").run(
      id,
      now,
      info.sample.read,
      info.sample.write,
      Math.min(1, info.active.length / info.slots),
    );
    sql("DELETE FROM readings WHERE id=? AND at<?").run(id, now - 61 * minute);
    return {
      reserved: !!old?.reserved,
      cancel,
      queued: queue.waiting(id, info.offers),
      ...(inventoryDigest !== undefined && held !== null && { inventoryDigest: String(held) }),
    };
  }

  function hosts(): Array<Host> {
    const readings = Map.groupBy(
      sql(
        `SELECT id, at - at % ? AS bucket, avg(read) AS r, avg(write) AS w, avg(busy) AS load
        FROM readings WHERE at>=? GROUP BY id, bucket ORDER BY bucket`,
      ).iterate(minute, clock() - 60 * minute),
      (row) => String(row.id),
    );
    const approvals = queue.approvals();
    return sql(
      `SELECT m.id, reserved, seen, info, i.inventory, i.error, observed, interval, badge, rejection,
      (SELECT body FROM reports WHERE id=m.id ORDER BY seq DESC LIMIT 1) AS report
      FROM machines m LEFT JOIN inventories i USING (id)
      WHERE m.id IN (SELECT id FROM clients WHERE kind='worker') ORDER BY m.id COLLATE NOCASE`,
    )
      .all()
      .map((row) => {
        const id = String(row.id);
        const badge = Option.getOrUndefined(storedBadge(row.badge));
        const rejection = Option.getOrUndefined(storedRejection(row.rejection));
        const approved = approvals.get(id) ?? new Set<string>();
        const info: Heartbeat | null = row.info ? JSON.parse(String(row.info)) : null;
        const awaiting = info?.offers.filter((o) => !approved.has(o.project)) ?? [];
        return {
          id,
          interval: Number(row.interval),
          reserved: !!row.reserved,
          seen: row.seen === null ? null : Number(row.seen),
          observed: row.observed === null ? null : Number(row.observed),
          info: info
            ? {
                ...info,
                offers: info.offers.filter((o) => approved.has(o.project)),
                ...(row.inventory !== null && { inventory: JSON.parse(String(row.inventory)) }),
                ...(row.error !== null && { inventoryError: String(row.error) }),
              }
            : null,
          report: row.report ? JSON.parse(String(row.report)) : null,
          history: sql("SELECT event FROM reports WHERE id=? ORDER BY seq DESC")
            .all(id)
            .map((r) => JSON.parse(String(r.event))),
          readings: (readings.get(id) ?? []).map((r) => ({
            at: Number(r.bucket),
            busy: Number(r.load),
            read: r.r === null ? null : Number(r.r),
            write: r.w === null ? null : Number(r.w),
          })),
          ...(badge && { badge }),
          ...(rejection && { reportRejection: rejection }),
          ...(approved.size > 0 && { approved: [...approved] }),
          ...(awaiting.length > 0 && { awaiting }),
        };
      });
  }

  function snapshot() {
    queue.expire();
    return {
      at: clock(),
      hosts: hosts(),
      jobs: history.recent(),
      jobStats: history.stats(),
      submitters: sql("SELECT id FROM clients WHERE kind='submitter' ORDER BY id")
        .all()
        .map((r) => String(r.id)),
    };
  }

  function jobs(query: JobQuery) {
    queue.expire();
    return history.page(query);
  }

  const output: typeof queue.output = (...part) => relaxed(() => queue.output(...part));

  return {
    db,
    issue,
    identify,
    revoke,
    reserve,
    approve,
    setBadge,
    report,
    rejectReport,
    heartbeat,
    hosts,
    submit: queue.submit,
    runners: queue.runners,
    claim: queue.claim,
    getJob: queue.getJob,
    cancel: queue.cancel,
    output,
    finish: queue.finish,
    jobs,
    snapshot,
    sweep: queue.sweep,
  };
}

export type Store = ReturnType<typeof openStore>;
