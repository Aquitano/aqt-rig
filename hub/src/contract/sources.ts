import { Schema } from "effect";
import { count, list, record, uuid } from "./core.ts";
import { traffic } from "./traffic.ts";

const model = record({ id: Schema.String, owned_by: Schema.optional(Schema.String) });
export const modelList = record({ data: list(model) });

const usage = {
  requests: Schema.Finite,
  inputTokens: Schema.Finite,
  outputTokens: Schema.Finite,
  cacheReadTokens: Schema.Finite,
  cacheWriteTokens: Schema.Finite,
  costUsd: Schema.Finite,
};
const statsFields = {
  generatedAt: Schema.String,
  overall: record({
    ...usage,
    reasoningTokens: Schema.Finite,
    unpricedRequests: Schema.Finite,
    conversations: Schema.Finite,
  }),
  byModel: list(record({ ...usage, modelId: Schema.String, route: Schema.NullOr(Schema.String) })),
  byMachine: list(
    record({
      id: Schema.String,
      name: Schema.String,
      agentVersion: Schema.optional(Schema.NullOr(Schema.String)),
      os: Schema.optional(Schema.String),
      arch: Schema.optional(Schema.String),
      costUsd: Schema.Finite,
      conversations: Schema.Finite,
      lastSeenAt: Schema.NullOr(Schema.String),
    }),
  ),
  byProject: Schema.optional(
    list(
      record({
        projectKey: Schema.String,
        requests: Schema.Finite,
        conversations: Schema.Finite,
        costUsd: Schema.Finite,
      }),
    ),
  ),
  subscriptions: Schema.optional(
    list(
      record({
        provider: Schema.String,
        plans: list(Schema.String),
        planCosts: list(
          record({ currency: Schema.String.check(Schema.isPattern(/^[A-Z]{3}$/)), amount: Schema.Finite }),
        ),
        apiUsd: Schema.Finite,
      }),
    ),
  ),
};
export const stats = record(statsFields);
const dailyFields = { daily: list(record({ ...usage, date: Schema.String })) };
export const daily = record(dailyFields);

const turnstash = record({
  ...statsFields,
  ...dailyFields,
  dailyError: Schema.optional(Schema.String),
  timeZone: Schema.optional(Schema.String),
});
export type Turnstash = typeof turnstash.Type;

const cursor = Schema.String.check(Schema.isPattern(/^(request|tool):/), Schema.isMaxLength(2048));
const version = Schema.String.check(Schema.isPattern(/^[0-9a-f]{32}$/));
export const timelineQuery = record({
  id: uuid,
  cursor: Schema.optional(cursor),
  expectedVersion: Schema.optional(version),
}).check(
  Schema.makeFilter(
    (query) => !!query.cursor === !!query.expectedVersion || "A cursor needs the version it was issued for",
  ),
);
export const timeline = record({
  version,
  nextCursor: Schema.NullOr(cursor),
  totalEvents: count,
  items: list(
    record({
      kind: Schema.Literals(["tool", "request"]),
      timestamp: Schema.NullOr(Schema.String),
      modelId: Schema.NullOr(Schema.String),
      previousModelId: Schema.NullOr(Schema.String),
      toolName: Schema.NullOr(Schema.String),
      toolStatus: Schema.NullOr(Schema.Literals(["ok", "error", "unknown"])),
      costUsd: Schema.NullOr(Schema.Finite),
      cumulativeCostUsd: Schema.Finite,
    }),
  ).check(Schema.isMaxLength(50)),
});
export type Timeline = typeof timeline.Type;

const session = {
  id: Schema.String,
  provider: Schema.String,
  projectKey: Schema.NullOr(Schema.String),
  gitBranch: Schema.optional(Schema.NullOr(Schema.String)),
  startedAt: Schema.String,
  endedAt: Schema.String,
  messageCount: Schema.Finite,
  requestCount: Schema.Finite,
  machineIds: list(Schema.String),
  costUsd: Schema.Finite,
};
export const sessions = record({
  items: list(record({ ...session, conversationKey: Schema.optional(Schema.String) })),
});
const sessionList = record({ sessions: list(record(session)), url: Schema.String });
export type SessionList = typeof sessionList.Type;

const routerCatalog = record({
  models: list(model),
  auth: Schema.Boolean,
  panel: Schema.optional(Schema.String),
  timings: list(record({ at: Schema.Finite, mean: Schema.Finite, peak: Schema.Finite, checks: Schema.Finite })),
});
export type RouterCatalog = typeof routerCatalog.Type;

const feedFields = <S extends Schema.Constraint>(data: S) => ({
  at: Schema.Finite,
  data: Schema.optional(data),
  error: Schema.optional(Schema.String),
});
export const sources = record({
  router: Schema.NullOr(record({ ...feedFields(routerCatalog), clientUrl: Schema.optional(Schema.String) })),
  traffic: Schema.optional(traffic),
  turnstash: Schema.NullOr(record(feedFields(turnstash))),
  traces: Schema.NullOr(record(feedFields(sessionList))),
});
export type Sources = typeof sources.Type;
