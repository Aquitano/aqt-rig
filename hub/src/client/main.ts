import { Command, CommanderError } from "commander";
import { homedir } from "node:os";
import { join } from "node:path";
import { Duration, Effect, Schedule, Schema } from "effect";
import { jobDetail, submission, uuid, type JobDetail } from "../contract/index.ts";
import { client, errorText, HubError, readConfig, request, type Client } from "./config.ts";
import { capture } from "./git.ts";

const decodeSubmission = Schema.decodeUnknownSync(submission);
const jobId = Schema.decodeUnknownSync(uuid);

const program = new Command()
  .name("rig-hub")
  .description("Run named project jobs on your Argus fleet")
  .option(
    "-c, --config <file>",
    "client JSON",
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
    // POSIX keeps only the low byte of an exit status, so 256 would read as success.
    process.exitCode = job.exitCode !== null && job.exitCode > 0 ? job.exitCode % 256 || 1 : 1;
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

// The longest end of `before` that `after` starts with. The prefix function of `after` keeps the search linear, also on
// repetitive output.
function overlap(before: string, after: string) {
  if (after.startsWith(before)) {
    return before.length;
  }
  const border = new Int32Array(after.length);
  for (let i = 1, k = 0; i < after.length; i++) {
    while (k > 0 && after[i] !== after[k]) {
      k = border[k - 1];
    }
    if (after[i] === after[k]) {
      k++;
    }
    border[i] = k;
  }
  let k = 0;
  for (let i = Math.max(0, before.length - after.length); i < before.length; i++) {
    while (k > 0 && (k === after.length || before[i] !== after[k])) {
      k = border[k - 1];
    }
    if (before[i] === after[k]) {
      k++;
    }
  }
  return k;
}

// A hub that restarts, or one poll that times out, must not end the watch of a job that keeps running.
const patiently = Effect.retry({
  while: (error: unknown) =>
    error instanceof HubError && (error.status === undefined || error.status === 429 || error.status >= 500),
  schedule: Schedule.exponential("500 millis").pipe(
    Schedule.modifyDelay(({ duration }) => Effect.succeed(Duration.min(duration, Duration.seconds(5)))),
    Schedule.upTo({ duration: "1 minute" }),
  ),
});

function follow(api: Client, id: string) {
  // With --json only the last request needs the output. The polls send the highest offset a hub accepts and get none.
  let after = json() ? Number.MAX_SAFE_INTEGER : 0;
  let last = "";
  // A hub without logEnd sends all the output it kept every time, and drops its start past 524,288 characters.
  const fresh = (job: JobDetail) => {
    if (job.logEnd === undefined) {
      const known = overlap(last, job.log);
      const missed = last !== "" && known === 0;
      last = job.log;
      return { missed, text: job.log.slice(known) };
    }
    const missed = (job.logStart ?? 0) > after;
    after = job.logEnd;
    return { missed, text: job.log };
  };
  return Effect.suspend(() => request(api, `/api/submit/jobs/${id}?after=${after}`, jobDetail)).pipe(
    patiently,
    Effect.tap((job) =>
      Effect.sync(() => {
        if (json()) {
          return;
        }
        const { missed, text } = fresh(job);
        if (missed) {
          line("[earlier output trimmed]", process.stderr);
        }
        process.stdout.write(text);
      }),
    ),
    Effect.repeat({ schedule: Schedule.spaced("900 millis"), until: (job) => job.finished !== null }),
    Effect.flatMap((job) =>
      json() ? patiently(request(api, `/api/submit/jobs/${id}`, jobDetail)) : Effect.succeed({ ...job, log: "" }),
    ),
    Effect.map(display),
  );
}

program
  .command("offers")
  .description("List the jobs advertised by each worker")
  .action(
    action(() =>
      request(hub(), "/api/submit/offers", Schema.Json).pipe(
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
          const job = yield* request(api, "/api/submit/jobs", jobDetail, input);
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
  .action(
    action((id: string) => request(hub(), `/api/submit/jobs/${jobId(id)}`, jobDetail).pipe(Effect.map(display))),
  );
program.command("watch <id>").action(action((id: string) => follow(hub(), jobId(id))));
program
  .command("cancel <id>")
  .action(
    action((id: string) =>
      request(hub(), `/api/submit/jobs/${jobId(id)}/cancel`, jobDetail, {}).pipe(Effect.map(display)),
    ),
  );

// The CommonJS bundle cannot use top-level await.
// oxlint-disable-next-line unicorn/prefer-top-level-await
program.parseAsync().catch(fail);
