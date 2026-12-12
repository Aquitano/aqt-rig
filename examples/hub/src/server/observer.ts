import { createHash, timingSafeEqual } from "node:crypto";
import { readFileSync } from "node:fs";
import type { DatabaseSync } from "node:sqlite";
import { Schema } from "effect";
import { minute, uuid, type Traffic } from "../contract/index.ts";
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
export type Observation = typeof observation.Type;

const isUuid = Schema.is(uuid);
export function sessionKey(provider: string, key?: string) {
  if ((provider === "codex" || provider === "claude") && key && isUuid(key))
    return createHash("sha256").update(`${provider}:${key.toLowerCase()}`).digest("hex");
}

export function observer(db: DatabaseSync, tokenFile: string, clock = Date.now) {
  const token = Buffer.from(readFileSync(tokenFile, "utf8").trim());
  if (!token.length) throw new Error("The router observer token file is empty");
  db.exec(`CREATE TABLE IF NOT EXISTS observations (
    id TEXT PRIMARY KEY, received INTEGER NOT NULL, payload TEXT NOT NULL
  );
  CREATE INDEX IF NOT EXISTS observations_time ON observations(received);`);
  const recent = db.prepare(
    "SELECT received, payload FROM observations WHERE received>=? ORDER BY received DESC, rowid DESC LIMIT 20001",
  );
  const insert = db.prepare("INSERT OR IGNORE INTO observations VALUES(?,?,?)");
  const trim = db.prepare("DELETE FROM observations WHERE received<?");
  let seen: number | null = null;
  let dropped = 0;
  let links = new Map<string, string>();
  let cache: { from: number; data: Traffic } | undefined;

  function accept(value: typeof batch.Type) {
    const now = clock();
    if (value.records.length) {
      db.exec("BEGIN");
      try {
        for (const { id, ...record } of value.records) insert.run(id, now, JSON.stringify(record));
        db.exec("COMMIT");
      } catch (error) {
        db.exec("ROLLBACK");
        throw error;
      }
    }
    seen = now;
    dropped = value.dropped;
    cache = undefined;
  }

  function expire() {
    trim.run(clock() - 60 * minute);
  }
  expire();
  function snapshot() {
    const now = clock();
    const from = now - (now % minute) - 59 * minute;
    if (cache?.from === from) return cache.data;
    const rows = recent.all(from);
    // Rows hold only records that passed the batch schema, and this runs over up to 20000 of them, so they are not decoded again.
    const calls = rows.slice(0, 20000).map(({ received, payload }) => {
      const { session, ...record }: Omit<Observation, "id"> = JSON.parse(String(payload));
      return { ...record, at: Number(received), sessionId: session ? links.get(session) : undefined };
    });
    const data = traffic(calls, seen, dropped, rows.length > 20000);
    cache = { from, data };
    return data;
  }

  return {
    authorized(bearer?: string) {
      const input = Buffer.from(bearer ?? "");
      return input.length === token.length && timingSafeEqual(token, input);
    },
    link(sessions: Map<string, string>) {
      links = sessions;
      cache = undefined;
    },
    accept,
    expire,
    snapshot,
  };
}
export type Observer = ReturnType<typeof observer>;
