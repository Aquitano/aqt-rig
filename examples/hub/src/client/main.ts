import { Command, CommanderError } from "commander";
import { homedir } from "node:os";
import { join } from "node:path";
import { Effect, Schedule, Schema } from "effect";
import { jobDetail, submission, uuid, type JobDetail } from "../contract/index.ts";
import { client, errorText, readConfig, request, type Client } from "./config.ts";
import { capture } from "./git.ts";
import { startWorker } from "./worker.ts";

const decodeSubmission = Schema.decodeUnknownSync(submission);
const jobId = Schema.decodeUnknownSync(uuid);

const program = new Command()
  .name("rig-hub")
  .description("Run named project jobs on your Rig Hub fleet")
  .option(
    "-c, --config <file>",
    "client or worker JSON",
    process.env.RIG_HUB_CONFIG ?? join(homedir(), ".config", "rig-hub", "client.json"),
  )
  .option("--json", "print one JSON result");
const hub = () => client(readConfig(program.opts().config));
const json = () => program.opts().json || process.argv.includes("--json");
const line = (text: string, stream: NodeJS.WriteStream = process.stdout) => stream.write(`${text}\n`);
const print = (value: unknown) => line(JSON.stringify(value));
program.exitOverride();
if (json()) {
  program.configureOutput({ writeErr: () => {} });
}

function display(job: JobDetail) {
  if (json()) {
    print(job);
  } else {
    process.stdout.write(job.log);
    line(`${job.id} · ${job.project} ${job.task} · ${job.state}${job.worker ? " on " + job.worker : ""}`);
    if (job.error) {
      line(job.error, process.stderr);
    }
  }
  if (job.finished !== null && job.state !== "succeeded") {
    process.exitCode = job.exitCode && job.exitCode > 0 ? job.exitCode : 1;
  }
}

function fail(error: unknown) {
  const commander = error instanceof CommanderError;
  process.exitCode = commander ? error.exitCode : 1;
  if (commander && (error.exitCode === 0 || !json())) {
    return;
  }
  if (json()) {
    print({ error: errorText(error) });
  } else {
    line(errorText(error), process.stderr);
  }
}

const action =
  <Args extends ReadonlyArray<unknown>>(command: (...args: Args) => Effect.Effect<unknown, unknown>) =>
  async (...args: Args) => {
    await Effect.runPromise(Effect.suspend(() => command(...args)));
  };

function follow(api: Client, id: string) {
  let log = "";
  return request(api, `/api/jobs/${id}`, jobDetail).pipe(
    Effect.tap((job) =>
      Effect.sync(() => {
        if (!json()) {
          process.stdout.write(job.log.startsWith(log) ? job.log.slice(log.length) : job.log);
        }
        log = job.log;
      }),
    ),
    Effect.repeat({ schedule: Schedule.spaced("900 millis"), until: (job) => job.finished !== null }),
    Effect.map((job) => display(json() ? job : { ...job, log: "" })),
  );
}

program
  .command("worker")
  .description("Collect telemetry and accept jobs until stopped")
  .action(() => {
    const config = readConfig(program.opts().config);
    const stop = startWorker(config, client(config));
    process.once("SIGINT", stop);
    process.once("SIGTERM", stop);
  });
program
  .command("offers")
  .description("List the jobs advertised by each worker")
  .action(
    action(() =>
      request(hub(), "/api/offers", Schema.Json).pipe(
        Effect.map((data) => line(JSON.stringify(data, null, json() ? undefined : 2))),
      ),
    ),
  );
program
  .command("run <project> <task>")
  .description("Submit the current Git commit and tracked changes")
  .option("--repo <path>", "working checkout", ".")
  .option("--include <file...>", "also send these untracked files, relative to the repo root")
  .option("--pin <worker>", "wait for this worker")
  .option("--wait", "stream output and return the job's exit code")
  .option("--dry-run", "show the submission size without sending the job")
  .action(
    action(
      (
        project: string,
        task: string,
        opts: { repo: string; include?: Array<string>; pin?: string; wait?: boolean; dryRun?: boolean },
      ) =>
        Effect.gen(function* () {
          const snapshot = yield* Effect.promise(() => capture(opts.repo, opts.include ?? []));
          const input = decodeSubmission({ project, task, pin: opts.pin, ...snapshot });
          if (opts.dryRun) {
            const patchBytes = Buffer.byteLength(input.patch, "base64");
            return print({ project, task, pin: opts.pin, commit: input.commit, patchBytes });
          }
          const api = hub();
          const job = yield* request(api, "/api/jobs", jobDetail, input);
          if (!opts.wait) {
            return display(job);
          }
          if (!json()) {
            line(`Submitted ${job.id}`, process.stderr);
          }
          yield* follow(api, job.id);
        }),
    ),
  );
program
  .command("status <id>")
  .action(action((id: string) => request(hub(), `/api/jobs/${jobId(id)}`, jobDetail).pipe(Effect.map(display))));
program.command("watch <id>").action(action((id: string) => follow(hub(), jobId(id))));
program
  .command("cancel <id>")
  .action(
    action((id: string) => request(hub(), `/api/jobs/${jobId(id)}/cancel`, jobDetail, {}).pipe(Effect.map(display))),
  );

// The CommonJS bundle cannot use top-level await.
// oxlint-disable-next-line unicorn/prefer-top-level-await
program.parseAsync().catch(fail);
