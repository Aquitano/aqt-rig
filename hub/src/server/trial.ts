import { spawn, type ChildProcess } from "node:child_process";
import { mkdtemp, rm, writeFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { fileURLToPath } from "node:url";
import { createAdaptorServer } from "@hono/node-server";
import { Config, Console, Effect } from "effect";
import { git } from "../client/git.ts";
import { dist } from "./dist.ts";
import { createApp } from "./http.ts";
import { assets, attemptPromise, HubStore, listen, memoryStore, runMain, serverOptions, StartupError } from "./runtime.ts";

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
    "user.name=Argus",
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

const startWorker = (executable: string, configFile: string) =>
  Effect.acquireRelease(
    Effect.callback<ChildProcess, StartupError>((resume) => {
      const child = spawn(executable, ["--config", configFile, "run"], { stdio: ["ignore", "inherit", "inherit"] });
      child.once("spawn", () => resume(Effect.succeed(child)));
      child.once("error", (cause) =>
        resume(
          Effect.fail(
            new StartupError({
              message:
                "code" in cause && cause.code === "ENOENT"
                  ? `Could not find ${executable}: set ARGUS_WORKER to an argus-worker executable or put argus-worker on PATH.`
                  : `Start the local worker: ${cause.message}`,
            }),
          ),
        ),
      );
    }),
    (child) =>
      Effect.callback<void>((resume) => {
        if (child.exitCode !== null || child.signalCode !== null) {
          return resume(Effect.void);
        }
        child.once("exit", () => resume(Effect.void));
        child.kill();
      }),
  );

const exited = (child: ChildProcess) =>
  Effect.callback<never, StartupError>((resume) => {
    const stopped = () =>
      resume(Effect.fail(new StartupError({ message: `The local worker exited with ${child.exitCode ?? child.signalCode}.` })));
    if (child.exitCode === null && child.signalCode === null) {
      child.once("exit", stopped);
    } else {
      stopped();
    }
  });

const trial = Effect.gen(function* () {
  const root = yield* Effect.acquireRelease(
    attemptPromise("Create the temporary checkout", () => mkdtemp(join(tmpdir(), "rig-hub-trial-"))),
    (root) => Effect.promise(() => rm(root, { force: true, recursive: true })),
  );
  const repo = yield* attemptPromise("Prepare the example repository", () => checkout(root));
  const { html, cli } = yield* assets;
  const store = yield* HubStore;
  const tokenFile = join(root, "worker.token");
  const workerFile = join(root, "worker.json");
  const configFile = join(root, "client.json");
  yield* attemptPromise("Write the trial tokens", async () => {
    await writeFile(tokenFile, store.issue("worker", "local-trial"), { mode: 0o600 });
    store.approve("local-trial", "example", true);
    await writeFile(join(root, "client.token"), store.issue("submitter", "trial-cli"), { mode: 0o600 });
  });
  const app = createApp({ store, html, cli, trial: true });
  const { port } = yield* listen(createAdaptorServer({ fetch: app.fetch, serverOptions }), { hostname: "127.0.0.1", port: 0 });
  const url = `http://127.0.0.1:${port}`;
  yield* attemptPromise("Write the trial client config", () =>
    writeFile(configFile, JSON.stringify({ url, tokenFile: "client.token" })),
  );
  yield* attemptPromise("Write the trial worker config", () =>
    writeFile(
      workerFile,
      JSON.stringify({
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
      }),
    ),
  );
  const worker = yield* startWorker(
    yield* Config.NonEmptyString("ARGUS_WORKER").pipe(Config.withDefault("argus-worker")),
    workerFile,
  );
  const executable = fileURLToPath(new URL("rig-hub.cjs", dist));
  yield* Console.log(`Local trial at ${url}/#/forge
When Forge shows "1 job to choose from", click "Send job". In the dialog, click "Send job" again to test the clean commit.
To submit the uncommitted patch in another terminal, run:

node "${executable}" --config "${configFile}" run example test --repo "${repo}" --wait --json

Press Ctrl+C to stop the worker and remove the temporary checkout.`);
  return yield* exited(worker);
});

runMain(trial.pipe(Effect.scoped, Effect.provide(memoryStore)));
