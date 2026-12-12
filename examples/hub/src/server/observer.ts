import { createHash, timingSafeEqual } from "node:crypto";
import { readFileSync } from "node:fs";
import type { DatabaseSync } from "node:sqlite";
import { Schema } from "effect";
import { minute, uuid, type Call, type Traffic } from "../contract/index.ts";
import { count, strict } from "../contract/core.ts";
import { traffic } from "../domain/traffic.ts";

const digest = Schema.String.check(Schema.isPattern(/^[0-9a-f]{64}$/));
const label = Schema.String.check(Schema.isPattern(/^[a-zA-Z0-9][a-zA-Z0-9._/+():-]{0,159}$/));
const observation = strict(
  Schema.Struct({
    id: digest,
    session: Schema.optional(digest),
    provider: label,
    model: label,
    alias: Schema.optional(label),
    ms: count,
    first: Schema.optional(count.check(Schema.isGreaterThan(0))),
    failed: Schema.Boolean,
    code: Schema.optional(Schema.Int.check(Schema.isBetween({ minimum: 400, maximum: 599 }))),
    input: count,
    output: count,
    cached: count,
  }),
);
export const batch = strict(
  Schema.Struct({ records: Schema.Array(observation).check(Schema.isMaxLength(64)), dropped: count }),
);
type Observation = typeof observation.Type;

const shown = 20_000;
const isUuid = Schema.is(uuid);
export function sessionKey(provider: string, key?: string) {
  if ((provider === "codex" || provider === "claude") && key && isUuid(key)) {
    return createHash("sha256").update(`${provider}:${key.toLowerCase()}`).digest("hex");
  }
}

export function observer(db: DatabaseSync, tokenFile: string, clock = Date.now) {
  const token = Buffer.from(readFileSync(tokenFile, "utf8").trim());
  if (!token.length) {
    throw new Error("The router observer token file is empty");
  }
  db.exec(`CREATE TABLE IF NOT EXISTS observations (
    id TEXT PRIMARY KEY, received INTEGER NOT NULL, payload TEXT NOT NULL
  );
  CREATE INDEX IF NOT EXISTS observations_time ON observations(received);`);
  const recent = db.prepare(
    `SELECT received, payload FROM observations WHERE received>=? ORDER BY received DESC, rowid DESC LIMIT ${shown + 1}`,
  );
  const insert = db.prepare("INSERT OR IGNORE INTO observations VALUES(?,?,?)");
  const trim = db.prepare("DELETE FROM observations WHERE received<?");
  let seen: number | null = null;
  let dropped = 0;
  let links = new Map<string, string>();
  // The public calls of one window, newest first, and their traffic. A batch adds the rows it inserted, so a snapshot reads the table once a minute.
  let held: { from: number; newest: number; limited: boolean; calls: Array<Call>; traffic?: Traffic } | undefined;
  const project = (at: number, { session, ...call }: Omit<Observation, "id">): Call => ({
    ...call,
    at,
    sessionId: session ? links.get(session) : undefined,
  });

  function accept(value: typeof batch.Type) {
    const now = clock();
    const added: Array<Call> = [];
    if (value.records.length) {
      db.exec("BEGIN");
      try {
        for (const { id, ...record } of value.records) {
          if (insert.run(id, now, JSON.stringify(record)).changes) {
            added.unshift(project(now, record));
          }
        }
        db.exec("COMMIT");
      } catch (error) {
        db.exec("ROLLBACK");
        throw error;
      }
    }
    if (added.length && held && now >= held.newest) {
      held.calls.unshift(...added);
      held.limited ||= held.calls.length > shown;
      held.calls.length = Math.min(held.calls.length, shown);
      held.newest = now;
      held.traffic = undefined;
    } else if (added.length) {
      // The clock went back, so the new rows do not sort first.
      held = undefined;
    }
    seen = now;
    dropped = value.dropped;
  }

  function expire() {
    const before = clock() - 60 * minute;
    trim.run(before);
    if (held && before > held.from) {
      held = undefined;
    }
  }
  expire();
  function snapshot(): Traffic {
    const now = clock();
    const from = now - (now % minute) - 59 * minute;
    if (held?.from !== from) {
      const rows = recent.all(from);
      held = {
        from,
        newest: rows.length ? Number(rows[0].received) : from,
        limited: rows.length > shown,
        // Rows hold only records that passed the batch schema, and a window has thousands of them, so they are not decoded again.
        calls: rows.slice(0, shown).map((row) => project(Number(row.received), JSON.parse(String(row.payload)))),
      };
    }
    held.traffic ??= traffic(held.calls, seen, dropped, held.limited);
    return { ...held.traffic, seen, dropped };
  }

  return {
    authorized(bearer?: string) {
      const input = Buffer.from(bearer ?? "");
      return input.length === token.length && timingSafeEqual(token, input);
    },
    link(sessions: Map<string, string>) {
      if (sessions.size !== links.size || [...sessions].some(([digest, id]) => links.get(digest) !== id)) {
        links = sessions;
        held = undefined;
      }
    },
    accept,
    expire,
    snapshot,
  };
}
export type Observer = ReturnType<typeof observer>;
