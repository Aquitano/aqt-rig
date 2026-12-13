import { spawn } from "node:child_process";
import { accessSync, constants } from "node:fs";
import { delimiter, join } from "node:path";
import { Console, Deferred, Effect, Fiber, Schedule, Schema } from "effect";
import { maxLog, type Assignment, type Completion } from "../contract/index.ts";
import { errorText, redeliver, request, type Client, type WorkerConfig } from "./config.ts";
import { inWorktree } from "./git.ts";
import { ownTree, signalTree } from "./process.ts";

class ProcessError extends Schema.TaggedError<ProcessError>()("Job.ProcessFailed", { message: Schema.String }) {}

function queued(command: ReadonlyArray<string>) {
  if (command[0] === "q") {
    return command;
  }
  for (const dir of (process.env.PATH ?? "").split(delimiter)) {
    if (!dir) {
      continue;
    }
    const q = join(dir, process.platform === "win32" ? "q.exe" : "q");
    try {
      accessSync(q, constants.X_OK);
      return [q, ...command];
    } catch {
      continue;
    }
  }
  return command;
}

const allowed =
  /^(PATH|HOME|USER|LANG|SHELL|TMP|TEMP|TMPDIR|USERPROFILE|APPDATA|LOCALAPPDATA|SYSTEMROOT|COMSPEC|PATHEXT|PROGRAMFILES|WINDIR|HOMEDRIVE|HOMEPATH)$/i;

/** Interrupting this effect kills the whole process tree and waits until it is gone. */
const execute = (cwd: string, command: ReadonlyArray<string>, log: (data: string) => void) =>
  Effect.callback<number, ProcessError>((resume) => {
    const [bin, ...args] = queued(command);
    const env = Object.fromEntries(Object.entries(process.env).filter(([key]) => allowed.test(key)));
    const failed = (cause: unknown) => resume(Effect.fail(new ProcessError({ message: errorText(cause) })));
    let child;
    try {
      child = spawn(bin, args, {
        cwd,
        env: { ...env, CI: "true", Q_TIMEOUT: "600", GIT_TERMINAL_PROMPT: "0" },
        stdio: ["ignore", "pipe", "pipe"],
        ...ownTree,
      });
    } catch (error) {
      return failed(error);
    }
    child.stdout.setEncoding("utf8").on("data", log);
    child.stderr.setEncoding("utf8").on("data", log);
    child.once("error", failed);
    child.once("close", (code) => resume(Effect.succeed(code ?? -1)));
    return Effect.callback<void>((gone) => {
      if (child.pid === undefined) {
        return gone(Effect.void);
      }
      child.once("close", () => gone(Effect.void));
      signalTree(child, "SIGKILL");
    });
  });

const outputReply = Schema.Struct({ cancel: Schema.Boolean });

/** The log of one job: what the command wrote, cut into numbered parts the hub accepts more than once. */
function output(api: Client, path: string, cancel: Deferred.Deferred<void>) {
  let pending = "";
  let part = "";
  let sequence = 1;
  const send = (publishing: boolean) =>
    Effect.gen(function* () {
      if (!part && !pending && !publishing) {
        return;
      }
      if (!part) {
        part = pending.slice(0, 60_000);
        pending = pending.slice(part.length);
      }
      const { cancel: stop } = yield* request(api, path, outputReply, { log: part, publishing, sequence });
      part = "";
      sequence++;
      if (stop) {
        Deferred.doneUnsafe(cancel, Effect.void);
      }
    }).pipe(Effect.uninterruptible);
  return {
    write(data: string) {
      pending = (pending + data.replaceAll("\0", "")).slice(-maxLog);
    },
    stream: send(false).pipe(
      Effect.catch((error) => Console.error(error.message)),
      Effect.repeat(Schedule.spaced("400 millis")),
    ),
    finish: send(true).pipe(
      Effect.retry(redeliver(4)),
      Effect.repeat({ while: () => pending !== "" }),
    ),
  };
}

const stopped = (state: "failed" | "cancelled" | "timed-out", error: string): Completion => ({
  state,
  exitCode: -1,
  error: error.slice(0, 4096),
});

/**
 * Runs one assignment and reports it. Completing `cancel` stops the command; the log and the
 * result are still delivered. It fails only when the hub did not take the result.
 */
export const perform = (config: WorkerConfig, api: Client, job: Assignment, cancel: Deferred.Deferred<void>) =>
  Effect.gen(function* () {
    const project = config.projects[job.project];
    const recipe = project?.jobs[job.task];
    const path = `/api/worker/${job.id}`;
    const log = output(api, `${path}/output`, cancel);
    const stream = yield* Effect.forkChild(log.stream);
    const result = yield* !recipe
      ? Effect.succeed(stopped("failed", "Job is not configured on this worker"))
      : inWorktree(project, job, (cwd) => {
          log.write(`${job.project} · ${job.task} · ${job.commit.slice(0, 10)}\n`);
          return execute(cwd, recipe.command, log.write);
        }).pipe(
          Effect.map(
            (exitCode): Completion => ({ exitCode, state: exitCode === 0 ? "succeeded" : "failed", error: null }),
          ),
          Effect.catch((error) => Effect.succeed(stopped("failed", error.message))),
          Effect.timeoutOrElse({
            duration: recipe.timeout * 1000,
            orElse: () => Effect.succeed(stopped("timed-out", `Timed out after ${recipe.timeout} s`)),
          }),
          Effect.raceFirst(Deferred.await(cancel).pipe(Effect.as(stopped("cancelled", "Cancelled")))),
        );
    yield* Fiber.interrupt(stream);
    const complete = yield* log.finish.pipe(
      Effect.as(true),
      Effect.catch((error) => Console.error(`Job ${job.id} output: ${error.message}`).pipe(Effect.as(false))),
    );
    const note = "Output is incomplete: the worker could not deliver the end of the log.";
    yield* request(
      api,
      `${path}/finish`,
      Schema.Unknown,
      complete ? result : { ...result, error: [result.error, note].filter(Boolean).join("\n").slice(-4096) },
    ).pipe(Effect.retry(redeliver(4)));
  });
