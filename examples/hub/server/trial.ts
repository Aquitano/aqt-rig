import { once } from "node:events";
import { mkdtemp, readFile, rm, writeFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { fileURLToPath } from "node:url";
import { serve } from "@hono/node-server";
import { client, workerConfig } from "../client/config.ts";
import { git } from "../client/git.ts";
import { startWorker } from "../client/worker.ts";
import { openStore } from "./store.ts";
import { createApp } from "./http.ts";

async function trial(root: string) {
  const repo = join(root, "example");
  await git(root, ["init", "--quiet", "--initial-branch=main", "--template=", repo]);
  await writeFile(join(repo, "message.txt"), "From the commit\n");
  await writeFile(
    join(repo, "message.test.cjs"),
    `const { test } = require("node:test");
const { readFileSync } = require("node:fs");
const assert = require("node:assert/strict");

test("the message is present", () => {
  const message = readFileSync("message.txt", "utf8").trim();
  assert.ok(message);
  console.log(message);
});
`,
  );
  await git(repo, ["add", "message.txt", "message.test.cjs"]);
  await git(repo, [
    "-c",
    "user.name=Rig Hub",
    "-c",
    "user.email=trial@example.org",
    "-c",
    "commit.gpgsign=false",
    "-c",
    `core.hooksPath=${join(root, "no-hooks")}`,
    "commit",
    "-qm",
    "test: add a trial job",
  ]);
  await writeFile(join(repo, "message.txt"), "From the uncommitted patch\n");

  const [html, cli] = await Promise.all(
    ["index.html", "rig-hub.cjs"].map((name) => readFile(new URL(`../dist/${name}`, import.meta.url), "utf8")),
  );
  const store = openStore(":memory:");
  const tokenFile = join(root, "worker.token");
  await writeFile(tokenFile, store.issue("worker", "local-trial"), { mode: 0o600 });
  await writeFile(join(root, "client.token"), store.issue("submitter", "trial-cli"), { mode: 0o600 });
  const app = createApp({ store, html, cli, trial: true });
  const server = serve({ fetch: app.fetch, hostname: "127.0.0.1", port: 0 });
  let stop: ReturnType<typeof startWorker> | undefined;
  try {
    await once(server, "listening");
    const address = server.address();
    if (!address || typeof address === "string") throw new Error("Missing local server address");
    const url = `http://127.0.0.1:${address.port}`;
    const configFile = join(root, "client.json");
    await writeFile(configFile, JSON.stringify({ url, tokenFile: "client.token" }));
    const config = workerConfig.parse({
      url,
      tokenFile,
      volume: root,
      reserveGiB: 0,
      onBattery: true,
      projects: {
        example: {
          repo,
          jobs: {
            test: { command: [process.execPath, "--test", "message.test.cjs"], timeout: 60 },
          },
        },
      },
    });
    stop = startWorker(config, client(config), 1500);
    const executable = fileURLToPath(new URL("../dist/rig-hub.cjs", import.meta.url));
    console.log(`Local trial at ${url}/#forge
After the worker connects, choose Send job and Queue job for the clean commit.
To submit the uncommitted patch in another terminal, run:

node "${executable}" --config "${configFile}" run example test --repo "${repo}" --wait --json

Press Ctrl+C to stop the worker and remove the temporary checkout.`);
    await new Promise<void>((resolve) => {
      process.once("SIGINT", resolve);
      process.once("SIGTERM", resolve);
    });
  } finally {
    await stop?.();
    server.close();
    await once(server, "close");
    store.db.close();
  }
}

const root = await mkdtemp(join(tmpdir(), "rig-hub-trial-"));
try {
  await trial(root);
} finally {
  await rm(root, { force: true, recursive: true });
}
