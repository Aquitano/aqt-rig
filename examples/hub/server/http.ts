import { timingSafeEqual } from "node:crypto";
import { Hono, type Context } from "hono";
import { bodyLimit } from "hono/body-limit";
import { HTTPException } from "hono/http-exception";
import { z } from "zod";
import { completion, events, heartbeat, maxPatch, name, sources, submission, type HubData } from "../contract.ts";
import { validReport } from "./reports.ts";
import type { Store } from "./store.ts";
import { edit, type github } from "./github.ts";
import { timelineQuery, type Sources, type sources as integrations } from "./sources.ts";
import { batch, type Observer } from "./observer.ts";

export async function body<T>(c: Context, schema: z.ZodType<T>) {
  const request: unknown = await c.req.json().catch(() => null);
  const parsed = schema.safeParse(request);
  if (!parsed.success) {
    const issue = parsed.error.issues[0];
    throw new HTTPException(400, { message: `Invalid ${issue.path.join(".") || "request"}: ${issue.message}` });
  }
  return parsed.data;
}

function operator(c: Context, secret?: string) {
  if (!secret) return /^(localhost|127\.0\.0\.1|\[::1\])(:[0-9]+)?$/i.test(c.req.header("host") ?? "");
  const header = Buffer.from(c.req.header("X-Rig-Hub-Proxy") ?? "");
  return header.length === Buffer.byteLength(secret) && timingSafeEqual(Buffer.from(secret), header);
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
      if (!measurements?.authorized(bearer)) return c.json({ error: "Observer access required" }, 401);
    } else if (workerRoute || (jobRoute && bearer && !panelRequest)) {
      const sender = bearer && store.identify(bearer);
      if (!sender || sender.kind !== (workerRoute ? "worker" : "submitter"))
        return c.json({ error: "Invalid client token" }, 401);
      c.set("id", sender.id);
    } else {
      if (!operator(c, proxySecret))
        return c.json({ error: "Access through the operator proxy is required" }, 403);
      if (c.req.method !== "GET" && c.req.header("X-Rig-Hub") !== "operator")
        return c.json({ error: "Missing operator header" }, 403);
    }
    await next();
  });

  app.get("/", (c) =>
    c.html(
      html.replace(
        '<div id="root"',
        `<div data-live="true" data-trial="${!!trial}" data-pilot="${!!pilot}" id="root"`,
      ),
    ),
  );
  app.get("/demo", (c) => c.html(html));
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
      const parsed = timelineQuery.safeParse({
        id: c.req.param("id"),
        cursor: c.req.query("cursor"),
        expectedVersion: c.req.query("expectedVersion"),
      });
      if (!parsed.success) return c.json({ error: "Invalid timeline request" }, 400);
      try {
        return c.json(await loadTimeline(parsed.data));
      } catch (error) {
        if (error instanceof Error && error.message.startsWith("HTTP 409 "))
          return c.json({ error: "The timeline changed. Reload the session." }, 409);
        return c.json({ error: "Timeline unavailable. Refresh the session or open it in Turnstash." }, 502);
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
  const client = z.object({ id: name, kind: z.enum(["worker", "submitter"]) });
  app.post("/api/clients", async (c) => {
    const { id, kind } = await body(c, client);
    return c.json({ id, token: store.issue(kind, id) }, 201);
  });
  app.post("/api/revoke", async (c) => {
    const { id, kind } = await body(c, client);
    store.revoke(kind, id);
    return c.body(null, 204);
  });
  app.post("/api/reserve", async (c) => {
    const { id, reserved } = await body(c, z.object({ id: name, reserved: z.boolean() }));
    store.reserve(id, reserved);
    return c.body(null, 204);
  });
  app.post("/api/report", async (c) => {
    const event = events.safeParse(c.req.header("X-Aqt-Rig-Event"));
    const source = sources.safeParse(c.req.header("X-Aqt-Rig-Source"));
    const data: unknown = await c.req.json().catch(() => null);
    if (!event.success || !source.success || !validReport(data))
      return c.json({ error: "Invalid rig report or event headers" }, 400);
    if (data.machine.id !== c.get("id")) return c.json({ error: "Report does not match this machine" }, 403);
    store.report(data, event.data, source.data);
    return c.body(null, 204);
  });
  app.post("/api/worker/heartbeat", async (c) => c.json(store.heartbeat(c.get("id"), await body(c, heartbeat))));
  app.post("/api/worker/claim", (c) => c.json(store.claim(c.get("id"))));
  app.post("/api/worker/:job/output", async (c) => {
    const { log, publishing, sequence } = await body(
      c,
      z.object({ log: z.string().max(65536), publishing: z.boolean(), sequence: z.int().positive() }),
    );
    return c.json(store.output(c.get("id"), c.req.param("job"), log, publishing, sequence));
  });
  app.post("/api/worker/:job/finish", async (c) => {
    store.finish(c.get("id"), c.req.param("job"), await body(c, completion));
    return c.body(null, 204);
  });
  app.get("/api/offers", (c) => c.json(store.runners()));
  app.post("/api/jobs", async (c) => {
    const input = await body(c, submission);
    if (Buffer.byteLength(input.patch, "base64") > maxPatch) return c.json({ error: "Patch exceeds 4 MiB" }, 413);
    return c.json(store.submit(input), 201);
  });
  app.get("/api/jobs/:job", (c) => c.json(store.getJob(c.req.param("job"))));
  app.post("/api/jobs/:job/cancel", (c) => c.json(store.cancel(c.req.param("job"))));
  return app;
}
