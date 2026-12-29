import { timingSafeEqual } from "node:crypto";
import { gzipSync } from "node:zlib";
import { Duration, Effect, Option, Predicate, Result, Schema, SchemaIssue, Struct } from "effect";
import { Hono, type Context } from "hono";
import { accepts } from "hono/accepts";
import { bodyLimit } from "hono/body-limit";
import { compress } from "hono/compress";
import { etag } from "hono/etag";
import { HTTPException } from "hono/http-exception";
import {
  approval,
  badgeChange,
  clientRef,
  completion,
  count,
  edit,
  events,
  heartbeat,
  inventory,
  jobQuery,
  linkJob,
  logQuery,
  maxPatch,
  registration,
  reportSource,
  reservation,
  submission,
  timelineQuery,
  uuid,
  type AgentHosts,
  type Assignment,
  type ClientRef,
  type HostDetail,
  type HubData,
  type jobTrace,
  type Sources,
} from "../contract/index.ts";
import { Forbidden, Invalid, isRouteFailure, status, TooLarge, Unauthorized } from "./errors.ts";
import type { GitHub } from "./github.ts";
import { batch } from "./observer.ts";
import { explain, rejection, reportSchema, validReport } from "./reports.ts";
import type { Integrations } from "./sources.ts";
import type { Store } from "./store.ts";

const claimRequest = Schema.Struct({ requestId: uuid, wait: Schema.optional(count) });
// Shorter than the five seconds between heartbeats, so a worker holds a claim inside its usual loop.
const claimWait = 4;
const outputPart = Schema.Struct({
  log: Schema.String.check(Schema.isMaxLength(65_536)),
  publishing: Schema.Boolean,
  sequence: Schema.Int.check(Schema.isGreaterThan(0)),
});
// An inventory the hub refuses costs the worker only that inventory, not its heartbeat.
const rawInventoryHeartbeat = heartbeat.mapFields(Struct.assign({ inventory: Schema.optional(Schema.Unknown) }));
const event = Schema.decodeUnknownOption(events);
const source = Schema.decodeUnknownOption(reportSource);
const issues = SchemaIssue.makeFormatterStandardSchemaV1();
const maxReport = 512 * 1024;
const client = (path: string): ClientRef["kind"] | undefined =>
  path.startsWith("/api/worker/") ? "worker" : path.startsWith("/api/submit/") ? "submitter" : undefined;
const bearerToken = (c: Context) => c.req.header("authorization")?.match(/^Bearer (.+)$/i)?.[1];
// Worker replies stay as protocol.md describes them. compress() skips a small reply only when it names its
// length, which c.json does not, so the reply that carries a new token is left out by its path.
const compressible = (path: string) => !path.startsWith("/api/worker/") && path !== "/api/clients";

type Decoder = Schema.ConstraintDecoder<unknown>;
function problem(issue: SchemaIssue.Issue, ...at: Array<string>) {
  const { path = [], message } = issues(issue).issues[0];
  const field = [...at, ...path.map((part) => String(typeof part === "object" ? part.key : part))].join(".");
  return `Invalid ${field || "request"}: ${message}`;
}
function parse<S extends Decoder>(schema: S, input: unknown): S["Type"] {
  const result = Schema.decodeUnknownResult(schema)(input);
  if (Result.isSuccess(result)) {
    return result.success;
  }
  throw new Invalid({ message: problem(result.failure.issue) });
}

const loopback = /^(localhost|127\.0\.0\.1|\[::1\])$/i;
const forwarding = /^(forwarded|via|x-real-ip|x-forwarded-.+)$/;
const fromHere = (url: string | undefined) => url === undefined || loopback.test(URL.parse(url)?.hostname ?? "");

function refusal(c: Context, secret?: string) {
  const required = "Access through the operator proxy is required";
  if (secret) {
    const header = Buffer.from(c.req.header("X-Rig-Hub-Proxy") ?? "");
    return header.length === Buffer.byteLength(secret) && timingSafeEqual(Buffer.from(secret), header)
      ? undefined
      : required;
  }
  // The Host check stops DNS rebinding. The rest stops a proxy that forwards to the loopback port.
  if (!/^(localhost|127\.0\.0\.1|\[::1\])(:[0-9]+)?$/i.test(c.req.header("host") ?? "")) {
    return required;
  }
  if (
    [...c.req.raw.headers.keys()].some((name) => forwarding.test(name)) ||
    !fromHere(c.req.header("origin")) ||
    !fromHere(c.req.header("referer"))
  ) {
    return "Without HUB_PROXY_SECRET_FILE the hub answers the operator only on this machine. A hub behind a proxy needs HUB_PROXY_SECRET_FILE.";
  }
  return undefined;
}

function page(html: string) {
  const compressed = gzipSync(html);
  return (c: Context) => {
    c.header("Vary", "Accept-Encoding");
    if (accepts(c, { header: "Accept-Encoding", supports: ["gzip"], default: "identity" }) !== "gzip") {
      return c.html(html);
    }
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
  config?: GitHub;
  turnstashUrl?: string;
  /** Aborted when the server stops, which answers every held claim with null. */
  shutdown?: AbortSignal;
} & Partial<Pick<Integrations, "feeds" | "read" | "measurements" | "loadTimeline">>;

export function createApp({
  store,
  html,
  cli,
  trial,
  pilot,
  proxySecret,
  config,
  turnstashUrl,
  shutdown,
  feeds,
  read,
  measurements,
  loadTimeline,
}: Options) {
  const app = new Hono<{ Variables: { id: string } }>();
  const clientId = (token: string | undefined, kind: ClientRef["kind"]) => {
    const sender = token && store.identify(token);
    if (!sender || sender.kind !== kind) {
      throw new Unauthorized({ message: "Invalid client token" });
    }
    return sender.id;
  };
  const identify = (c: Context) => {
    const kind = client(c.req.path);
    if (kind) {
      c.set("id", clientId(bearerToken(c), kind));
    }
  };
  // A request can arrive slowly, so the token is checked again once its body is in: the operator may have
  // revoked it meanwhile and enrolled the same ID again.
  const json = async (c: Context) => {
    const data: unknown = await c.req.json().catch(() => null);
    identify(c);
    return data;
  };
  const body = async <S extends Decoder>(c: Context, schema: S): Promise<S["Type"]> => parse(schema, await json(c));
  // A claim that names a wait and finds no job waits for a submission, at most one per worker. Another claim or a
  // heartbeat from that worker means it stopped waiting. The token is checked again before a held claim takes a job.
  const waiters = new Map<string, { wake: () => void; drop: () => void }>();
  const hold = (c: Context, worker: string, requestId: string, seconds: number) =>
    Effect.callback<Assignment | null, Unauthorized>((resume) => {
      const token = bearerToken(c) ?? "";
      const forget = () => waiters.get(worker) === waiter && waiters.delete(worker);
      const settle = (result: Effect.Effect<Assignment | null, Unauthorized>) => {
        forget();
        resume(result);
      };
      const waiter = {
        // A failure ends this claim alone, never the submission that woke it.
        wake: () => {
          try {
            const sender = store.identify(token);
            if (sender?.kind !== "worker" || sender.id !== worker) {
              settle(Effect.fail(new Unauthorized({ message: "Invalid client token" })));
              return;
            }
            const job = store.claim(worker, requestId);
            if (job) {
              settle(Effect.succeed(job));
            }
          } catch (error) {
            settle(Effect.die(error));
          }
        },
        drop: () => settle(Effect.succeed(null)),
      };
      waiters.set(worker, waiter);
      return Effect.sync(forget);
    }).pipe(Effect.timeoutOrElse({ duration: Duration.seconds(seconds), orElse: () => Effect.succeed(null) }));
  const drop = (worker: string) => waiters.get(worker)?.drop();
  shutdown?.addEventListener("abort", () => [...waiters.keys()].forEach(drop), { once: true });
  app.onError((error, c) => {
    if (isRouteFailure(error)) {
      return c.json({ error: error.message }, status[error._tag]);
    }
    if (error instanceof HTTPException) {
      return c.json({ error: error.message }, error.status);
    }
    // Nobody reads the reply to a request its sender gave up on.
    if (!c.req.raw.signal.aborted) {
      Effect.runSync(Effect.logError(Predicate.isError(error) ? error.message : "Unknown hub error"));
    }
    return c.json({ error: "Hub request failed. Check the service log." }, 500);
  });
  app.notFound((c) =>
    c.req.path === "/api" || c.req.path.startsWith("/api/") ? c.json({ error: "Not found" }, 404) : c.text("404 Not Found", 404),
  );
  app.get("/healthz", (c) => c.text("ok"));
  app.use(
    "/api/worker/report",
    bodyLimit({
      maxSize: maxReport,
      onError: () => {
        throw new TooLarge({ message: "A report is limited to 512 KiB" });
      },
    }),
  );
  app.use(
    "*",
    bodyLimit({
      maxSize: 8 * 1024 * 1024,
      onError: () => {
        throw new TooLarge({ message: "A request is limited to 8 MiB" });
      },
    }),
  );
  const gzip = compress();
  app.use("/api/*", (c, next) => (compressible(c.req.path) ? gzip(c, next) : next()));
  app.use("*", async (c, next) => {
    c.header("Cache-Control", "no-store");
    c.header("X-Content-Type-Options", "nosniff");
    c.header("X-Frame-Options", "DENY");
    const path = c.req.path;
    if (client(path)) {
      identify(c);
    } else if (path === "/api/router/observe") {
      if (!measurements?.authorized(bearerToken(c))) {
        throw new Unauthorized({ message: "Observer access required" });
      }
    } else {
      const refused = refusal(c, proxySecret);
      if (refused) {
        throw new Forbidden({ message: refused });
      }
      if (path.startsWith("/api/") && c.req.header("X-Rig-Hub") !== "operator") {
        throw new Forbidden({ message: "Missing operator header" });
      }
    }
    await next();
  });

  app.get(
    "/",
    page(html.replace('<div id="root"', `<div data-trial="${!!trial}" data-pilot="${!!pilot}" id="root"`)),
  );
  if (cli) {
    app.get("/rig-hub.cjs", (c) =>
      c.body(cli, 200, {
        "Content-Type": "application/octet-stream",
        "Content-Disposition": "attachment; filename=rig-hub.cjs",
      }),
    );
  }
  app.get("/api/fleet", (c) =>
    c.json({ ...store.snapshot(), config: !!config, turnstash: !!turnstashUrl, reportSchema } satisfies HubData),
  );
  app.get("/api/hosts/:id", (c) => c.json(store.host(c.req.param("id")) satisfies HostDetail));
  // The dashboard sends the tags it holds itself, since every reply carries Cache-Control: no-store.
  app.use("/api/agents", etag());
  app.use("/api/sources", etag());
  app.get("/api/agents", (c) => c.json(store.agents() satisfies AgentHosts));
  app.get("/api/sources", (c) => {
    read?.();
    return c.json({
      ...(feeds ?? { router: null, turnstash: null, traces: null }),
      traffic: measurements?.snapshot(),
    } satisfies Sources);
  });
  if (measurements) {
    app.post("/api/router/observe", async (c) => {
      measurements.accept(await body(c, batch));
      return c.body(null, 204);
    });
  }
  if (loadTimeline) {
    app.get("/api/traces/:id/timeline", async (c) => {
      const query = Schema.decodeUnknownOption(timelineQuery)({ ...c.req.query(), id: c.req.param("id") });
      if (Option.isNone(query)) {
        throw new Invalid({ message: "Invalid timeline request" });
      }
      // An aborted request cancels the read from Turnstash.
      return c.json(await Effect.runPromise(loadTimeline(query.value), { signal: c.req.raw.signal }));
    });
  }
  if (config) {
    app.get("/api/config", async (c) => c.json(await Effect.runPromise(config.catalog())));
    app.get("/api/config/file", async (c) => {
      const { text } = await Effect.runPromise(config.file(c.req.query("base") ?? "", c.req.query("path") ?? ""));
      return c.json({ text });
    });
    app.post("/api/config/pr", async (c) =>
      c.json(await Effect.runPromise(config.propose(await body(c, edit))), 201),
    );
  }
  app.post("/api/clients", async (c) => {
    const { id, kind, badge } = await body(c, registration);
    return c.json({ id, token: store.issue(kind, id, badge) }, 201);
  });
  const change = <S extends Decoder>(path: string, schema: S, apply: (input: S["Type"]) => void) =>
    app.post(path, async (c) => {
      apply(await body(c, schema));
      return c.body(null, 204);
    });
  change("/api/revoke", clientRef, ({ id, kind, token }) => store.revoke(kind, id, token));
  change("/api/reserve", reservation, ({ id, reserved }) => store.reserve(id, reserved));
  change("/api/approve", approval, ({ id, project, approved }) => store.approve(id, project, approved));
  change("/api/badge", badgeChange, ({ id, badge }) => store.setBadge(id, badge));
  app.post("/api/worker/report", async (c) => {
    const data = await json(c);
    const id = c.get("id");
    const reported = Option.all([event(c.req.header("X-Aqt-Rig-Event")), source(c.req.header("X-Aqt-Rig-Source"))]);
    const valid = validReport(data);
    if (Option.isSome(reported) && valid && data.machine.id === id) {
      store.report(data, ...reported.value);
      return c.body(null, 204);
    }
    const rejected = rejection(data, id, { headers: Option.isSome(reported), body: valid });
    store.rejectReport(id, rejected);
    const message = explain(rejected);
    throw rejected.reason === "identity" ? new Forbidden({ message }) : new Invalid({ message });
  });
  app.post("/api/worker/heartbeat", async (c) => {
    const { inventory: sent, ...beat } = await body(c, rawInventoryHeartbeat);
    const worker = c.get("id");
    drop(worker);
    if (sent === undefined) {
      return c.json({ ...store.heartbeat(worker, beat), claimWait });
    }
    const checked = Schema.decodeUnknownResult(inventory)(sent);
    const reply = Result.isSuccess(checked)
      ? store.heartbeat(worker, { ...beat, inventory: checked.success })
      : store.heartbeat(worker, beat, problem(checked.failure.issue, "inventory"));
    return c.json({ ...reply, claimWait });
  });
  app.post("/api/worker/claim", async (c) => {
    const { requestId, wait } = await body(c, claimRequest);
    const worker = c.get("id");
    drop(worker);
    const job = store.claim(worker, requestId);
    if (job || !wait || shutdown?.aborted) {
      return c.json(job);
    }
    const held = hold(c, worker, requestId, Math.min(wait, claimWait));
    return c.json(await Effect.runPromise(held, { signal: c.req.raw.signal }));
  });
  app.post("/api/worker/:job/output", async (c) => {
    const { log, publishing, sequence } = await body(c, outputPart);
    return c.json(store.output(c.get("id"), c.req.param("job"), log, publishing, sequence));
  });
  app.post("/api/worker/:job/finish", async (c) => {
    const result = await body(c, completion);
    store.finish(c.get("id"), c.req.param("job"), result);
    return c.body(null, 204);
  });
  // Only operators can see a link. The routes below also serve submitters.
  app.get("/api/jobs/:job/trace", (c) => {
    const conversationId = store.getJobTrace(c.req.param("job"));
    return c.json({ conversationId, url: conversationId ? turnstashUrl : undefined } satisfies typeof jobTrace.Type);
  });
  app.put("/api/jobs/:job/trace", async (c) => {
    const { conversationId } = await body(c, linkJob);
    store.setJobTrace(c.req.param("job"), conversationId);
    return c.body(null, 204);
  });
  const jobs = new Hono()
    .get("/offers", (c) => c.json(store.runners()))
    .get("/jobs", (c) => c.json(store.jobs(parse(jobQuery, c.req.query()))))
    .post("/jobs", async (c) => {
      const input = await body(c, submission);
      if (Buffer.byteLength(input.patch, "base64") > maxPatch) {
        throw new TooLarge({ message: "Patch exceeds 4 MiB" });
      }
      const job = store.submit(input);
      [...waiters.values()].forEach((waiter) => waiter.wake());
      return c.json(job, 201);
    })
    .get("/jobs/:job", (c) => c.json(store.getJob(c.req.param("job"), parse(logQuery, c.req.query()).after)))
    .post("/jobs/:job/cancel", (c) => c.json(store.cancel(c.req.param("job"))));
  app.route("/api", jobs);
  app.route("/api/submit", jobs);
  return app;
}
