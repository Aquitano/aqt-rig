import { Command, CommanderError } from "commander";
import { homedir } from "node:os";
import { join } from "node:path";
import { setTimeout as pause } from "node:timers/promises";
import { Schema } from "effect";
import { jobDetail, submission, type JobDetail } from "../contract/index.ts";
import { client, readConfig } from "./config.ts";
import { capture } from "./git.ts";
import { startWorker } from "./worker.ts";

const decodeJob = Schema.decodeUnknownSync(jobDetail);
const decodeSubmission = Schema.decodeUnknownSync(submission);
const jobId = Schema.decodeUnknownSync(Schema.String.check(Schema.isUUID()));

const program = new Command()
  .name("rig-hub")
  .description("Run named project jobs on your Rig Hub fleet")
  .option(
    "-c, --config <file>",
    "client or worker JSON",
    process.env.RIG_HUB_CONFIG ?? join(homedir(), ".config", "rig-hub", "client.json"),
  )
  .option("--json", "print one JSON result");
const settings = () => readConfig(program.opts().config);
const json = () => program.opts().json || process.argv.includes("--json");
const print = (value: unknown) => process.stdout.write(JSON.stringify(value) + "\n");
if (json()) program.exitOverride().configureOutput({ writeErr: () => {} });

function display(job: JobDetail) {
  if (json()) print(job);
  else {
    process.stdout.write(job.log);
    console.log(`${job.id} · ${job.project} ${job.task} · ${job.state}${job.worker ? " on " + job.worker : ""}`);
    if (job.error) console.error(job.error);
  }
  if (job.finished !== null && job.state !== "succeeded")
    process.exitCode = job.exitCode && job.exitCode > 0 ? job.exitCode : 1;
}

async function follow(id: string) {
  const api = client(settings());
  let log = "";
  for (;;) {
    const job = decodeJob(await api(`/api/jobs/${id}`));
    if (!json()) process.stdout.write(job.log.startsWith(log) ? job.log.slice(log.length) : job.log);
    log = job.log;
    if (job.finished !== null) {
      display(json() ? job : { ...job, log: "" });
      return;
    }
    await pause(900);
  }
}

program
  .command("worker")
  .description("Collect telemetry and accept jobs until stopped")
  .action(() => {
    const config = settings();
    const stop = startWorker(config, client(config));
    process.once("SIGINT", stop);
    process.once("SIGTERM", stop);
  });
program
  .command("offers")
  .description("List the jobs advertised by each worker")
  .action(async () => {
    const data = await client(settings())("/api/offers");
    if (json()) print(data);
    else console.log(JSON.stringify(data, null, 2));
  });
program
  .command("run <project> <task>")
  .description("Submit the current Git commit and tracked changes")
  .option("--repo <path>", "working checkout", ".")
  .option("--include <file...>", "also send these untracked files, relative to the repo root")
  .option("--pin <worker>", "wait for this worker")
  .option("--wait", "stream output and return the job's exit code")
  .option("--dry-run", "show the submission size without sending the job")
  .action(
    async (
      project: string,
      task: string,
      opts: { repo: string; include?: string[]; pin?: string; wait?: boolean; dryRun?: boolean },
    ) => {
      const input = decodeSubmission({
        project,
        task,
        pin: opts.pin,
        ...(await capture(opts.repo, opts.include ?? [])),
      });
      if (opts.dryRun) {
        const patchBytes = Buffer.byteLength(input.patch, "base64");
        print({ project, task, pin: opts.pin, commit: input.commit, patchBytes });
        return;
      }
      const job = decodeJob(await client(settings())("/api/jobs", input));
      if (!opts.wait) return display(job);
      if (!json()) console.error(`Submitted ${job.id}`);
      await follow(job.id);
    },
  );
program
  .command("status <id>")
  .action(async (id: string) => display(decodeJob(await client(settings())(`/api/jobs/${jobId(id)}`))));
program.command("watch <id>").action(async (id: string) => follow(jobId(id)));
program
  .command("cancel <id>")
  .action(async (id: string) =>
    display(decodeJob(await client(settings())(`/api/jobs/${jobId(id)}/cancel`, {}))),
  );

program.parseAsync().catch((error) => {
  if (error instanceof CommanderError && error.exitCode === 0) return;
  const message = error instanceof Error ? error.message : "The request failed";
  if (json()) print({ error: message });
  else console.error(message);
  process.exitCode = 1;
});
