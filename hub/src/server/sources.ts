import { Clock, Duration, Effect, Latch, Predicate, Schema } from "effect";
import {
  daily,
  minute,
  modelList,
  sessions,
  stats,
  timeline,
  type timelineQuery,
  type RouterCatalog,
  type SessionList,
  type Sources,
  type Turnstash,
} from "../contract/index.ts";
import { strict } from "../contract/core.ts";
import { Conflict, NotFound, Upstream } from "./errors.ts";
import { observer, sessionKey } from "./observer.ts";
import { provider, type Provider, type ProviderError } from "./provider.ts";
import type { Store } from "./store.ts";

const local = ["localhost", "127.0.0.1", "[::1]", "host.docker.internal"];
const endpoint = Schema.String.check(
  Schema.makeFilter((value) => {
    if (!URL.canParse(value)) {
      return "Use a URL";
    }
    const u = new URL(value);
    const plain = !u.username && !u.password && !u.search && !u.hash;
    const safe = u.protocol === "https:" || (u.protocol === "http:" && local.includes(u.hostname));
    return (plain && safe) || "Use HTTPS outside localhost";
  }),
);
// Only this address is for clients. The hub's own catalog URL can be private to Docker.
const clientUrl = Schema.String.check(
  Schema.makeFilter((value) => {
    const url = URL.parse(value);
    // URL drops empty user info, queries and fragments. The dashboard copies the original string.
    if (!url || !url.pathname.endsWith("/v1") || !/^https?:\/\/[^/@]+\//i.test(value) || /[\s\\?#]/.test(value)) {
      return "Use a base URL ending in /v1 without credentials, a query or a fragment";
    }
    return (
      (url.protocol === "https:" && !/\.docker\.internal\.?$/.test(url.hostname)) ||
      /^http:\/\/(?:localhost|127\.0\.0\.1):\d+\/v1$/i.test(value) ||
      "Use HTTPS or a local client address like http://127.0.0.1:8317/v1"
    );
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
        clientUrl: Schema.optional(clientUrl),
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

// A Turnstash without event timelines answers the route with 404 or 405, the same as for a deleted session.
function timelineFailure(error: ProviderError) {
  const status = error._tag === "Provider.Rejected" ? error.status : undefined;
  if (status === 404 || status === 405) {
    return new NotFound({
      message:
        "Turnstash did not return a timeline for this session. The session may be gone, or this Turnstash version may lack event timelines. The session summary and the Turnstash link are still here.",
    });
  }
  return status === 409
    ? new Conflict({ message: "The timeline changed. Reload the session." })
    : new Upstream({ message: "Timeline unavailable. Refresh the session or open it in Turnstash." });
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
type Outcome<A> = { at: number; data?: A; error?: string };
const feed = <A>(load: Effect.Effect<A, ProviderError | TimingsUnavailable>, keep: (outcome: Outcome<A>) => void) =>
  load.pipe(
    Effect.match({
      onSuccess: (data): Omit<Outcome<A>, "at"> => ({ data }),
      onFailure: (error) => ({ error: describe(error) }),
    }),
    Effect.catchDefect((defect) =>
      Effect.as(Effect.logError(Predicate.isError(defect) ? defect.message : "Unknown feed error"), {
        error: unreachable,
      }),
    ),
    Effect.flatMap((outcome) => Effect.map(Clock.currentTimeMillis, (at) => keep({ at, ...outcome }))),
  );

// Turnstash's collectors sync this often by default, so asking sooner seldom finds anything new.
const collectorInterval = 15 * minute;

export function sources(store: Store, { router, turnstash }: Settings) {
  const { db } = store;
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
    const since = (days: number) => ({ from: new Date(now - days * 86_400_000).toISOString(), timeZone });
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
      if (digest) {
        links.set(digest, summary.id);
      }
      return summary;
    });
    measurements?.link(links);
    return { sessions: summaries, url } satisfies SessionList;
  });

  const refreshCatalog =
    gateway && router
      ? feed(catalog(gateway, router), (outcome) => {
          feeds.router = { ...outcome, clientUrl: router.clientUrl };
        })
      : Effect.void;
  // Runs with or without a reader, because the latency history and the hour limit on stored calls need it.
  const refreshRouter = Effect.suspend(() => {
    measurements?.expire();
    return refreshCatalog;
  });
  const loadArchive = Effect.all(
    archive && turnstash
      ? [
          feed(usage(archive, turnstash), (outcome) => {
            feeds.turnstash = outcome;
          }),
          feed(traces(archive, turnstash.url), (outcome) => {
            if (!outcome.data) {
              measurements?.link(new Map());
            }
            feeds.traces = outcome;
          }),
        ]
      : [],
    { concurrency: "unbounded", discard: true },
  );
  const asked = Latch.makeUnsafe();

  return {
    feeds,
    measurements,
    read: () => asked.openUnsafe(),
    refresh: Effect.all([refreshRouter, loadArchive], { concurrency: "unbounded", discard: true }),
    refreshRouter,
    refreshArchive: Effect.suspend(() =>
      feeds.turnstash?.error || feeds.traces?.error
        ? Effect.void
        : asked.close.pipe(Effect.andThen(asked.await), Effect.timeoutOption(collectorInterval)),
    ).pipe(Effect.andThen(loadArchive)),
    loadTimeline:
      archive &&
      Effect.fn("Sources.timeline")(function* (query: typeof timelineQuery.Type) {
        if (!feeds.traces?.data?.sessions.some((s) => s.id === query.id)) {
          return yield* new NotFound({
            message: "This session is not in the hub's latest Turnstash list. Refresh Traces.",
          });
        }
        const position =
          query.cursor && query.expectedVersion
            ? { cursor: query.cursor, expectedVersion: query.expectedVersion }
            : undefined;
        return yield* archive
          .get(`/api/conversations/${query.id}/timeline`, timeline, { limit: "50", ...position })
          .pipe(Effect.mapError(timelineFailure));
      }),
  };
}
export type Integrations = ReturnType<typeof sources>;
