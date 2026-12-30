import { strict as assert } from "node:assert";
import { test } from "node:test";
import { mkdtemp, rm, writeFile } from "node:fs/promises";
import { join } from "node:path";
import { tmpdir } from "node:os";
import { gunzipSync } from "node:zlib";
import { Effect, Option, Schema } from "effect";
import { minute, sources as sourcesReply } from "../src/contract/index.ts";
import { createApp } from "../src/server/http.ts";
import { github } from "../src/server/github.ts";
import { settings, sources } from "../src/server/sources.ts";
import { observer, sessionKey } from "../src/server/observer.ts";
import { observerWarning, routerHealth } from "../src/domain/traffic.ts";
import { openStore } from "../src/server/store.ts";

await test("the proxy, workers and submitters have separate access, and a collection error survives a restart", async (t) => {
  const temp = await mkdtemp(join(tmpdir(), "rig-store-"));
  const file = join(temp, "hub.sqlite");
  let store = openStore(file);
  t.after(async () => {
    store.db.close();
    await rm(temp, { recursive: true, force: true });
  });
  const app = createApp({ store, html: "", proxySecret: "example" });
  const token = store.issue("worker", "atlas");
  const submitter = store.issue("submitter", "tester");
  const send = (id: string, key: string) =>
    app.request("/api/worker/report", {
      method: "POST",
      headers: { authorization: `Bearer ${key}`, "X-Aqt-Rig-Source": "scheduled", "X-Aqt-Rig-Event": "sync" },
      body: JSON.stringify({
        schema_version: 8,
        machine: { id, aqt_rig_version: "0.6.1" },
        error: "Cannot read saved state",
      }),
    });
  assert.equal((await app.request("/api/fleet")).status, 403);
  const proxy = { "X-Rig-Hub-Proxy": "example" };
  assert.equal((await app.request("/api/fleet", { headers: proxy })).status, 403);
  assert.equal((await app.request("/api/fleet", { headers: { ...proxy, "X-Rig-Hub": "operator" } })).status, 200);
  assert.equal((await app.request("/", { headers: proxy })).status, 200);
  const local = (headers: Record<string, string>) =>
    createApp({ store, html: "" }).request("/api/fleet", { headers: { host: "127.0.0.1:8787", ...headers } });
  assert.deepEqual(await (await local({})).json(), { error: "Missing operator header" });
  assert.equal((await local({ "X-Rig-Hub": "operator" })).status, 200);
  const submit = (headers: Record<string, string>) => app.request("/api/submit/jobs", { method: "POST", headers });
  assert.equal((await submit({ authorization: `Bearer ${token}` })).status, 401);
  assert.equal((await submit({ "X-Rig-Hub-Proxy": "example", "X-Rig-Hub": "operator" })).status, 401);
  assert.equal((await send("atlas", submitter)).status, 401);
  assert.equal((await send("haven", token)).status, 403);
  assert.equal((await send("atlas", token)).status, 204);
  store.db.close();
  store = openStore(file);
  const { history } = store.host("atlas");
  assert.equal(history.length, 1);
  assert.equal(history[0].verdict, "failing");
  assert.equal(history[0].summary, "Cannot read saved state");
  store.revoke("worker", "atlas");
  assert.equal(store.identify(token), undefined);
});

await test("a hub without the proxy secret refuses an operator request that a proxy forwarded or another site sent", async (t) => {
  const store = openStore(":memory:");
  t.after(() => store.db.close());
  const app = createApp({ store, html: "" });
  const request = (path: string, headers: Record<string, string>) =>
    app.request(path, { headers: { host: "127.0.0.1:8787", "X-Rig-Hub": "operator", ...headers } });
  assert.equal((await request("/api/fleet", {})).status, 200);
  const here = { Origin: "http://localhost:8787", Referer: "http://[::1]:8787/#/machines" };
  assert.equal((await request("/api/fleet", here)).status, 200);
  for (const [name, value] of [
    ["X-Forwarded-For", "203.0.113.7"],
    ["X-Forwarded-Proto", "https"],
    ["Forwarded", "for=203.0.113.7"],
    ["X-Real-IP", "203.0.113.7"],
    ["Via", "1.1 proxy"],
    ["Origin", "https://hub.example.org"],
    ["Origin", "null"],
    ["Referer", "https://hub.example.org/"],
  ]) {
    const response = await request("/api/fleet", { [name]: value });
    assert.equal(response.status, 403);
    assert.match((await response.json()).error, /A hub behind a proxy needs HUB_PROXY_SECRET_FILE/);
  }
  assert.equal((await request("/", { "X-Forwarded-For": "203.0.113.7" })).status, 403);
  const submitter = `Bearer ${store.issue("submitter", "agent")}`;
  assert.equal((await request("/api/submit/offers", { authorization: submitter, Via: "1.1 proxy" })).status, 200);
});

const skill = (name: string) => `common/agents/skills/${name}/SKILL.md`;

await test("config edits reject stale diffs and create a review branch without updating the default branch", async (t) => {
  const store = openStore(":memory:");
  const tmp = await mkdtemp(join(tmpdir(), "rig-pr-"));
  const tokenFile = join(tmp, "token");
  await writeFile(tokenFile, "fixture");
  t.after(async () => {
    store.db.close();
    await rm(tmp, { recursive: true, force: true });
  });
  const base = "a".repeat(40);
  const tree = "b".repeat(40);
  const blob = "c".repeat(40);
  const [toFolder, toFile, toNothing] = ["1", "2", "3"].map((digit) => digit.repeat(40));
  const path = "common/agents/AGENTS.md";
  const revision = "d".repeat(40);
  const writes: Array<string> = [];
  let merged = false;
  let rejectWrites = false;
  t.mock.method(globalThis, "fetch", async (input: string, options: RequestInit) => {
    assert.equal(options.redirect, "error");
    const route = new URL(input).pathname.slice("/repos/test/rig".length);
    if (options.method === "POST") {
      writes.push(route);
      if (rejectWrites) {
        return new Response(null, { status: 503 });
      }
    }
    const data = options.body ? JSON.parse(String(options.body)) : null;
    switch (route) {
      case "/commits/main":
        return Response.json({ sha: base, commit: { tree: { sha: tree } } });
      case `/git/trees/${tree}`:
        return Response.json({
          truncated: false,
          tree: [
            ...[path, ".env", skill("one"), skill("one/example"), skill("group/two"), skill("group/two/example")].map((p) => ({ path: p, type: "blob", mode: "100644", sha: blob })),
            // A folder of that name makes no skill of the group.
            { path: skill("group"), type: "tree", mode: "040000", sha: blob },
            // Neither does a link to a folder, but one to a file does.
            { path: skill("linked"), type: "blob", mode: "120000", sha: toFolder },
            { path: "common/agents/skills/linked/two", type: "tree", mode: "040000", sha: blob },
            { path: skill("linked/two"), type: "blob", mode: "100644", sha: blob },
            { path: skill("shared"), type: "blob", mode: "120000", sha: toFile },
            { path: skill("shared/two"), type: "blob", mode: "100644", sha: blob },
            // A slash after a file leads nowhere.
            { path: skill("broken"), type: "blob", mode: "120000", sha: toNothing },
            { path: skill("broken/two"), type: "blob", mode: "100644", sha: blob },
            ...["common", "common/agents", "common/agents/skills", "common/agents/skills/one", "common/agents/skills/linked", "common/agents/skills/shared", "common/agents/skills/broken"].map((p) => ({ path: p, type: "tree", mode: "040000", sha: blob })),
          ],
        });
      case `/git/blobs/${toFolder}`:
        return Response.json({ encoding: "base64", content: Buffer.from("two").toString("base64") });
      case `/git/blobs/${toFile}`:
        return Response.json({ encoding: "base64", content: Buffer.from("../one/SKILL.md").toString("base64") });
      case `/git/blobs/${toNothing}`:
        return Response.json({ encoding: "base64", content: Buffer.from("../one/SKILL.md/").toString("base64") });
      case `/git/blobs/${blob}`:
        return Response.json({ encoding: "base64", content: Buffer.from("before").toString("base64") });
      case "/git/trees":
        assert.equal(data.base_tree, tree);
        assert.equal(data.tree[0].content, "after");
        return Response.json({ sha: revision });
      case "/git/commits":
        assert.deepEqual(data.parents, [base]);
        return Response.json({ sha: revision });
      case "/git/refs":
        assert.match(data.ref, /^refs\/heads\/rig\/agents-/);
        return Response.json({});
      case "/pulls":
      case "/pulls/7":
        return Response.json({
          number: 7,
          html_url: "https://github.com/test/rig/pull/7",
          state: merged ? "closed" : "open",
          merged_at: merged ? "2026-01-01" : null,
          merge_commit_sha: revision,
        });
      default:
        assert.fail(route);
    }
  });
  const repo = Effect.runSync(github(store, { repo: "test/rig", branch: "main", tokenFile }, "http://localhost"));
  const propose = (input: Parameters<typeof repo.propose>[0]) => Effect.runPromise(repo.propose(input));
  assert.deepEqual(
    (await Effect.runPromise(repo.catalog())).files.map((file) => file.path),
    [path, skill("one"), skill("group/two"), skill("linked/two"), skill("broken/two")],
  );
  await assert.rejects(propose({ base: tree, path, text: "after" }), /config changed/);
  await assert.rejects(propose({ base, path: ".env", text: "after" }), /Unknown config/);
  assert.equal(writes.length, 0);
  rejectWrites = true;
  await assert.rejects(propose({ base, path, text: "after" }), /GitHub returned 503/);
  assert.deepEqual(writes.splice(0), ["/git/trees"]);
  rejectWrites = false;
  const change = await propose({ base, path, text: "after" });
  assert.equal(change.merge, null);
  assert.deepEqual(writes, ["/git/trees", "/git/commits", "/git/refs", "/pulls"]);
  merged = true;
  assert.equal((await Effect.runPromise(repo.catalog())).changes[0].merge, revision);
});

await test("the dashboard reads catalog latency and Turnstash totals without forwarding conversations or keys", async (t) => {
  const store = openStore(":memory:");
  t.after(() => store.db.close());
  const tmp = await mkdtemp(join(tmpdir(), "rig-stats-"));
  const tokenFile = join(tmp, "token");
  await writeFile(tokenFile, "fixture-key");
  t.after(() => rm(tmp, { recursive: true, force: true }));
  const url = "http://localhost";
  const id = "15578997-fbcc-4f2c-adaf-3da3868ee9a7";
  const session = "3014cd61-caca-47cb-b3c1-a19ff923da18";
  const version = "a".repeat(32);
  let includeSessions = true;
  let sessionReads = 0;
  let timelineReads = 0;
  let timelineStatus: number | undefined;
  const totals = {
    inputTokens: 10,
    outputTokens: 3,
    cacheReadTokens: 4,
    cacheWriteTokens: 5,
    costUsd: 1.5,
    requests: 2,
  };
  t.mock.method(globalThis, "fetch", async (input: string, options: RequestInit) => {
    assert.equal(new Headers(options.headers).get("Authorization"), "Bearer fixture-key");
    switch (new URL(input).pathname) {
      case "/v1/models":
        return Response.json({ data: [{ id: "local", owned_by: "example" }] });
      case "/api/stats":
        assert.equal(new URL(input).searchParams.get("timeZone"), "Europe/Berlin");
        return Response.json({
          overall: { ...totals, reasoningTokens: 3, unpricedRequests: 0, conversations: 1 },
          generatedAt: "now",
          byModel: [{ ...totals, modelId: "local", route: null }],
          byMachine: [],
          byProject: [{ projectKey: "rig", requests: 2, conversations: 1, costUsd: 1.5, projectPath: "private" }],
          subscriptions: [
            { provider: "codex", plans: ["Plan"], planCosts: [{ currency: "EUR", amount: 2.5 }], apiUsd: 1.5 },
          ],
          topConversations: ["private"],
        });
      case "/api/conversations":
        sessionReads++;
        return includeSessions
          ? Response.json({
              items: [
                {
                  id,
                  conversationKey: session,
                  title: "private",
                  startedAt: "now",
                  endedAt: "now",
                  machineIds: [],
                  provider: "codex",
                  projectKey: null,
                  requestCount: 1,
                  costUsd: 0.4,
                  messageCount: 2,
                },
              ],
            })
          : new Response(null, { status: 503 });
      case "/api/stats/daily":
        return Response.json({ daily: [] });
      case `/api/conversations/${id}/timeline`: {
        const q = new URL(input).searchParams;
        timelineReads++;
        if (timelineStatus) {
          return new Response(null, { status: timelineStatus });
        }
        if (q.has("cursor")) {
          assert.equal(q.get("cursor"), "request:r1");
          assert.equal(q.get("expectedVersion"), version);
          return new Response(null, { status: 409 });
        }
        assert.equal(q.get("limit"), "50");
        return Response.json({
          version,
          nextCursor: "request:r1",
          totalEvents: 2,
          items: [
            {
              kind: "request",
              modelId: "local",
              previousModelId: null,
              toolName: null,
              toolStatus: null,
              timestamp: "now",
              costUsd: 0.4,
              cumulativeCostUsd: 0.4,
              requestId: "private",
              messageKey: "private",
              text: "private",
            },
          ],
        });
      }
      default:
        assert.fail(input);
    }
  });
  const observerTokenFile = join(tmp, "observer");
  await writeFile(observerTokenFile, "observe");
  const integration = sources(store, {
    router: { url: url + "/v1/", keyFile: tokenFile, observerTokenFile },
    turnstash: { url, tokenFile, timeZone: "Europe/Berlin" },
  });
  await Effect.runPromise(integration.refresh);
  const app = createApp({ store, html: "", ...integration, proxySecret: "operator" });
  const headers = { "X-Rig-Hub-Proxy": "operator", "X-Rig-Hub": "operator" };
  const trace = `/api/traces/${id}/timeline`;
  assert.equal((await app.request(trace)).status, 403);
  const page = await app.request(trace, { headers });
  assert.equal(page.status, 200);
  const events = await page.text();
  assert.match(events, /local/);
  assert.doesNotMatch(events, /private/);
  assert.equal((await app.request(trace + "?cursor=request:r1", { headers })).status, 400);
  assert.equal(
    (await app.request(trace + "?cursor=request:r1&expectedVersion=" + version, { headers })).status,
    409,
  );
  for (timelineStatus of [404, 405]) {
    const reads = timelineReads;
    const missing = await app.request(trace, { headers });
    assert.equal(missing.status, 404);
    const reply = await missing.text();
    assert.match(reply, /may lack event timelines/);
    assert.ok(!reply.includes(id));
    assert.equal(timelineReads, reads + 1);
  }
  timelineStatus = 503;
  assert.equal((await app.request(trace, { headers })).status, 502);
  assert.equal(
    (await app.request(`/api/traces/${id.replace("1", "2")}/timeline`, { headers })).status,
    404,
  );
  const call = {
    id: "e".repeat(64),
    provider: "openai",
    model: "local",
    ms: 500,
    failed: false,
    input: 4,
    output: 2,
    cached: 1,
  };
  integration.measurements?.accept({
    records: [
      { ...call, session: sessionKey("codex", session) },
      { ...call, id: "f".repeat(64), session: sessionKey("claude", session) },
    ],
    dropped: 0,
  });
  const traffic = integration.measurements?.snapshot();
  assert.equal(traffic?.sessions.length, 1);
  assert.equal(traffic?.sessions[0].name, id);
  assert.equal(traffic?.sessions[0].count, 1);
  assert.ok(!JSON.stringify(integration.feeds).includes(session));
  assert.equal(integration.feeds.turnstash?.data?.byProject?.[0].requests, 2);
  assert.equal(integration.feeds.turnstash?.data?.subscriptions?.[0].planCosts[0].currency, "EUR");
  assert.equal(integration.feeds.router?.data?.models.length, 1);
  assert.equal(integration.feeds.router?.data?.timings[0].checks, 1);
  assert.equal(integration.feeds.turnstash?.data?.overall.costUsd, 1.5);
  assert.equal(integration.feeds.traces?.data?.sessions[0].requestCount, 1);
  assert.doesNotMatch(JSON.stringify(integration.feeds), /private|fixture-key/);
  includeSessions = false;
  await Effect.runPromise(integration.refresh);
  assert.match(integration.feeds.traces?.error ?? "", /503/);
  assert.equal(sessionReads, 3);
  assert.equal(integration.measurements?.snapshot().sessions.length, 0);
  assert.ok(traffic?.recent.some((c) => c.sessionId === id));
  assert.doesNotMatch(JSON.stringify(traffic), /[0-9a-f]{64}/);
  assert.equal(integration.feeds.turnstash?.data?.overall.costUsd, 1.5);
});

await test("the observer accepts only its own metrics, deduplicates delivery and expires calls", async (t) => {
  const store = openStore(":memory:");
  const tmp = await mkdtemp(join(tmpdir(), "rig-usage-"));
  const file = join(tmp, "observer");
  t.after(async () => {
    store.db.close();
    await rm(tmp, { recursive: true, force: true });
  });
  await writeFile(file, "observe");
  let now = Date.now();
  const measurements = observer(store.db, file, () => now);
  const app = createApp({ store, html: "", proxySecret: "proxy", measurements });
  const record = {
    id: "a".repeat(64),
    provider: "pilot",
    model: "test",
    ms: 220,
    first: 40,
    input: 6,
    output: 4,
    cached: 2,
    failed: false,
  };
  const payload = {
    records: [
      record,
      { ...record, id: "b".repeat(64), first: undefined, ms: 120 },
      { ...record, id: "c".repeat(64), ms: 6000, first: undefined, failed: true, code: 429 },
    ],
    dropped: 3,
  };
  const send = (key: string, data: unknown = payload) =>
    app.request("/api/router/observe", {
      method: "POST",
      headers: { authorization: `Bearer ${key}` },
      body: JSON.stringify(data),
    });
  for (const key of ["proxy", store.issue("worker", "a"), store.issue("submitter", "b")]) {
    assert.equal((await send(key)).status, 401);
  }
  assert.equal((await app.request("/api/sources", { headers: { authorization: "Bearer observe" } })).status, 403);
  assert.equal((await send("observe", { records: [{ ...record, prompt: "private" }], dropped: 0 })).status, 400);
  assert.equal((await send("observe")).status, 204);
  assert.equal((await send("observe")).status, 204);
  const traffic = measurements.snapshot();
  assert.deepEqual(
    [traffic.count, traffic.failed, traffic.p50, traffic.p95, traffic.first, traffic.input, traffic.dropped],
    [3, 1, 120, 220, 40, 12, 3],
  );
  assert.equal(traffic.failures[0].code, 429);
  assert.ok(!JSON.stringify(traffic).includes(record.id));
  const feeds = {
    router: { at: now, data: { models: [{ id: "test" }], auth: true, timings: [] } },
    turnstash: null,
    traces: null,
  };
  assert.equal(routerHealth(feeds, now).state, "Calls not measured");
  assert.equal(routerHealth({ ...feeds, traffic }, now).state, "Some failed");
  assert.equal(routerHealth({ ...feeds, traffic: { ...traffic, count: 100 } }, now).state, "Serving");
  assert.equal(observerWarning(traffic), "3 events dropped since the observer started");
  now += 70_000;
  assert.equal(routerHealth({ ...feeds, traffic }, now).state, "Observer stale");
  now += 3_600_000;
  measurements.expire();
  assert.equal(measurements.snapshot().count, 0);
  assert.equal(store.db.prepare("SELECT count(*) n FROM observations").get()?.n, 0);
  await send("observe", { records: [record], dropped: 1 });
  const serving = measurements.snapshot();
  assert.equal(routerHealth({ ...feeds, traffic: serving }, now).state, "Serving");
  assert.equal(serving.failed, 0);
  assert.equal(observerWarning(serving), "1 event dropped since the observer started");
  await send("observe", { records: [], dropped: 0 });
  assert.equal(observerWarning(measurements.snapshot()), null);
});

const readSources = async (reply: Response) =>
  Schema.decodeUnknownSync(sourcesReply)(JSON.parse(gunzipSync(Buffer.from(await reply.arrayBuffer())).toString()));

await test("the sources reply answers its own tag with 304 until a feed or the observer reports again", async (t) => {
  t.mock.timers.enable({ apis: ["Date"], now: 100 * minute });
  let serving = true;
  t.mock.method(globalThis, "fetch", async () =>
    serving ? Response.json({ data: [{ id: "local" }] }) : new Response(null, { status: 503 }),
  );
  const store = openStore(":memory:");
  const tmp = await mkdtemp(join(tmpdir(), "rig-sources-"));
  t.after(async () => {
    store.db.close();
    await rm(tmp, { recursive: true, force: true });
  });
  const observerTokenFile = join(tmp, "observer");
  await writeFile(observerTokenFile, "observe");
  const integration = sources(store, { router: { url: "http://localhost", observerTokenFile } });
  await Effect.runPromise(integration.refresh);
  const app = createApp({ store, html: "", ...integration, proxySecret: "proxy" });
  const beat = () =>
    app.request("/api/router/observe", {
      method: "POST",
      headers: { authorization: "Bearer observe" },
      body: JSON.stringify({ records: [], dropped: 0 }),
    });
  const proxy = { "X-Rig-Hub-Proxy": "proxy", "Accept-Encoding": "gzip" };
  const get = (headers: Record<string, string> = {}) =>
    app.request("/api/sources", { headers: { ...proxy, "X-Rig-Hub": "operator", ...headers } });
  assert.equal((await beat()).status, 204);
  const first = await get();
  const tag = first.headers.get("ETag") ?? "";
  const held = await readSources(first);
  assert.match(tag, /^W\/"[0-9a-f]+"$/);
  assert.equal(`W/${(await get({ "Accept-Encoding": "identity" })).headers.get("ETag")}`, tag);

  t.mock.timers.tick(5000);
  const unchanged = await get({ "If-None-Match": tag });
  assert.deepEqual([unchanged.status, (await unchanged.arrayBuffer()).byteLength], [304, 0]);
  assert.equal((await app.request("/api/sources", { headers: { ...proxy, "If-None-Match": tag } })).status, 403);

  t.mock.timers.tick(70_000);
  assert.equal((await get({ "If-None-Match": tag })).status, 304);
  assert.equal(routerHealth(held, Date.now()).state, "Observer stale");
  await beat();
  const alive = await get({ "If-None-Match": tag });
  assert.equal(alive.status, 200);
  assert.equal(routerHealth(await readSources(alive), Date.now()).state, "No calls");

  // A check that fails the way the last one did changes only its time.
  serving = false;
  await Effect.runPromise(integration.refresh);
  const failed = (await get()).headers.get("ETag") ?? "";
  t.mock.timers.tick(30_000);
  await Effect.runPromise(integration.refresh);
  const refreshed = await get({ "If-None-Match": failed });
  assert.equal(refreshed.status, 200);
  assert.equal((await readSources(refreshed)).router?.at, Date.now());
});

await test("header files go to the router and Turnstash beside their own tokens, and a replaced file counts at once", async (t) => {
  const store = openStore(":memory:");
  t.after(() => store.db.close());
  const tmp = await mkdtemp(join(tmpdir(), "rig-headers-"));
  t.after(() => rm(tmp, { recursive: true, force: true }));
  const write = async (name: string, value: string) => {
    const path = join(tmp, name);
    await writeFile(path, value + "\n");
    return path;
  };
  const id = await write("id", "fixture-id");
  const routerSecret = await write("router-secret", "router-old");
  const turnstashSecret = await write("turnstash-secret", "turnstash-old");
  const keyFile = await write("key", "router-key");
  const tokenFile = await write("token", "turnstash-key");
  const seen = new Map<string, Headers>();
  t.mock.method(globalThis, "fetch", async (input: string, options: RequestInit) => {
    const { hostname, pathname } = new URL(input);
    seen.set(hostname + pathname, new Headers(options.headers));
    return pathname === "/v1/models" ? Response.json({ data: [] }) : new Response(null, { status: 503 });
  });

  const guarded = sources(store, {
    router: { url: "https://router.example/v1", keyFile, headerFiles: { "X-Proxy-Id": id, "X-Proxy-Secret": routerSecret } },
    turnstash: { url: "https://turnstash.example", tokenFile, headerFiles: { "X-Proxy-Secret": turnstashSecret } },
  });
  await Effect.runPromise(guarded.refresh);
  for (const [path, token, proxyId, secret] of [
    ["router.example/v1/models", "router-key", "fixture-id", "router-old"],
    ["turnstash.example/api/conversations", "turnstash-key", null, "turnstash-old"],
  ] as const) {
    const headers = seen.get(path);
    assert.equal(headers?.get("X-Proxy-Id"), proxyId);
    assert.equal(headers?.get("X-Proxy-Secret"), secret);
    assert.equal(headers?.get("Authorization"), `Bearer ${token}`);
  }

  await write("router-secret", "router-new");
  await Effect.runPromise(guarded.refreshRouter);
  assert.equal(seen.get("router.example/v1/models")?.get("X-Proxy-Secret"), "router-new");
});

await test("the settings refuse a header that is misspelled or would replace the service's own token", () => {
  const decode = Schema.decodeUnknownOption(settings);
  const url = "https://router.example";
  const headerFiles = { "CF-Access-Client-Id": "/a", "CF-Access-Client-Secret": "/b" };
  assert.equal(Option.isSome(decode({ router: { url, headerFiles } })), true);
  for (const refused of [{ "X Proxy": "/a" }, { "X-Proxy:": "/a" }, { "": "/a" }, { Authorization: "/a" }, { "X-Proxy": "" }]) {
    assert.equal(Option.isNone(decode({ router: { url, headerFiles: refused } })), true, JSON.stringify(refused));
  }
});
