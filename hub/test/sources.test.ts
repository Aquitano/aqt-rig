import { strict as assert } from "node:assert";
import { mkdtemp, rm, writeFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { test, type TestContext } from "node:test";
import { setImmediate as turn } from "node:timers/promises";
import { Effect } from "effect";
import { TestClock } from "effect/testing";
import { createApp } from "../src/server/http.ts";
import { every } from "../src/server/runtime.ts";
import { sources } from "../src/server/sources.ts";
import { openStore } from "../src/server/store.ts";

const usage = { inputTokens: 1, outputTokens: 1, cacheReadTokens: 0, cacheWriteTokens: 0, costUsd: 0, requests: 1 };
const overall = { ...usage, reasoningTokens: 0, unpricedRequests: 0, conversations: 1 };
const replies = new Map<string, object>([
  ["/v1/models", { data: [{ id: "local" }] }],
  ["/api/stats", { overall, generatedAt: "now", byModel: [], byMachine: [] }],
  ["/api/stats/daily", { daily: [] }],
  ["/api/conversations", { items: [] }],
]);
const archive = ["/api/stats", "/api/stats/daily", "/api/conversations"];
const operator = { host: "127.0.0.1:8787", "X-Rig-Hub": "operator" };

/** Runs the refresh loops of a hub that links both services, on a clock that moves only when the test waits. */
async function hub(
  t: TestContext,
  body: (hub: {
    integration: ReturnType<typeof sources>;
    store: ReturnType<typeof openStore>;
    /** What a Turnstash route answers from now on instead of its usual reply. */
    broken: Map<string, () => Response | Promise<Response>>;
    /** The seconds at which each request for a route left the hub. */
    asked: (path: string) => Array<number>;
    wait: (seconds: number) => Effect.Effect<void>;
    read: (headers?: Record<string, string>) => Effect.Effect<Response>;
  }) => Effect.Effect<void>,
) {
  const tmp = await mkdtemp(join(tmpdir(), "rig-sources-"));
  const store = openStore(":memory:");
  t.after(async () => {
    store.db.close();
    await rm(tmp, { recursive: true, force: true });
  });
  const tokenFile = join(tmp, "token");
  await writeFile(tokenFile, "fixture-key");
  const program = Effect.gen(function* () {
    const clock = yield* TestClock.testClockWith(Effect.succeed);
    const now = () => clock.currentTimeMillisUnsafe();
    const requests = new Map<string, Array<number>>();
    const broken = new Map<string, () => Response | Promise<Response>>();
    t.mock.method(Date, "now", now);
    t.mock.method(globalThis, "fetch", async (input: string) => {
      const path = new URL(input).pathname;
      requests.set(path, [...(requests.get(path) ?? []), now() / 1000]);
      return broken.get(path)?.() ?? Response.json(replies.get(path));
    });
    const url = "http://localhost";
    const integration = sources(store, {
      router: { url, observerTokenFile: tokenFile },
      turnstash: { url, tokenFile },
    });
    const app = createApp({ store, html: "", ...integration });
    // The replies of the services arrive between two turns of the event loop, not by the clock.
    const settle = Effect.promise(async () => {
      for (let i = 0; i < 20; i++) {
        await turn();
      }
    });
    yield* integration.refresh;
    yield* every(30_000, integration.refreshRouter);
    yield* every(30_000, integration.refreshArchive);
    yield* settle;
    yield* body({
      integration,
      store,
      broken,
      asked: (path) => requests.get(path) ?? [],
      wait: (seconds) =>
        Effect.forEach(
          Array.from({ length: seconds / 5 }),
          () => Effect.andThen(TestClock.adjust("5 seconds"), settle),
          { discard: true },
        ),
      read: (headers = operator) => Effect.promise(async () => app.request("/api/sources", { headers })),
    });
  });
  await Effect.runPromise(program.pipe(Effect.scoped, Effect.provide(TestClock.layer())));
}

await test("a hub nobody looks at checks the router every 30 seconds and Turnstash every 15 minutes", (t) =>
  hub(t, ({ asked, wait }) =>
    Effect.gen(function* () {
      yield* wait(3600);
      assert.deepEqual(asked("/v1/models"), Array.from({ length: 121 }, (_, i) => i * 30));
      for (const path of archive) {
        // Each wait of 15 minutes follows the usual 30 seconds.
        assert.deepEqual(asked(path), [0, 930, 1860, 2790]);
      }
    }),
  ));

await test("Turnstash is asked every 30 seconds while a dashboard polls, and every 15 minutes once it is closed", (t) =>
  hub(t, ({ asked, wait, read }) =>
    Effect.gen(function* () {
      yield* wait(300);
      for (let i = 0; i < 24; i++) {
        yield* read();
        yield* wait(5);
      }
      yield* wait(900);
      for (const path of archive) {
        assert.deepEqual(asked(path), [0, 300, 330, 360, 390, 1320]);
      }
    }),
  ));

await test("dashboards that open at once after a quiet time start one refresh, and none waits for it", (t) =>
  hub(t, ({ asked, broken, wait, read }) =>
    Effect.gen(function* () {
      yield* wait(600);
      broken.set("/api/stats", () => new Promise(() => {}));
      const opened = yield* Effect.all([read(), read(), read()], { concurrency: "unbounded" });
      for (const reply of opened) {
        assert.equal(reply.status, 200);
        const { turnstash } = yield* Effect.promise(() => reply.json());
        assert.equal(turnstash.at, 0);
        assert.equal(turnstash.error, undefined);
      }
      // Turnstash still hangs.
      yield* wait(5);
      const during = yield* read();
      assert.equal((yield* Effect.promise(() => during.json())).turnstash.at, 0);
      for (const path of archive) {
        assert.deepEqual(asked(path), [0, 600]);
      }
    }),
  ));

for (const path of ["/api/stats", "/api/conversations"]) {
  await test(`a failed read of ${path} is repeated every 30 seconds without a reader until it succeeds`, (t) =>
    hub(t, ({ asked, broken, integration, wait }) =>
      Effect.gen(function* () {
        broken.set(path, () => new Response(null, { status: 401 }));
        yield* wait(960);
        assert.match(integration.feeds.turnstash?.error ?? integration.feeds.traces?.error ?? "", /401/);
        broken.delete(path);
        yield* wait(960);
        assert.equal(integration.feeds.turnstash?.error, undefined);
        assert.equal(integration.feeds.traces?.error, undefined);
        assert.deepEqual(asked(path), [0, 930, 960, 990, 1920]);
      }),
    ));
}

await test("a Turnstash without daily totals is not asked more often", (t) =>
  hub(t, ({ asked, broken, integration, wait }) =>
    Effect.gen(function* () {
      broken.set("/api/stats/daily", () => new Response(null, { status: 404 }));
      yield* wait(1800);
      assert.match(integration.feeds.turnstash?.data?.dailyError ?? "", /404/);
      assert.deepEqual(asked("/api/stats"), [0, 930]);
    }),
  ));

await test("calls older than an hour are deleted while nobody looks", (t) =>
  hub(t, ({ integration, store, wait }) =>
    Effect.gen(function* () {
      const call = { provider: "openai", model: "local", ms: 5, failed: false, input: 4, output: 2, cached: 1 };
      const stored = store.db.prepare("SELECT count(*) n FROM observations");
      integration.measurements?.accept({ records: [{ ...call, id: "a".repeat(64) }], dropped: 0 });
      yield* wait(3600);
      assert.equal(stored.get()?.n, 1);
      yield* wait(30);
      assert.equal(stored.get()?.n, 0);
    }),
  ));

await test("a refused request for the readings starts no refresh", (t) =>
  hub(t, ({ asked, wait, read }) =>
    Effect.gen(function* () {
      yield* wait(600);
      assert.equal((yield* read({ host: "127.0.0.1:8787" })).status, 403);
      assert.equal((yield* read({ ...operator, host: "example.com" })).status, 403);
      yield* wait(60);
      assert.deepEqual(asked("/api/stats"), [0]);
      yield* read();
      yield* wait(5);
      assert.deepEqual(asked("/api/stats"), [0, 600 + 60]);
    }),
  ));
