import { createHash, randomBytes } from "node:crypto";
import { Option, Schema } from "effect";
import {
  badge as badgeChoice,
  minute,
  type BadgeChoice,
  type Heartbeat,
  type Host,
  type Report,
  type ReportEvent,
} from "../contract/index.ts";
import { Conflict, Invalid, NotFound } from "./errors.ts";
import { jobHistory, type JobQuery } from "./job-history.ts";
import { openDatabase, type Clock } from "./persistence.ts";
import { describe } from "./reports.ts";
import { jobQueue } from "./scheduling.ts";

const digest = (token: string) => createHash("sha256").update(token).digest("hex");
const storedBadge = Schema.decodeUnknownOption(Schema.fromJsonString(badgeChoice));

export function openStore(file: string, clock: Clock = Date.now) {
  const db = openDatabase(file);
  const queue = jobQueue(db, clock);
  const history = jobHistory(db, clock);

  function issue(kind: "worker" | "submitter", id: string, badge?: BadgeChoice) {
    if (badge && kind !== "worker") throw new Invalid({ message: "Only a worker has a badge" });
    const token = randomBytes(32).toString("base64url");
    const result = db.prepare("INSERT OR IGNORE INTO clients VALUES(?,?,?)").run(id, kind, digest(token));
    if (!result.changes)
      throw new Conflict({ message: "Already registered. Revoke the old token before issuing another." });
    if (kind === "worker") db.prepare("INSERT OR IGNORE INTO machines(id) VALUES(?)").run(id);
    if (badge) setBadge(id, badge);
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
      queue.lose(id);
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

  function update(id: string, column: "reserved" | "badge", value: number | string | null) {
    const result = db.prepare(`UPDATE machines SET ${column}=? WHERE id=?`).run(value, id);
    if (!result.changes) throw new NotFound({ message: "Unknown worker" });
  }
  const reserve = (id: string, value: boolean) => update(id, "reserved", Number(value));
  const setBadge = (id: string, badge: BadgeChoice | null) => update(id, "badge", badge && JSON.stringify(badge));

  function heartbeat(id: string, value: Heartbeat) {
    const now = clock();
    queue.expire();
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
    const cancel = queue.renew(id, value.active);
    db.prepare("INSERT OR REPLACE INTO readings VALUES(?,?,?,?,?)").run(
      id,
      now,
      value.sample.read,
      value.sample.write,
      Math.min(1, value.active.length / value.slots),
    );
    db.prepare("DELETE FROM readings WHERE id=? AND at<?").run(id, now - 61 * minute);
    const reserved = !!db.prepare("SELECT reserved FROM machines WHERE id=?").get(id)?.reserved;
    return { reserved, cancel };
  }

  function hosts(): Host[] {
    const rows = db
      .prepare(
        `SELECT id, reserved, seen, info, observed, interval, badge FROM machines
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
      const badge = Option.getOrUndefined(storedBadge(row.badge));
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
        ...(badge && { badge }),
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
      submitters: db
        .prepare("SELECT id FROM clients WHERE kind='submitter' ORDER BY id")
        .all()
        .map((r) => String(r.id)),
    };
  }

  function jobs(query: JobQuery) {
    queue.expire();
    return history.page(query);
  }

  return {
    db,
    issue,
    identify,
    revoke,
    reserve,
    setBadge,
    report,
    heartbeat,
    hosts,
    submit: queue.submit,
    runners: queue.runners,
    claim: queue.claim,
    getJob: queue.getJob,
    cancel: queue.cancel,
    output: queue.output,
    finish: queue.finish,
    jobs,
    snapshot,
  };
}

export type Store = ReturnType<typeof openStore>;
