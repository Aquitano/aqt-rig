import { minute, type Call, type Sources, type Traffic } from "../contract/index.ts";

export type { Call, Traffic };

const percentile = (sorted: Float64Array, fraction: number) =>
  sorted.length ? sorted[Math.ceil(sorted.length * fraction) - 1] : null;

function summary(calls: ReadonlyArray<Call>) {
  const durations: Array<number> = [];
  const firsts: Array<number> = [];
  let input = 0;
  let output = 0;
  let cached = 0;
  for (const call of calls) {
    if (call.failed) {
      continue;
    }
    durations.push(call.ms);
    if (call.first !== undefined) {
      firsts.push(call.first);
    }
    input += call.input;
    output += call.output;
    cached += call.cached;
  }
  const sorted = new Float64Array(durations).sort();
  return {
    count: calls.length,
    failed: calls.length - durations.length,
    p50: percentile(sorted, 0.5),
    p95: percentile(sorted, 0.95),
    first: percentile(new Float64Array(firsts).sort(), 0.5),
    streams: firsts.length,
    input,
    output,
    cached,
  };
}

function group(calls: ReadonlyArray<Call>, key: (c: Call) => string) {
  return Object.entries(Object.groupBy(calls, key)).flatMap(([name, list]) =>
    list ? [{ name, ...summary(list) }] : [],
  );
}

/** How many models, busiest first, the traffic summary lists. */
export const reportedModels = 50;

export function traffic(calls: ReadonlyArray<Call>, seen: number | null, dropped: number, limited = false): Traffic {
  return {
    seen,
    dropped,
    limited,
    ...summary(calls),
    timings: group(calls, (c) => String(c.at - (c.at % minute))),
    providers: group(calls, (c) => c.provider).toSorted((a, b) => b.count - a.count),
    models: group(calls, (c) => c.model)
      .toSorted((a, b) => b.count - a.count)
      .slice(0, reportedModels),
    sessions: group(
      calls.filter((c) => c.sessionId),
      (c) => c.sessionId ?? "",
    ),
    recent: calls.slice(0, 30),
    failures: calls.filter((c) => c.failed).slice(0, 30),
  };
}

// A model API fails a few calls in a normal hour. Only a larger share of failures is worth a look.
const failureLimit = 0.05;
/** Whether calls failed often enough to look into. */
export const failingOften = ({ failed, count }: { failed: number; count: number }) =>
  count > 0 && failed / count > failureLimit;

export function observerWarning(traffic?: Traffic) {
  const dropped = traffic?.dropped;
  return dropped ? `${dropped} ${dropped === 1 ? "event" : "events"} dropped since the observer started` : null;
}

export function routerHealth({ router, traffic }: Sources, now: number) {
  if (!router) {
    return { state: "Not linked", tone: "muted" };
  }
  if (router.error || !router.data) {
    return { state: "Catalog error", tone: "amber" };
  }
  if (!router.data.models.length) {
    return { state: "No models", tone: "amber" };
  }
  if (!traffic) {
    return { state: "Calls not measured", tone: "blue" };
  }
  if (traffic.seen === null) {
    return { state: "Waiting for the observer", tone: "muted" };
  }
  if (now - traffic.seen > 65_000) {
    return { state: "Observer stale", tone: "amber" };
  }
  if (!traffic.count) {
    return { state: "No calls", tone: "muted" };
  }
  if (failingOften(traffic)) {
    return { state: traffic.failed === traffic.count ? "All failed" : "Some failed", tone: "amber" };
  }
  return { state: "Serving", tone: "green" };
}
