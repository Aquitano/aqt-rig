import { createAdaptorServer } from "@hono/node-server";
import { spawn } from "node:child_process";
import { randomUUID } from "node:crypto";
import { copyFileSync, mkdirSync, writeFileSync } from "node:fs";
import { createServer } from "node:http";
import { createInterface } from "node:readline";
import { text } from "node:stream/consumers";
import { setTimeout as delay } from "node:timers/promises";
import { Console, Effect } from "effect";
import { createApp } from "./http.ts";
import { assets, attempt, every, HubStore, listen, memoryStore, runMain, serverOptions, StartupError } from "./runtime.ts";
import { sources } from "./sources.ts";

const root = "/run/pilot";
const model = "pilot-model";
const alias = "trial";
const proxyURL = "http://127.0.0.1:8317";
const clientKey = randomUUID();
const keyFile = `${root}/client.key`;
const observerTokenFile = `${root}/observer.key`;

function prepare() {
  writeFileSync(keyFile, clientKey, { mode: 0o600 });
  writeFileSync(observerTokenFile, randomUUID(), { mode: 0o600 });
  mkdirSync(`${root}/plugins`, { recursive: true });
  copyFileSync("/opt/pilot/rig-hub.so", `${root}/plugins/rig-hub.so`);
  writeFileSync(
    `${root}/config.yaml`,
    JSON.stringify({
      "config-version": 8,
      server: { host: "127.0.0.1", port: 8317 },
      management: { "disable-control-panel": true, "disable-auto-update-panel": true },
      access: { "api-keys": [clientKey] },
      oauth: { "auth-dir": `${root}/accounts` },
      "api-keys": {
        "openai-compatibility": [
          {
            name: "pilot",
            "base-url": "http://127.0.0.1:9411/v1",
            keys: [{ "api-key": "local-placeholder" }],
            models: [{ name: model, alias }],
          },
        ],
      },
      plugins: { enabled: true, dir: `${root}/plugins`, configs: { "rig-hub": { enabled: true } } },
    }),
    { mode: 0o600 },
  );
}

const provider = createServer(async (req, res) => {
  const input: { messages: Array<{ content: string }>; stream?: boolean } = JSON.parse(await text(req));
  if (input.messages[0]?.content === "fail") {
    res.writeHead(400, { "Content-Type": "application/json" });
    res.end(JSON.stringify({ error: { message: "Expected pilot rejection", type: "invalid_request_error" } }));
    return;
  }
  const fields = { id: randomUUID(), model, created: Math.floor(Date.now() / 1000) };
  const usage = { prompt_tokens: 12, completion_tokens: 3, total_tokens: 15 };
  const message = { role: "assistant", content: "Local pilot response" };
  if (input.stream) {
    res.writeHead(200, { "Content-Type": "text/event-stream" });
    const event = (delta: Partial<typeof message>, finish_reason: "stop" | null) =>
      `data: ${JSON.stringify({
        ...fields,
        object: "chat.completion.chunk",
        choices: [{ index: 0, delta, finish_reason }],
        usage: finish_reason ? usage : undefined,
      })}\n\n`;
    await delay(35);
    res.write(event(message, null));
    await delay(120);
    res.end(event({}, "stop") + "data: [DONE]\n\n");
  } else {
    await delay(90);
    res.writeHead(200, { "Content-Type": "application/json" });
    res.end(
      JSON.stringify({
        ...fields,
        object: "chat.completion",
        choices: [{ index: 0, message, finish_reason: "stop" }],
        usage,
      }),
    );
  }
});
const pilot = Effect.gen(function* () {
  const store = yield* HubStore;
  yield* attempt("Write the pilot proxy files", prepare);
  yield* listen(provider, { hostname: "127.0.0.1", port: 9411 });
  const { refresh, feeds, measurements } = sources(store, { router: { url: proxyURL, keyFile, observerTokenFile } });
  const proxy = yield* Effect.acquireRelease(
    attempt("Start the pilot proxy", () =>
      spawn("/opt/pilot/cli-proxy-api", ["-config", `${root}/config.yaml`, "-local-model"], {
        cwd: root,
        env: {
          HOME: root,
          TMPDIR: root,
          RIG_HUB_URL: "http://127.0.0.1:8787",
          RIG_HUB_OBSERVER_TOKEN_FILE: observerTokenFile,
        },
        stdio: ["ignore", "pipe", "inherit"],
      }),
    ),
    (child) => Effect.sync(() => child.kill()),
  );
  const exited = Effect.callback<never, StartupError>((resume) => {
    const stopped = () => resume(Effect.fail(new StartupError({ message: "Pilot proxy exited." })));
    if (proxy.exitCode === null) {
      proxy.once("exit", stopped);
    } else {
      stopped();
    }
  });
  const connected = Effect.callback<void>((resume) => {
    createInterface({ input: proxy.stdout }).on("line", (line) => {
      if (line.includes("pluginhost:") || line.startsWith("CLIProxyAPI Version")) {
        process.stdout.write(`${line}\n`);
      }
      if (line.includes("API server started successfully")) {
        resume(Effect.void);
      }
    });
  }).pipe(
    Effect.timeoutOrElse({
      duration: 20_000,
      orElse: () => Effect.fail(new StartupError({ message: "Timed out waiting for the pilot proxy." })),
    }),
  );

  const call = (session: string, mode: "normal" | "stream" | "fail") =>
    Effect.tryPromise(async () => {
      const path = mode === "normal" ? "/v1/responses" : "/v1/chat/completions";
      const input =
        mode === "normal"
          ? { input: [{ role: "user", type: "message", content: [{ type: "input_text", text: "normal" }] }] }
          : { messages: [{ role: "user", content: mode }] };
      const response = await fetch(proxyURL + path, {
        method: "POST",
        headers: { Authorization: "Bearer " + clientKey, "Content-Type": "application/json", session_id: session },
        signal: AbortSignal.timeout(6000),
        body: JSON.stringify({ model: alias, ...input, stream: mode === "stream" }),
      });
      await response.text();
      if (response.status !== (mode === "fail" ? 400 : 200)) {
        throw new Error(`Pilot call returned HTTP ${response.status}`);
      }
    });

  // False while the proxy starts and while a test runs.
  let idle = false;
  const run = Effect.suspend(() => {
    idle = false;
    const session = randomUUID();
    return Effect.forEach(["normal", "stream", "fail"] as const, (mode) => call(session, mode), { discard: true });
  }).pipe(
    Effect.andThen(refresh),
    Effect.andThen(Console.log("CLIProxyAPI pilot completed. Expected two successful calls and one HTTP 400.")),
    Effect.ensuring(
      Effect.sync(() => {
        idle = true;
      }),
    ),
  );

  const { html, cli } = yield* assets;
  const app = createApp({ store, html, cli, pilot: true, measurements, feeds });
  app.post("/api/pilot", async (c) => {
    if (!idle) {
      return c.json({ error: "The proxy is starting or already testing." }, 409);
    }
    await Effect.runPromise(run);
    return c.body(null, 204);
  });
  yield* listen(createAdaptorServer({ fetch: app.fetch, serverOptions }), { hostname: "0.0.0.0", port: 8787 });
  yield* every(30_000, refresh);
  const serving = Effect.gen(function* () {
    yield* connected;
    yield* Effect.catch(run, (error) => Console.error(error));
    return yield* Effect.never;
  });
  return yield* Effect.raceFirst(serving, exited);
});

runMain(pilot.pipe(Effect.scoped, Effect.provide(memoryStore)));
