import { createHash, randomBytes } from "node:crypto";
import type { SQLOutputValue } from "node:sqlite";
import { Option, Schema } from "effect";
import {
  badge as badgeChoice,
  held as heldBack,
  inventory,
  minute,
  report as reportBody,
  reportEvent,
  reportRejection,
  skillAgents,
  type AgentHosts,
  type BadgeChoice,
  type Heartbeat,
  type Host,
  type HostDetail,
  type JobQuery,
  type Report,
  type ReportEvent,
  type ReportRejection,
  type Rig,
  type Submission,
} from "../contract/index.ts";
import { agentLabels, issues } from "../domain/fleet.ts";
import { Conflict, Invalid, NotFound } from "./errors.ts";
import { jobHistory } from "./job-history.ts";
import { openDatabase, type Clock } from "./persistence.ts";
import { describe, reportSchema } from "./reports.ts";
import { jobQueue } from "./scheduling.ts";

const nullable = (value: SQLOutputValue) => (value === null ? null : Number(value));
const rounded = (value: number, digits: number) => Math.round(value * 10 ** digits) / 10 ** digits;
const average = (sum: SQLOutputValue, count: SQLOutputValue) => (count ? rounded(Number(sum) / Number(count), 1) : null);
const digest = (token: string) => createHash("sha256").update(token).digest("hex");
const storedBadge = Schema.decodeUnknownOption(Schema.fromJsonString(badgeChoice));
const storedRejection = Schema.decodeUnknownOption(Schema.fromJsonString(reportRejection));
const storedEvent = Schema.decodeUnknownOption(Schema.fromJsonString(reportEvent));
const storedReport = Schema.decodeUnknownOption(Schema.fromJsonString(reportBody));
const storedInventory = Schema.decodeUnknownOption(Schema.fromJsonString(inventory));
const storedSkills = Schema.decodeUnknownOption(Schema.fromJsonString(skillAgents));
const storedNames = Schema.decodeUnknownOption(Schema.fromJsonString(Schema.Array(Schema.String)));
const storedFindings = Schema.decodeUnknownOption(
  Schema.fromJsonString(
    Schema.Array(Schema.Struct({ severity: Schema.Literals(["failing", "attention"]), code: Schema.String, message: Schema.String })),
  ),
);
const names = (value: SQLOutputValue) => Option.getOrElse(storedNames(value), () => []);
const text = (value: SQLOutputValue, fallback: string) => (value === null ? fallback : String(value));
const verdicts = ["ok", "attention", "failing"] as const;
const workers = "m.id IN (SELECT id FROM clients WHERE kind='worker') ORDER BY m.id COLLATE NOCASE";
const newestReport = "LEFT JOIN reports r ON r.seq=(SELECT max(seq) FROM reports WHERE id=m.id)";

// A stored body can predate the current schema, so a missing state reads as unknown and one old body never fails
// the decode of the whole poll.
function summary(row: Record<string, SQLOutputValue>): Rig | null {
  if (row.lastReport === null) {
    return null;
  }
  const version = text(row.version, "");
  if (!row.full) {
    return { version, failed: text(row.failed, "") };
  }
  return {
    version,
    profile: text(row.profile, ""),
    os: text(row.os, "unknown"),
    head: text(row.head, ""),
    sync: text(row.sync, "unknown"),
    syncAt: row.syncAt === null ? null : String(row.syncAt),
    apply: text(row.apply, "unknown"),
    timer: text(row.timer, "unknown"),
    upgrade: text(row.upgrade, "unknown"),
    verdict: verdicts.find((verdict) => verdict === row.verdict) ?? "attention",
  };
}

/** A worker's heartbeat with its inventory and its newest accepted report, for checks that need the whole report. */
export type StoredHost = { id: string; observed: number | null; info: Heartbeat | null; report: Report | null };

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

  function revoke(kind: string, id: string, token?: string) {
    const hash = token === undefined ? null : digest(token);
    const { changes } = sql("DELETE FROM clients WHERE kind=? AND id=? AND hash=coalesce(?,hash)").run(kind, id, hash);
    if (hash && !changes) {
      throw new Conflict({ message: `The token of ${id} was already revoked` });
    }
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
        `INSERT INTO inventories (id, inventory, digest, error, agents) VALUES(?,?,?,?,?) ON CONFLICT(id) DO UPDATE SET
        inventory=CASE WHEN ?6 THEN NULL ELSE coalesce(excluded.inventory, inventory) END,
        digest=excluded.digest, error=excluded.error,
        agents=CASE WHEN ?6 THEN NULL ELSE coalesce(excluded.agents, agents) END`,
      ).run(
        id,
        inventory ? JSON.stringify(inventory) : null,
        held,
        error,
        inventory ? JSON.stringify(inventory.map((entry) => entry.agent)) : null,
        Number(refusal !== undefined),
      );
    }
    sql("UPDATE machines SET seen=?, info=?, observed=CASE WHEN ? THEN ? ELSE observed END WHERE id=?").run(
      now,
      JSON.stringify(info),
      Number(confirmed),
      now,
      id,
    );
    const cancel = queue.renew(id, info.active);
    // Sums and counts, so the average of a minute stays exact when some samples are null.
    const { read, write, cpu, ram } = info.sample;
    const at = now - (now % minute);
    sql(
      `INSERT INTO minute_readings VALUES(?,?,1,?,?,?,?,?) ON CONFLICT DO UPDATE SET n=n+1,
      read=coalesce(read,0)+coalesce(excluded.read,0), readN=readN+excluded.readN,
      write=coalesce(write,0)+coalesce(excluded.write,0), writeN=writeN+excluded.writeN, busy=busy+excluded.busy`,
    ).run(
      at,
      id,
      read,
      Number(read !== null),
      write,
      Number(write !== null),
      Math.min(1, info.active.length / info.slots),
    );
    sql(
      `INSERT INTO minute_usage VALUES(?,?,?,?,?,1) ON CONFLICT DO UPDATE SET
      cpu=cpu+excluded.cpu, cpuN=cpuN+excluded.cpuN, ram=ram+excluded.ram, ramN=ramN+1`,
    ).run(at, id, cpu ?? 0, Number(cpu !== null), ram);
    sql("DELETE FROM minute_readings WHERE minute<?").run(now - 61 * minute);
    sql("DELETE FROM minute_usage WHERE minute<?").run(now - 61 * minute);
    return {
      reserved: !!(old?.reserved || heldBack(info)),
      cancel,
      queued: queue.waiting(id, info.offers),
      ...(inventoryDigest !== undefined && held !== null && { inventoryDigest: String(held) }),
    };
  }

  // Rows come back as arrays and are averaged here, because building 60 row objects per machine was the slowest
  // part of the poll. A minute with no row between a machine's first and last is null in each column.
  function minuteReadings(since: number) {
    const statement = sql(
      `SELECT id, minute, read, readN, write, writeN, busy, n, cpu, cpuN, ram, ramN
      FROM minute_readings LEFT JOIN minute_usage USING (minute, id) WHERE minute>=? ORDER BY minute`,
    );
    statement.setReturnArrays(true);
    const byId = new Map<string, Host["readings"]>();
    for (const row of statement.all(since)) {
      const [id, at, read, readN, write, writeN, busy, n, cpu, cpuN, ram, ramN] = Object.values(row);
      const key = String(id);
      const columns = byId.get(key) ?? { from: Number(at), read: [], write: [], busy: [], cpu: [], ram: [] };
      while (columns.busy.length < (Number(at) - columns.from) / minute) {
        columns.read.push(null);
        columns.write.push(null);
        columns.busy.push(null);
        columns.cpu.push(null);
        columns.ram.push(null);
      }
      columns.read.push(average(read, readN));
      columns.write.push(average(write, writeN));
      columns.busy.push(rounded(Number(busy) / Number(n), 2));
      columns.cpu.push(average(cpu, cpuN));
      columns.ram.push(average(ram, ramN));
      byId.set(key, columns);
    }
    return byId;
  }

  function hosts(): Array<StoredHost> {
    return sql(
      `SELECT m.id, info, i.inventory, i.error, observed, r.body AS report
      FROM machines m LEFT JOIN inventories i USING (id) ${newestReport} WHERE ${workers}`,
    )
      .all()
      .map((row) => {
        const info: Heartbeat | null = row.info ? JSON.parse(String(row.info)) : null;
        const held = Option.getOrUndefined(storedInventory(row.inventory));
        return {
          id: String(row.id),
          observed: nullable(row.observed),
          info: info && {
            ...info,
            ...(held && { inventory: held }),
            ...(row.error !== null && { inventoryError: String(row.error) }),
          },
          report: Option.getOrNull(storedReport(row.report)),
        };
      });
  }

  // One statement per poll. SQLite reads the summary, the findings and the skill folders out of the newest report,
  // so no report or inventory body reaches JavaScript.
  function fleet(at: number): Array<Host> {
    // The 60 minutes the dashboard draws, the current one included.
    const since = at - (at % minute) - 59 * minute;
    const readings = minuteReadings(since);
    const approvals = queue.approvals();
    return sql(
      `SELECT m.id, reserved, seen, info, i.error AS inventoryError, i.agents AS found, observed, interval, badge,
      rejection, r.event AS lastReport, r.body -> '$.health' IS NOT NULL AS full, r.body ->> '$.error' AS failed,
      r.body ->> '$.machine.aqt_rig_version' AS version, r.body ->> '$.machine.profile' AS profile,
      r.body ->> '$.machine.os' AS os, r.body ->> '$.apply.head' AS head, r.body ->> '$.sync.state' AS sync,
      r.body ->> '$.sync.last_attempt_at' AS syncAt, r.body ->> '$.apply.state' AS apply,
      r.body ->> '$.timer.state' AS timer, r.body ->> '$.upgrade.state' AS upgrade,
      r.body ->> '$.health.verdict' AS verdict,
      (SELECT json_group_array(json_object(
          'severity', CASE value ->> 'severity' WHEN 'failing' THEN 'failing' ELSE 'attention' END,
          'code', coalesce(value ->> 'code', ''), 'message', coalesce(value ->> 'message', '')))
        FROM json_each(r.body, '$.health.findings') WHERE type='object') AS reported,
      (SELECT json_group_array(value ->> 'name') FROM json_each(r.body, '$.skills.agents')
        WHERE type='object' AND value ->> 'name' IS NOT NULL) AS folders
      FROM machines m LEFT JOIN inventories i USING (id) ${newestReport} WHERE ${workers}`,
    )
      .all()
      .map((row) => {
        const id = String(row.id);
        const badge = Option.getOrUndefined(storedBadge(row.badge));
        const rejection = Option.getOrUndefined(storedRejection(row.rejection));
        const approved = approvals.get(id) ?? new Set<string>();
        const stored: Host["info"] = row.info ? JSON.parse(String(row.info)) : null;
        const awaiting = stored?.offers.filter((o) => !approved.has(o.project)) ?? [];
        const facts = {
          id,
          seen: nullable(row.seen),
          interval: Number(row.interval),
          info: stored && {
            ...stored,
            offers: stored.offers.filter((o) => approved.has(o.project)),
            ...(row.inventoryError !== null && { inventoryError: String(row.inventoryError) }),
          },
          rig: summary(row),
          lastReport: Option.getOrNull(storedEvent(row.lastReport)),
          ...(rejection && { reportRejection: rejection }),
        };
        const reported = Option.getOrElse(storedFindings(row.reported), () => []);
        return {
          ...facts,
          reserved: !!row.reserved,
          observed: nullable(row.observed),
          agents: agentLabels(names(row.found), names(row.folders)),
          findings: issues({ ...facts, reported }, at, reportSchema),
          readings: readings.get(id) ?? { from: since, read: [], write: [], busy: [], cpu: [], ram: [] },
          ...(badge && { badge }),
          ...(approved.size > 0 && { approved: [...approved] }),
          ...(awaiting.length > 0 && { awaiting }),
        };
      });
  }

  function host(id: string): HostDetail {
    if (!sql("SELECT 1 FROM clients WHERE kind='worker' AND id=?").get(id)) {
      throw new NotFound({ message: "Unknown worker" });
    }
    const newest = sql("SELECT body FROM reports WHERE id=? ORDER BY seq DESC LIMIT 1").get(id);
    return {
      id,
      report: Option.getOrNull(storedReport(newest?.body)),
      history: sql("SELECT event FROM reports WHERE id=? ORDER BY seq DESC LIMIT 96")
        .all(id)
        .flatMap((row) => Option.toArray(storedEvent(row.event))),
    };
  }

  function agents(): AgentHosts {
    return {
      hosts: sql(
        `SELECT m.id, i.inventory, r.body -> '$.skills.agents' AS skills
        FROM machines m LEFT JOIN inventories i USING (id) ${newestReport} WHERE ${workers}`,
      )
        .all()
        .map((row) => ({
          id: String(row.id),
          inventory: Option.getOrNull(storedInventory(row.inventory)),
          skills: Option.getOrNull(storedSkills(row.skills)),
        })),
    };
  }

  function snapshot() {
    queue.expire();
    const at = clock();
    return {
      at,
      hosts: fleet(at),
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

  function getJobTrace(id: string) {
    const row = sql("SELECT conversationId FROM jobs LEFT JOIN job_traces ON job=id WHERE id=?").get(id);
    if (!row) {
      throw new NotFound({ message: "Unknown job" });
    }
    return row.conversationId === null ? null : String(row.conversationId);
  }

  function setJobTrace(id: string, conversationId: string | null) {
    if (getJobTrace(id) === conversationId) {
      return;
    }
    if (conversationId === null) {
      sql("DELETE FROM job_traces WHERE job=?").run(id);
    } else {
      sql("INSERT OR REPLACE INTO job_traces(job, conversationId) VALUES(?,?)").run(id, conversationId);
    }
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
    host,
    agents,
    submit: (input: Submission) => transaction(() => queue.submit(input)),
    runners: queue.runners,
    claim: queue.claim,
    getJob: queue.getJob,
    cancel: queue.cancel,
    output,
    finish: queue.finish,
    jobs,
    getJobTrace,
    setJobTrace,
    snapshot,
    sweep: queue.sweep,
  };
}

export type Store = ReturnType<typeof openStore>;
