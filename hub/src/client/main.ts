import { Command, CommanderError } from "commander";
import { homedir } from "node:os";
import { join } from "node:path";
import { Duration, Effect, Schedule, Schema } from "effect";
import { jobDetail, runners, submission, uuid, type JobDetail } from "../contract/index.ts";
import { client, errorText, HubError, readConfig, request, type Client } from "./config.ts";
import { capture } from "./git.ts";
import { planUpgrade, type UpgradeTask } from "./upgrade.ts";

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

function follow(api: Client, id: string, render = true) {
  let after = 0;
  let last = "";
  // A hub without logEnd sends all the output it kept every time, and drops its start past 524,288 characters.
  const fresh = (job: JobDetail) => {
    if (job.logEnd === undefined) {
      if (json()) {
        return { missed: false, text: "" };
      }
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
        const { missed, text } = fresh(job);
        if (render && !json()) {
          if (missed) {
            line("[earlier output trimmed]", process.stderr);
          }
          process.stdout.write(text);
        }
      }),
    ),
    Effect.repeat({ schedule: Schedule.spaced("900 millis"), until: (job) => job.finished !== null }),
    Effect.flatMap((job) =>
      json() || !render ? patiently(request(api, `/api/submit/jobs/${id}`, jobDetail)) : Effect.succeed({ ...job, log: "" }),
    ),
    Effect.map((job) => {
      if (render) {
        display(job);
      }
      return job;
    }),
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
  .command("upgrade [project]")
  .description("Plan and roll out named Rig upgrade jobs across ready Argus workers")
  .option("--rig", "run the self-upgrade job before syncing")
  .option("--sync", "run the sync job to apply committed config and Argus changes")
  .option("--argus", "alias for --sync when rolling out Argus worker changes")
  .option("--tools", "run the upgrade job for Mise and Homebrew tools")
  .option("--all", "run rig, sync and tools in that order")
  .option("--task <name...>", "run an additional named job")
  .option("--rig-task <name>", "name of the self-upgrade job", "self-upgrade")
  .option("--sync-task <name>", "name of the sync job", "sync")
  .option("--tools-task <name>", "name of the tools job", "upgrade")
  .option("--pin <worker...>", "limit the rollout to these worker IDs")
  .option("--dry-run", "show the selected workers and revisions without queuing jobs")
  .option("--no-wait", "queue jobs without waiting for completion")
  .action(
    action(
      (
        project: string | undefined,
        opts: {
          rig?: boolean;
          sync?: boolean;
          argus?: boolean;
          tools?: boolean;
          all?: boolean;
          task?: Array<string>;
          rigTask: string;
          syncTask: string;
          toolsTask: string;
          pin?: Array<string>;
          dryRun?: boolean;
          wait?: boolean;
        },
      ) =>
        Effect.gen(function* () {
          const selected = project ?? "aqt-rig";
          const wait = opts.wait !== false;
          const tasks: Array<UpgradeTask> = [];
          if (opts.all || opts.rig) {
            tasks.push({ phase: "rig", task: opts.rigTask });
          }
          if (opts.all || opts.sync || opts.argus) {
            tasks.push({ phase: "sync", task: opts.syncTask });
          }
          if (opts.all || opts.tools) {
            tasks.push({ phase: "tools", task: opts.toolsTask });
          }
          for (const task of opts.task ?? []) {
            tasks.push({ phase: "task", task });
          }
          if (tasks.length === 0) {
            throw new Error("choose --all, --rig, --sync, --tools or --task <name>");
          }
          const api = hub();
          const planned = planUpgrade(yield* request(api, "/api/submit/offers", runners), {
            project: selected,
            tasks,
            pins: opts.pin ?? [],
          });
          if (opts.dryRun) {
            return print({ project: selected, jobs: planned });
          }
          const jobs: Array<{ phase: string; worker: string; id: string; state: JobDetail["state"] }> = [];
          for (const item of planned) {
            const job = yield* request(api, "/api/submit/jobs", jobDetail, {
              project: item.project,
              task: item.task,
              commit: item.commit,
              patch: "",
              pin: item.worker,
            });
            if (!json()) {
              line(`${item.phase} · ${item.worker} · ${item.project}/${item.task} · ${job.id}`);
            }
            const final = wait ? yield* follow(api, job.id, !json()) : job;
            jobs.push({ phase: item.phase, worker: item.worker, id: final.id, state: final.state });
            if (wait && final.state !== "succeeded") {
              throw new Error(`${item.phase} on ${item.worker} ended ${final.state}`);
            }
          }
          if (json()) {
            return print({ project: selected, jobs });
          }
          line(`${wait ? "Completed" : "Queued"} ${jobs.length} upgrade job${jobs.length === 1 ? "" : "s"}.`);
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
