import { Clock, Duration, Effect, Schema } from "effect";
import {
  daily,
  minute,
  modelList,
  sessions,
  stats,
  timeline,
  timelineQuery,
  type RouterCatalog,
  type SessionList,
  type Sources,
  type Timeline,
  type Turnstash,
} from "../contract/index.ts";
import { strict } from "../contract/core.ts";
import { observer, sessionKey } from "./observer.ts";
import { provider, ProviderRejected, runtime, type Provider, type ProviderError } from "./provider.ts";
import type { Store } from "./store.ts";

export { timelineQuery };
export type { RouterCatalog, SessionList, Sources, Timeline, Turnstash };

const local = ["localhost", "127.0.0.1", "[::1]", "host.docker.internal"];
const endpoint = Schema.String.check(
  Schema.makeFilter((value) => {
    if (!URL.canParse(value)) return "Use a URL";
    const u = new URL(value);
    const plain = !u.username && !u.password && !u.search && !u.hash;
    const safe = u.protocol === "https:" || (u.protocol === "http:" && local.includes(u.hostname));
    return (plain && safe) || "Use HTTPS outside localhost";
  }),
);
const file = Schema.String.check(Schema.isMinLength(1));
const timeZone = Schema.String.check(
  Schema.isPattern(/^[A-Za-z][A-Za-z0-9_+/-]*$/),
  Schema.makeFilter((value) => {
    try {
      new Intl.DateTimeFormat("en", { timeZone: value });
      return true;
    } catch {
      return "Use an IANA time zone";
    }
  }),
);
export const settings = strict(
  Schema.Struct({
    github: Schema.optional(
      Schema.Struct({
        repo: Schema.String.check(Schema.isPattern(/^[\w.-]+\/[\w.-]+$/)),
        branch: file.pipe(Schema.withDecodingDefault(Effect.succeed("main"))),
        tokenFile: file,
      }),
    ),
    router: Schema.optional(
      Schema.Struct({
        url: endpoint,
        keyFile: Schema.optional(Schema.String),
        panel: Schema.optional(endpoint),
        observerTokenFile: Schema.optional(file),
      }),
    ),
    turnstash: Schema.optional(
      Schema.Struct({ url: endpoint, tokenFile: file, timeZone: Schema.optional(timeZone) }),
    ),
  }),
);
export type Settings = typeof settings.Type;

class TimingsUnavailable extends Schema.TaggedError<TimingsUnavailable>()("Sources.TimingsUnavailable", {
  message: Schema.String,
}) {}
export class SessionUnavailable extends Schema.TaggedError<SessionUnavailable>()("Sources.SessionUnavailable", {
  message: Schema.String,
}) {}

// A Turnstash without event timelines answers the route with 404 or 405, the same as for a deleted session.
export type TimelineFailure = "unlisted" | "missing" | "conflict" | "unavailable";
export function timelineFailure(error: unknown): TimelineFailure {
  if (error instanceof SessionUnavailable) return "unlisted";
  if (!(error instanceof ProviderRejected)) return "unavailable";
  if (error.status === 404 || error.status === 405) return "missing";
  return error.status === 409 ? "conflict" : "unavailable";
}

const unreachable = "Could not reach service. Check the URL and token file.";
function describe(error: ProviderError | TimingsUnavailable) {
  switch (error._tag) {
    case "Provider.Rejected":
    case "Sources.TimingsUnavailable":
      return error.message;
    case "Provider.Malformed":
      return "Unexpected response format";
    case "Provider.Unreachable":
    case "Provider.CredentialUnavailable":
      return unreachable;
  }
}

// One provider's failure becomes that feed's error. A defect is logged and reported the same way, so the other feeds still refresh.
type Outcome<A> = { data?: A; error?: string };
const feed = <A, R>(load: Effect.Effect<A, ProviderError | TimingsUnavailable, R>) =>
  load.pipe(
    Effect.match({
      onSuccess: (data): Outcome<A> => ({ data }),
      onFailure: (error): Outcome<A> => ({ error: describe(error) }),
    }),
    Effect.catchDefect((defect) =>
      Effect.sync((): Outcome<A> => {
        console.error(defect instanceof Error ? defect.message : "Unknown feed error");
        return { error: unreachable };
      }),
    ),
    Effect.flatMap((outcome) => Effect.map(Clock.currentTimeMillis, (at) => ({ at, ...outcome }))),
  );

export function sources(store: Store, config: Settings) {
  const { db } = store;
  const { router, turnstash } = config;
  const measurements = router?.observerTokenFile ? observer(db, router.observerTokenFile) : undefined;
  db.exec("CREATE TABLE IF NOT EXISTS timings (at INTEGER PRIMARY KEY, elapsed REAL, peak REAL, checks INTEGER)");
  const record = db.prepare(
    `INSERT INTO timings VALUES(?,?,?,1) ON CONFLICT(at) DO UPDATE SET
    elapsed=elapsed+excluded.elapsed, peak=max(peak,excluded.peak), checks=checks+1`,
  );
  const trim = db.prepare("DELETE FROM timings WHERE at<=?");
  const history = db.prepare("SELECT at, round(elapsed/checks) mean, peak, checks FROM timings ORDER BY at");
  const feeds: Sources = { router: null, turnstash: null, traces: null };

  // The catalog request doubles as the latency probe, so it is not retried.
  const gateway =
    router &&
    provider({
      base: router.url.replace(/\/+$/, "").replace(/\/v1$/, ""),
      tokenFile: router.keyFile,
      timeout: "8 seconds",
    });
  const archive =
    turnstash &&
    provider({ base: turnstash.url, tokenFile: turnstash.tokenFile, timeout: "8 seconds", retryReads: true });

  const time = (at: number, elapsed: number) =>
    Effect.try({
      try: () => {
        record.run(at, elapsed, elapsed);
        trim.run(at - 60 * minute);
        return history.all().map((row) => ({
          at: Number(row.at),
          mean: Number(row.mean),
          peak: Number(row.peak),
          checks: Number(row.checks),
        }));
      },
      catch: () => new TimingsUnavailable({ message: "Could not record the catalog check. Check the hub database." }),
    });

  const catalog = Effect.fn("Sources.catalog")(function* (
    gateway: Provider,
    { keyFile, panel }: NonNullable<Settings["router"]>,
  ) {
    const [elapsed, result] = yield* Effect.timed(gateway.get("/v1/models", modelList));
    const now = yield* Clock.currentTimeMillis;
    const timings = yield* time(Math.floor(now / minute) * minute, Math.round(Duration.toMillis(elapsed)));
    return { models: result.data, auth: !!keyFile, panel, timings } satisfies RouterCatalog;
  });

  const usage = Effect.fn("Sources.usage")(function* (
    archive: Provider,
    { timeZone = "UTC" }: NonNullable<Settings["turnstash"]>,
  ) {
    const now = yield* Clock.currentTimeMillis;
    const since = (days: number) => ({ from: new Date(now - days * 86400_000).toISOString(), timeZone });
    const [summary, trend] = yield* Effect.all(
      [
        archive.get("/api/stats", stats, since(1)),
        archive.get("/api/stats/daily", daily, since(14)).pipe(
          Effect.match({
            onSuccess: (data): Pick<Turnstash, "daily" | "dailyError"> => data,
            onFailure: (error) => ({ daily: [], dailyError: describe(error) }),
          }),
        ),
      ],
      { concurrency: "unbounded" },
    );
    return { ...summary, timeZone, ...trend } satisfies Turnstash;
  });

  const traces = Effect.fn("Sources.traces")(function* (archive: Provider, url: string) {
    const { items } = yield* archive.get("/api/conversations", sessions, { limit: "50" });
    const links = new Map<string, string>();
    const summaries = items.map(({ conversationKey, ...summary }) => {
      const digest = sessionKey(summary.provider, conversationKey);
      if (digest) links.set(digest, summary.id);
      return summary;
    });
    measurements?.link(links);
    return { sessions: summaries, url } satisfies SessionList;
  });

  const refreshRouter =
    gateway && router
      ? feed(catalog(gateway, router)).pipe(
          Effect.map((result) => {
            feeds.router = result;
          }),
        )
      : Effect.void;
  const refreshAll = Effect.all(
    [
      refreshRouter,
      archive && turnstash
        ? feed(usage(archive, turnstash)).pipe(
            Effect.map((result) => {
              feeds.turnstash = result;
            }),
          )
        : Effect.void,
      archive && turnstash
        ? feed(traces(archive, turnstash.url)).pipe(
            Effect.map((result) => {
              if (!result.data) measurements?.link(new Map());
              feeds.traces = result;
            }),
          )
        : Effect.void,
    ],
    { concurrency: "unbounded", discard: true },
  );

  const page = Effect.fn("Sources.timeline")(function* (
    archive: Provider,
    query: typeof timelineQuery.Type,
  ) {
    if (!feeds.traces?.data?.sessions.some((s) => s.id === query.id))
      return yield* new SessionUnavailable({ message: "Session unavailable" });
    const position =
      query.cursor && query.expectedVersion
        ? { cursor: query.cursor, expectedVersion: query.expectedVersion }
        : undefined;
    return yield* archive.get(`/api/conversations/${query.id}/timeline`, timeline, { limit: "50", ...position });
  });

  return {
    feeds,
    refresh() {
      measurements?.expire();
      return runtime.runPromise(refreshAll);
    },
    refreshCatalog: () => runtime.runPromise(refreshRouter),
    measurements,
    // An aborted signal cancels the request to Turnstash.
    loadTimeline: archive
      ? (query: typeof timelineQuery.Type, options?: { signal?: AbortSignal }): Promise<Timeline> =>
          runtime.runPromise(page(archive, query), options)
      : undefined,
  };
}
