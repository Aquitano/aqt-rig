import { mkdtemp, rm, writeFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { fileURLToPath } from "node:url";
import { createAdaptorServer } from "@hono/node-server";
import { Console, Effect } from "effect";
import { client, workerConfig } from "../client/config.ts";
import { git } from "../client/git.ts";
import { startWorker } from "../client/worker.ts";
import { dist } from "./dist.ts";
import { createApp } from "./http.ts";
import { assets, attemptPromise, HubStore, listen, memoryStore, runMain } from "./runtime.ts";

async function checkout(root: string) {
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
  return repo;
}

const trial = Effect.gen(function* () {
  const root = yield* Effect.acquireRelease(
    attemptPromise("Create the temporary checkout", () => mkdtemp(join(tmpdir(), "rig-hub-trial-"))),
    (root) => Effect.promise(() => rm(root, { force: true, recursive: true })),
  );
  const repo = yield* attemptPromise("Prepare the example repository", () => checkout(root));
  const { html, cli } = yield* assets;
  const store = yield* HubStore;
  const tokenFile = join(root, "worker.token");
  const configFile = join(root, "client.json");
  yield* attemptPromise("Write the trial tokens", async () => {
    await writeFile(tokenFile, store.issue("worker", "local-trial"), { mode: 0o600 });
    await writeFile(join(root, "client.token"), store.issue("submitter", "trial-cli"), { mode: 0o600 });
  });
  const app = createApp({ store, html, cli, trial: true });
  const { port } = yield* listen(createAdaptorServer({ fetch: app.fetch }), { hostname: "127.0.0.1", port: 0 });
  const url = `http://127.0.0.1:${port}`;
  yield* attemptPromise("Write the trial client config", () =>
    writeFile(configFile, JSON.stringify({ url, tokenFile: "client.token" })),
  );
  yield* Effect.acquireRelease(
    Effect.sync(() => {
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
      return startWorker(config, client(config), 1500);
    }),
    (stop) => Effect.promise(stop),
  );
  const executable = fileURLToPath(new URL("rig-hub.cjs", dist));
  yield* Console.log(`Local trial at ${url}/#forge
After the worker connects, choose Send job and Queue job for the clean commit.
To submit the uncommitted patch in another terminal, run:

node "${executable}" --config "${configFile}" run example test --repo "${repo}" --wait --json

Press Ctrl+C to stop the worker and remove the temporary checkout.`);
  return yield* Effect.never;
});

runMain(trial.pipe(Effect.scoped, Effect.provide(memoryStore)));
