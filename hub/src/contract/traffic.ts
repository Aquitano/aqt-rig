import { Schema } from "effect";
import { count, list, record } from "./core.ts";

export const call = record({
  provider: Schema.String,
  model: Schema.String,
  alias: Schema.optional(Schema.String),
  ms: count,
  first: Schema.optional(count),
  failed: Schema.Boolean,
  code: Schema.optional(Schema.Int),
  input: count,
  output: count,
  cached: count,
  at: Schema.Finite,
  sessionId: Schema.optional(Schema.String),
});
export type Call = typeof call.Type;

const summary = {
  count,
  failed: count,
  p50: Schema.NullOr(Schema.Finite),
  p95: Schema.NullOr(Schema.Finite),
  first: Schema.NullOr(Schema.Finite),
  streams: count,
  input: count,
  output: count,
  cached: count,
};
const groups = list(record({ name: Schema.String, ...summary }));

export const traffic = record({
  seen: Schema.NullOr(Schema.Finite),
  dropped: count,
  limited: Schema.Boolean,
  ...summary,
  timings: groups,
  providers: groups,
  models: groups,
  sessions: groups,
  recent: list(call),
  failures: list(call),
});
export type Traffic = typeof traffic.Type;
