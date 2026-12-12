import type { Observation } from "./server/observer";
import type { Sources } from "./server/sources";

export type Call = Omit<Observation, "session" | "id"> & { at: number; sessionId?: string };

function percentile(values: number[], fraction: number) {
  return values.length ? values.toSorted((a, b) => a - b)[Math.ceil(values.length * fraction) - 1] : null;
}

function summary(calls: Call[]) {
  const ok = calls.filter((c) => !c.failed);
  const successful = ok.map((c) => c.ms);
  const first = ok.flatMap((c) => (c.first === undefined ? [] : [c.first]));
  return {
    count: calls.length,
    failed: calls.length - ok.length,
    p50: percentile(successful, 0.5),
    p95: percentile(successful, 0.95),
    first: percentile(first, 0.5),
    streams: first.length,
    input: ok.reduce((n, c) => n + c.input, 0),
    output: ok.reduce((n, c) => n + c.output, 0),
    cached: ok.reduce((n, c) => n + c.cached, 0),
  };
}

function group(calls: Call[], key: (c: Call) => string) {
  return Object.entries(Object.groupBy(calls, key)).flatMap(([name, list]) =>
    list ? [{ name, ...summary(list) }] : [],
  );
}

export function traffic(calls: Call[], seen: number | null, dropped: number, limited = false) {
  return {
    seen,
    dropped,
    limited,
    ...summary(calls),
    timings: group(calls, (c) => String(c.at - (c.at % 60_000))),
    providers: group(calls, (c) => c.provider).toSorted((a, b) => b.count - a.count),
    models: group(calls, (c) => c.model)
      .toSorted((a, b) => b.count - a.count)
      .slice(0, 50),
    sessions: group(
      calls.filter((c) => c.sessionId),
      (c) => c.sessionId ?? "",
    ),
    recent: calls.slice(0, 30),
    failures: calls.filter((c) => c.failed).slice(0, 30),
  };
}
export type Traffic = ReturnType<typeof traffic>;

export function routerHealth({ router, traffic }: Sources, now: number) {
  if (!router) return { state: "Not linked", tone: "muted" };
  if (router.error || !router.data) return { state: "Catalog error", tone: "amber" };
  if (!router.data.models.length) return { state: "No models", tone: "amber" };
  if (!traffic) return { state: "Catalog only", tone: "blue" };
  if (traffic.seen === null) return { state: "Awaiting observer", tone: "muted" };
  if (now - traffic.seen > 65_000) return { state: "Observer stale", tone: "amber" };
  if (!traffic.count) return { state: "No calls", tone: "muted" };
  if (traffic.failed === traffic.count) return { state: "All failed", tone: "amber" };
  if (traffic.failed) return { state: "Some failed", tone: "amber" };
  return { state: "Serving", tone: "green" };
}
