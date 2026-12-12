import { timingSafeEqual } from "node:crypto";
import { gzipSync } from "node:zlib";
import { Option, Result, Schema, SchemaIssue } from "effect";
import { Hono, type Context } from "hono";
import { accepts } from "hono/accepts";
import { bodyLimit } from "hono/body-limit";
import { HTTPException } from "hono/http-exception";
import {
  badge,
  completion,
  events,
  heartbeat,
  machineId,
  maxPatch,
  reportSource,
  submission,
  uuid,
  type HubData,
} from "../contract/index.ts";
import { Forbidden, Invalid, isRouteFailure, status, TooLarge, Unauthorized } from "./errors.ts";
import { edit, type github } from "./github.ts";
import { jobQuery } from "./job-history.ts";
import { batch, type Observer } from "./observer.ts";
import { validReport } from "./reports.ts";
import {
  timelineFailure,
  timelineQuery,
  type Sources,
  type TimelineFailure,
  type sources as integrations,
} from "./sources.ts";
import type { Store } from "./store.ts";

const kind = Schema.Literals(["worker", "submitter"]);
const client = Schema.Struct({ id: machineId, kind });
const registration = Schema.Struct({ id: machineId, kind, badge: Schema.optional(badge) });
const reservation = Schema.Struct({ id: machineId, reserved: Schema.Boolean });
const badgeChange = Schema.Struct({ id: machineId, badge: Schema.NullOr(badge) });
const claimRequest = Schema.Struct({ requestId: Schema.optional(uuid) });
const outputPart = Schema.Struct({
  log: Schema.String.check(Schema.isMaxLength(65536)),
  publishing: Schema.Boolean,
  sequence: Schema.Int.check(Schema.isGreaterThan(0)),
});
const event = Schema.decodeUnknownOption(events);
const source = Schema.decodeUnknownOption(reportSource);
const issues = SchemaIssue.makeFormatterStandardSchemaV1();

export function parse<S extends Schema.ConstraintDecoder<unknown>>(schema: S, input: unknown): S["Type"] {
  const result = Schema.decodeUnknownResult(schema)(input);
  if (Result.isSuccess(result)) return result.success;
  const { path = [], message } = issues(result.failure.issue).issues[0];
  const field = path.map((part) => String(typeof part === "object" ? part.key : part)).join(".");
  throw new Invalid({ message: `Invalid ${field || "request"}: ${message}` });
}

export async function body<S extends Schema.ConstraintDecoder<unknown>>(c: Context, schema: S) {
  return parse(schema, await c.req.json().catch(() => null));
}

function operator(c: Context, secret?: string) {
  if (!secret) return /^(localhost|127\.0\.0\.1|\[::1\])(:[0-9]+)?$/i.test(c.req.header("host") ?? "");
  const header = Buffer.from(c.req.header("X-Rig-Hub-Proxy") ?? "");
  return header.length === Buffer.byteLength(secret) && timingSafeEqual(Buffer.from(secret), header);
}

function page(html: string) {
  const compressed = gzipSync(html);
  return (c: Context) => {
    c.header("Vary", "Accept-Encoding");
    if (accepts(c, { header: "Accept-Encoding", supports: ["gzip"], default: "identity" }) !== "gzip")
      return c.html(html);
    return c.body(compressed, 200, { "Content-Type": "text/html; charset=UTF-8", "Content-Encoding": "gzip" });
  };
}

type Options = {
  store: Store;
  html: string;
  cli?: string;
  trial?: boolean;
  pilot?: boolean;
  proxySecret?: string;
  config?: ReturnType<typeof github>;
  feeds?: Sources;
  measurements?: Observer;
  loadTimeline?: ReturnType<typeof integrations>["loadTimeline"];
};

const timelineReply = {
  unlisted: [404, "This session is not in the hub's latest Turnstash list. Refresh Traces."],
  missing: [
    404,
    "Turnstash did not return a timeline for this session. The session may be gone, or this Turnstash version may lack event timelines. The session summary and the Turnstash link are still here.",
  ],
  conflict: [409, "The timeline changed. Reload the session."],
  unavailable: [502, "Timeline unavailable. Refresh the session or open it in Turnstash."],
} as const satisfies Record<TimelineFailure, readonly [404 | 409 | 502, string]>;

export function createApp({
  store,
  html,
  cli,
  trial,
  pilot,
  proxySecret,
  config,
  feeds,
  measurements,
  loadTimeline,
}: Options) {
  const app = new Hono<{ Variables: { id: string } }>();
  app.onError((error, c) => {
    if (isRouteFailure(error)) return c.json({ error: error.message }, status[error._tag]);
    if (error instanceof HTTPException) return c.json({ error: error.message }, error.status);
    console.error(error instanceof Error ? error.message : "Unknown hub error");
    return c.json({ error: "Hub request failed. Check the service log." }, 500);
  });
  app.get("/healthz", (c) => c.text("ok"));
  app.use("*", bodyLimit({ maxSize: 8 * 1024 * 1024 }));
  app.use("*", async (c, next) => {
    c.header("Cache-Control", "no-store");
    c.header("X-Content-Type-Options", "nosniff");
    c.header("X-Frame-Options", "DENY");
    const path = c.req.path;
    const workerRoute = path === "/api/report" || path.startsWith("/api/worker/");
    const jobRoute = path === "/api/jobs" || path.startsWith("/api/jobs/") || path === "/api/offers";
    const bearer = c.req.header("authorization")?.match(/^Bearer (.+)$/i)?.[1];
    const panelRequest = c.req.header("X-Rig-Hub") === "operator" && operator(c, proxySecret);
    if (path === "/api/router/observe") {
      if (!measurements?.authorized(bearer)) throw new Unauthorized({ message: "Observer access required" });
    } else if (workerRoute || (jobRoute && bearer && !panelRequest)) {
      const sender = bearer && store.identify(bearer);
      if (!sender || sender.kind !== (workerRoute ? "worker" : "submitter"))
        throw new Unauthorized({ message: "Invalid client token" });
      c.set("id", sender.id);
    } else {
      if (!operator(c, proxySecret)) throw new Forbidden({ message: "Access through the operator proxy is required" });
      if (c.req.method !== "GET" && c.req.header("X-Rig-Hub") !== "operator")
        throw new Forbidden({ message: "Missing operator header" });
    }
    await next();
  });

  app.get(
    "/",
    page(
      html.replace(
        '<div id="root"',
        `<div data-live="true" data-trial="${!!trial}" data-pilot="${!!pilot}" id="root"`,
      ),
    ),
  );
  app.get("/demo", page(html));
  if (cli)
    app.get("/rig-hub.cjs", (c) =>
      c.body(cli, 200, {
        "Content-Type": "application/octet-stream",
        "Content-Disposition": "attachment; filename=rig-hub.cjs",
      }),
    );
  app.get("/api/fleet", (c) => c.json({ ...store.snapshot(), config: !!config } satisfies HubData));
  app.get("/api/sources", (c) =>
    c.json({
      ...(feeds ?? { router: null, turnstash: null, traces: null }),
      traffic: measurements?.snapshot(),
    }),
  );
  if (measurements)
    app.post("/api/router/observe", async (c) => {
      measurements.accept(await body(c, batch));
      return c.body(null, 204);
    });
  if (loadTimeline)
    app.get("/api/traces/:id/timeline", async (c) => {
      const query = Schema.decodeUnknownOption(timelineQuery)({
        id: c.req.param("id"),
        cursor: c.req.query("cursor"),
        expectedVersion: c.req.query("expectedVersion"),
      });
      if (Option.isNone(query)) return c.json({ error: "Invalid timeline request" }, 400);
      try {
        return c.json(await loadTimeline(query.value, { signal: c.req.raw.signal }));
      } catch (error) {
        const [code, text] = timelineReply[timelineFailure(error)];
        return c.json({ error: text }, code);
      }
    });
  if (config) {
    app.get("/api/config", async (c) => c.json(await config.catalog()));
    app.get("/api/config/file", async (c) => {
      const { text } = await config.file(c.req.query("base") ?? "", c.req.query("path") ?? "");
      return c.json({ text });
    });
    app.post("/api/config/pr", async (c) => c.json(await config.propose(await body(c, edit)), 201));
  }
  app.post("/api/clients", async (c) => {
    const { id, kind, badge } = await body(c, registration);
    return c.json({ id, token: store.issue(kind, id, badge) }, 201);
  });
  app.post("/api/revoke", async (c) => {
    const { id, kind } = await body(c, client);
    store.revoke(kind, id);
    return c.body(null, 204);
  });
  app.post("/api/reserve", async (c) => {
    const { id, reserved } = await body(c, reservation);
    store.reserve(id, reserved);
    return c.body(null, 204);
  });
  app.post("/api/badge", async (c) => {
    const { id, badge } = await body(c, badgeChange);
    store.setBadge(id, badge);
    return c.body(null, 204);
  });
  app.post("/api/report", async (c) => {
    const data: unknown = await c.req.json().catch(() => null);
    const reported = Option.all([event(c.req.header("X-Aqt-Rig-Event")), source(c.req.header("X-Aqt-Rig-Source"))]);
    if (Option.isNone(reported) || !validReport(data))
      throw new Invalid({ message: "Invalid rig report or event headers" });
    if (data.machine.id !== c.get("id")) throw new Forbidden({ message: "Report does not match this machine" });
    store.report(data, ...reported.value);
    return c.body(null, 204);
  });
  app.post("/api/worker/heartbeat", async (c) => c.json(store.heartbeat(c.get("id"), await body(c, heartbeat))));
  app.post("/api/worker/claim", async (c) => {
    // Workers older than the request id send an empty object or nothing.
    const { requestId } = (await c.req.text()) ? await body(c, claimRequest) : {};
    return c.json(store.claim(c.get("id"), requestId));
  });
  app.post("/api/worker/:job/output", async (c) => {
    const { log, publishing, sequence } = await body(c, outputPart);
    return c.json(store.output(c.get("id"), c.req.param("job"), log, publishing, sequence));
  });
  app.post("/api/worker/:job/finish", async (c) => {
    store.finish(c.get("id"), c.req.param("job"), await body(c, completion));
    return c.body(null, 204);
  });
  app.get("/api/offers", (c) => c.json(store.runners()));
  app.get("/api/jobs", (c) => c.json(store.jobs(parse(jobQuery, c.req.query()))));
  app.post("/api/jobs", async (c) => {
    const input = await body(c, submission);
    if (Buffer.byteLength(input.patch, "base64") > maxPatch) throw new TooLarge({ message: "Patch exceeds 4 MiB" });
    return c.json(store.submit(input), 201);
  });
  app.get("/api/jobs/:job", (c) => c.json(store.getJob(c.req.param("job"))));
  app.post("/api/jobs/:job/cancel", (c) => c.json(store.cancel(c.req.param("job"))));
  return app;
}
