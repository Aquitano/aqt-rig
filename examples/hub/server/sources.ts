import { readFileSync } from "node:fs";
import { z } from "zod";
import { minute } from "../contract.ts";
import { observer, sessionKey } from "./observer.ts";
import type { Traffic } from "../traffic.ts";
import type { Store } from "./store.ts";

const endpoint = z.url().refine((value) => {
  const u = new URL(value);
  return (
    !u.username &&
    !u.password &&
    !u.search &&
    !u.hash &&
    (u.protocol === "https:" ||
      (u.protocol === "http:" && ["localhost", "127.0.0.1", "[::1]", "host.docker.internal"].includes(u.hostname)))
  );
}, "Use HTTPS outside localhost");
export const settings = z
  .object({
    github: z
      .object({
        repo: z.string().regex(/^[\w.-]+\/[\w.-]+$/),
        branch: z.string().min(1).default("main"),
        tokenFile: z.string().min(1),
      })
      .optional(),
    router: z
      .object({
        url: endpoint,
        keyFile: z.string().optional(),
        panel: endpoint.optional(),
        observerTokenFile: z.string().min(1).optional(),
      })
      .optional(),
    turnstash: z
      .object({
        url: endpoint,
        tokenFile: z.string().min(1),
        timeZone: z
          .string()
          .regex(/^[A-Za-z][A-Za-z0-9_+/-]*$/)
          .refine((value) => {
            try {
              new Intl.DateTimeFormat("en", { timeZone: value });
              return true;
            } catch {
              return false;
            }
          }, "Use an IANA time zone")
          .optional(),
      })
      .optional(),
  })
  .strict();
export type Settings = z.infer<typeof settings>;

export function bearer(path: string) {
  const token = readFileSync(path, "utf8").trim();
  if (!token) throw new Error("Empty integration token file");
  return `Bearer ${token}`;
}

const modelList = z.object({
  data: z.array(z.object({ id: z.string(), owned_by: z.string().optional() })),
});
const usage = z.object({
  requests: z.number(),
  inputTokens: z.number(),
  outputTokens: z.number(),
  cacheReadTokens: z.number(),
  cacheWriteTokens: z.number(),
  costUsd: z.number(),
});
const stats = z.object({
  generatedAt: z.string(),
  overall: usage.extend({ reasoningTokens: z.number(), unpricedRequests: z.number(), conversations: z.number() }),
  byModel: z.array(usage.extend({ modelId: z.string(), route: z.string().nullable() })),
  byMachine: z.array(
    z.object({
      id: z.string(),
      name: z.string(),
      agentVersion: z.string().nullish(),
      os: z.string().optional(),
      arch: z.string().optional(),
      costUsd: z.number(),
      conversations: z.number(),
      lastSeenAt: z.string().nullable(),
    }),
  ),
  byProject: z
    .array(
      z.object({
        projectKey: z.string(),
        requests: z.number(),
        conversations: z.number(),
        costUsd: z.number(),
      }),
    )
    .optional(),
  subscriptions: z
    .array(
      z.object({
        provider: z.string(),
        plans: z.array(z.string()),
        planCosts: z.array(z.object({ currency: z.string().regex(/^[A-Z]{3}$/), amount: z.number() })),
        apiUsd: z.number(),
      }),
    )
    .optional(),
});
const daily = z.object({ daily: z.array(usage.extend({ date: z.string() })) });
const cursor = z
  .string()
  .regex(/^(request|tool):/)
  .max(2048);
const version = z.string().regex(/^[0-9a-f]{32}$/);
export const timelineQuery = z
  .object({
    id: z.uuid(),
    cursor: cursor.optional(),
    expectedVersion: version.optional(),
  })
  .refine((value) => !!value.cursor === !!value.expectedVersion);
const timeline = z.object({
  version,
  nextCursor: cursor.nullable(),
  totalEvents: z.int().nonnegative(),
  items: z
    .array(
      z.object({
        kind: z.enum(["tool", "request"]),
        timestamp: z.string().nullable(),
        modelId: z.string().nullable(),
        previousModelId: z.string().nullable(),
        toolName: z.string().nullable(),
        toolStatus: z.enum(["ok", "error", "unknown"]).nullable(),
        costUsd: z.number().nullable(),
        cumulativeCostUsd: z.number(),
      }),
    )
    .max(50),
});
export type Timeline = z.infer<typeof timeline>;
const sessions = z.object({
  items: z.array(
    z.object({
      id: z.string(),
      provider: z.string(),
      conversationKey: z.string().optional(),
      projectKey: z.string().nullable(),
      gitBranch: z.string().nullish(),
      startedAt: z.string(),
      endedAt: z.string(),
      messageCount: z.number(),
      requestCount: z.number(),
      machineIds: z.array(z.string()),
      costUsd: z.number(),
    }),
  ),
});
export type Turnstash = z.infer<typeof stats> & z.infer<typeof daily> & { dailyError?: string; timeZone?: string };
export type SessionList = {
  sessions: Omit<z.infer<typeof sessions>["items"][number], "conversationKey">[];
  url: string;
};
export type Catalog = {
  models: z.infer<typeof modelList>["data"];
  auth: boolean;
  panel?: string;
  timings: { at: number; mean: number; peak: number; checks: number }[];
};
type Feed<T> = { at: number; data?: T; error?: string };
export type Sources = {
  router: Feed<Catalog> | null;
  traffic?: Traffic;
  turnstash: Feed<Turnstash> | null;
  traces: Feed<SessionList> | null;
};

async function read(base: string, path: string, file?: string) {
  const response = await fetch(base.replace(/\/$/, "") + path, {
    headers: file ? { Authorization: bearer(file) } : {},
    redirect: "error",
    signal: AbortSignal.timeout(8000),
  });
  if (!response.ok) throw new Error(`HTTP ${response.status} for ${path.split("?")[0]}`);
  return response.json();
}

export function sources(store: Store, config: Settings) {
  const { db } = store;
  const measurements = config.router?.observerTokenFile
    ? observer(db, config.router.observerTokenFile)
    : undefined;
  db.exec("CREATE TABLE IF NOT EXISTS timings (at INTEGER PRIMARY KEY, elapsed REAL, peak REAL, checks INTEGER)");
  const feeds: Sources = { router: null, turnstash: null, traces: null };

  async function catalog(router: NonNullable<Settings["router"]>): Promise<Catalog> {
    const start = performance.now();
    const base = router.url.replace(/\/+$/, "").replace(/\/v1$/, "");
    const result = modelList.parse(await read(base, "/v1/models", router.keyFile));
    const elapsed = Math.round(performance.now() - start);
    const at = Math.floor(Date.now() / minute) * minute;
    db.prepare(
      `INSERT INTO timings VALUES(?,?,?,1) ON CONFLICT(at) DO UPDATE SET
      elapsed=elapsed+excluded.elapsed, peak=max(peak,excluded.peak), checks=checks+1`,
    ).run(at, elapsed, elapsed);
    db.prepare("DELETE FROM timings WHERE at<=?").run(at - 60 * minute);
    const timings = db
      .prepare("SELECT at, round(elapsed/checks) mean, peak, checks FROM timings ORDER BY at")
      .all()
      .map((row) => ({
        at: Number(row.at),
        mean: Number(row.mean),
        peak: Number(row.peak),
        checks: Number(row.checks),
      }));
    return { models: result.data, auth: !!router.keyFile, panel: router.panel, timings };
  }

  async function archive(t: NonNullable<Settings["turnstash"]>): Promise<Turnstash> {
    const timeZone = t.timeZone ?? "UTC";
    const since = (days: number) =>
      new URLSearchParams({ from: new Date(Date.now() - days * 86400_000).toISOString(), timeZone });
    const [summary, trend] = await Promise.all([
      read(t.url, `/api/stats?${since(1)}`, t.tokenFile),
      update(async () => daily.parse(await read(t.url, `/api/stats/daily?${since(14)}`, t.tokenFile))),
    ]);
    return { ...stats.parse(summary), timeZone, daily: trend.data?.daily ?? [], dailyError: trend.error };
  }

  async function traces(t: NonNullable<Settings["turnstash"]>): Promise<SessionList> {
    const data = await read(t.url, "/api/conversations?limit=50", t.tokenFile);
    const links = new Map<string, string>();
    const summaries = sessions.parse(data).items.map(({ conversationKey, ...s }) => {
      const digest = sessionKey(s.provider, conversationKey);
      if (digest) links.set(digest, s.id);
      return s;
    });
    measurements?.link(links);
    return { sessions: summaries, url: t.url };
  }

  async function update<T>(fetcher: () => Promise<T>): Promise<Feed<T>> {
    try {
      return { at: Date.now(), data: await fetcher() };
    } catch (error) {
      const reason =
        error instanceof z.ZodError
          ? "Unexpected response format"
          : error instanceof Error && error.message.startsWith("HTTP ")
            ? error.message
            : "Could not reach service. Check the URL and token file.";
      return { at: Date.now(), error: reason };
    }
  }

  async function refreshCatalog() {
    const { router } = config;
    if (router) feeds.router = await update(() => catalog(router));
  }

  async function refresh() {
    measurements?.expire();
    const { turnstash } = config;
    await Promise.all([
      refreshCatalog(),
      turnstash &&
        update(() => archive(turnstash)).then((feed) => {
          feeds.turnstash = feed;
        }),
      turnstash &&
        update(() => traces(turnstash)).then((feed) => {
          if (!feed.data) measurements?.link(new Map());
          feeds.traces = feed;
        }),
    ]);
  }
  async function loadTimeline(query: z.infer<typeof timelineQuery>) {
    const t = config.turnstash;
    if (!t || !feeds.traces?.data?.sessions.some((s) => s.id === query.id)) throw new Error("Session unavailable");
    const params = new URLSearchParams({ limit: "50" });
    if (query.cursor && query.expectedVersion) {
      params.set("cursor", query.cursor);
      params.set("expectedVersion", query.expectedVersion);
    }
    return timeline.parse(await read(t.url, `/api/conversations/${query.id}/timeline?${params}`, t.tokenFile));
  }
  return {
    feeds,
    refresh,
    refreshCatalog,
    measurements,
    loadTimeline: config.turnstash ? loadTimeline : undefined,
  };
}
