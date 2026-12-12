import { serve } from "@hono/node-server";
import { spawn } from "node:child_process";
import { randomUUID } from "node:crypto";
import { once } from "node:events";
import { copyFileSync, mkdirSync, readFileSync, writeFileSync } from "node:fs";
import { createServer } from "node:http";
import { createInterface } from "node:readline";
import { setTimeout as delay } from "node:timers/promises";
import { createApp } from "./http.ts";
import { sources } from "./sources.ts";
import { openStore } from "./store.ts";

const store = openStore(":memory:");
const root = "/run/pilot";
const model = "pilot-model";
const alias = "trial";
const proxyURL = "http://127.0.0.1:8317";
const clientKey = randomUUID();
const keyFile = `${root}/client.key`;
const observerTokenFile = `${root}/observer.key`;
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

const provider = createServer(async (req, res) => {
  const chunks: Buffer[] = [];
  for await (const chunk of req) chunks.push(chunk);
  const input = JSON.parse(Buffer.concat(chunks).toString()) as {
    messages: { content: string }[];
    stream?: boolean;
  };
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
    const chunk = (delta: object, finish_reason: string | null) =>
      "data: " +
      JSON.stringify({
        ...fields,
        object: "chat.completion.chunk",
        choices: [{ index: 0, delta, finish_reason }],
        ...(finish_reason ? { usage } : {}),
      }) +
      "\n\n";
    await delay(35);
    res.write(chunk(message, null));
    await delay(120);
    res.end(chunk({}, "stop") + "data: [DONE]\n\n");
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
provider.listen(9411, "127.0.0.1");
await once(provider, "listening");

const { refresh, feeds, measurements } = sources(store, { router: { url: proxyURL, keyFile, observerTokenFile } });
const proxy = spawn("/opt/pilot/cli-proxy-api", ["-config", `${root}/config.yaml`, "-local-model"], {
  cwd: root,
  env: {
    HOME: root,
    TMPDIR: root,
    RIG_HUB_URL: "http://127.0.0.1:8787",
    RIG_HUB_OBSERVER_TOKEN_FILE: observerTokenFile,
  },
  stdio: ["ignore", "pipe", "inherit"],
});
let stopped = false;
function stop() {
  stopped = true;
  proxy.kill();
  provider.close();
}
process.once("exit", stop);
proxy.once("exit", () => {
  if (!stopped) {
    console.error("Pilot proxy exited.");
    process.exitCode = 1;
    server.close();
    provider.close();
  }
});

const asset = (name: string) => readFileSync(new URL(`../dist/${name}`, import.meta.url), "utf8");
const app = createApp({
  store,
  html: asset("index.html"),
  cli: asset("rig-hub.cjs"),
  pilot: true,
  measurements,
  feeds,
});
let busy = false;
let connected = false;
async function run() {
  busy = true;
  try {
    const session = randomUUID();
    for (const mode of ["normal", "stream", "fail"]) {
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
      if (response.status !== (mode === "fail" ? 400 : 200))
        throw new Error(`Pilot call returned HTTP ${response.status}`);
    }
    await refresh();
    console.log("CLIProxyAPI pilot completed. Expected two successful calls and one HTTP 400.");
  } finally {
    busy = false;
  }
}
app.post("/api/pilot", async (c) => {
  if (!connected || busy) return c.json({ error: "The proxy is starting or already testing." }, 409);
  await run();
  return c.body(null, 204);
});
const server = serve({ fetch: app.fetch, hostname: "0.0.0.0", port: 8787 });
await once(server, "listening");
const startup = setTimeout(() => {
  console.error("Timed out waiting for the pilot proxy.");
  process.exitCode = 1;
  stop();
  server.close();
}, 20_000);
createInterface({ input: proxy.stdout }).on("line", (line) => {
  if (line.includes("pluginhost:") || line.startsWith("CLIProxyAPI Version")) console.log(line);
  if (!connected && line.includes("API server started successfully")) {
    clearTimeout(startup);
    connected = true;
    void run().catch((error) => console.error(error));
  }
});
setInterval(refresh, 30_000).unref();
for (const signal of ["SIGTERM", "SIGINT"])
  process.once(signal, () => {
    clearTimeout(startup);
    stop();
    server.close();
  });
