import { execFile, spawn } from "node:child_process";
import { copyFile, mkdir, mkdtemp, realpath, rm, writeFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join, resolve } from "node:path";
import { Effect, Schema } from "effect";
import { commit, maxPatch, type Assignment } from "../contract/index.ts";
import { errorText, type Project } from "./config.ts";
import { ownTree, signalTree, windows } from "./process.ts";

const killAfter = 5000;

const timeout = 60_000;

/**
 * Runs Git in a process tree of its own and settles only after Git has exited and its pipes are
 * closed. An abort or the timeout asks the tree to stop, so Git can remove what it was creating,
 * and kills it after `killAfter`. Once Git has exited, nothing it started may keep running, a filter
 * for one, because the caller goes on to remove the folder that process writes into.
 */
function stoppableGit(cwd: string, args: Array<string>, env: NodeJS.ProcessEnv, signal: AbortSignal) {
  return new Promise<Buffer>((resolve, reject) => {
    if (signal.aborted) {
      return reject(signal.reason);
    }
    const child = spawn("git", args, { cwd, env, stdio: ["ignore", "pipe", "pipe"], ...ownTree });
    const stdout: Array<Buffer> = [];
    let size = 0;
    let stderr = "";
    let failure: Error | undefined;
    let running = true;
    let kill: NodeJS.Timeout | undefined;
    const stop = (cause?: Error) => {
      failure ??= cause;
      if (!running || kill) {
        return;
      }
      signalTree(child, "SIGTERM");
      kill = setTimeout(() => signalTree(child, "SIGKILL"), killAfter);
    };
    const abort = () => stop();
    const deadline = setTimeout(() => stop(new Error(`git ${args[0]} timed out`)), timeout);
    const settle = () => {
      running = false;
      clearTimeout(kill);
      clearTimeout(deadline);
      signal.removeEventListener("abort", abort);
    };
    signal.addEventListener("abort", abort, { once: true });
    child.stdout.on("data", (chunk: Buffer) => {
      size += chunk.length;
      if (size > maxPatch) {
        stop(new Error(`git ${args[0]} wrote more than ${maxPatch} bytes`));
      } else {
        stdout.push(chunk);
      }
    });
    child.stderr.setEncoding("utf8").on("data", (text: string) => {
      stderr = (stderr + text).slice(-4096);
    });
    child.once("error", (cause) => {
      settle();
      reject(cause);
    });
    child.once("exit", () => {
      running = false;
      clearTimeout(kill);
      // Windows offers no way to find what Git started once Git is gone.
      if (!windows) {
        signalTree(child, "SIGKILL");
      }
    });
    child.once("close", (code, ended) => {
      settle();
      if (signal.aborted) {
        reject(signal.reason);
      } else if (failure) {
        reject(failure);
      } else if (code !== 0) {
        reject(new Error(`Command failed: git ${args.join(" ")}\n${stderr || (ended ?? code)}`));
      } else {
        resolve(Buffer.concat(stdout));
      }
    });
  });
}

function gitBytes(cwd: string, args: Array<string>, signal?: AbortSignal, index?: string) {
  const env = {
    ...process.env,
    GIT_TERMINAL_PROMPT: "0",
    GIT_LITERAL_PATHSPECS: "1",
    ...(index && { GIT_INDEX_FILE: index }),
  };
  if (signal) {
    return stoppableGit(cwd, args, env, signal);
  }
  return new Promise<Buffer>((resolve, reject) => {
    execFile(
      "git",
      args,
      { cwd, env, maxBuffer: maxPatch + 1, timeout, windowsHide: true, encoding: "buffer" },
      (error, stdout) => (error ? reject(error) : resolve(stdout)),
    );
  });
}

export async function git(cwd: string, args: Array<string>, signal?: AbortSignal, index?: string) {
  return new TextDecoder("utf-8", { fatal: true }).decode(await gitBytes(cwd, args, signal, index));
}

const decodeCommit = Schema.decodeUnknownSync(commit);

export async function head(repo: string) {
  return decodeCommit((await git(repo, ["rev-parse", "--verify", "HEAD"])).trim());
}

export async function capture(repo: string, include: Array<string>) {
  const root = (await git(repo, ["rev-parse", "--show-toplevel"])).trimEnd();
  const base = await head(root);
  if (await git(root, ["ls-files", "-u"])) {
    throw new Error("Resolve merge conflicts before submitting a job");
  }
  const diff = [
    "diff",
    "--binary",
    "--full-index",
    "--no-color",
    "--no-ext-diff",
    "--no-textconv",
    "--src-prefix=a/",
    "--dst-prefix=b/",
    base,
    "--",
  ];
  let patch: Buffer;
  if (include.length) {
    const names = new Set(
      (await git(root, ["ls-files", "-z", "--others", "--exclude-standard", "--", ...include]))
        .split("\0")
        .filter(Boolean),
    );
    for (const path of include) {
      if (!names.has(path)) {
        throw new Error(`${path} must be an untracked, non-ignored file relative to the repo root`);
      }
    }
    const temp = await mkdtemp(join(tmpdir(), "rig-index-"));
    const index = join(temp, "index");
    try {
      // A copy of the caller's index keeps staged files in the diff and makes a file that was
      // removed from the index and written again one change instead of a deletion plus an addition.
      await copyFile(resolve(root, (await git(root, ["rev-parse", "--git-path", "index"])).trimEnd()), index);
      await git(root, ["add", "--", ...names], undefined, index);
      patch = await gitBytes(root, diff, undefined, index);
    } finally {
      await rm(temp, { recursive: true, force: true });
    }
  } else {
    patch = await gitBytes(root, diff);
  }
  if (patch.length > maxPatch) {
    throw new Error("The patch exceeds the 4 MiB limit");
  }
  return { commit: base, patch: patch.toString("base64") };
}

export class GitError extends Schema.TaggedError<GitError>()("Git.CommandFailed", { message: Schema.String }) {}

/** Interrupting this effect aborts `run` and waits until its promise has settled. */
const attempt = <A>(run: (signal: AbortSignal) => Promise<A>) =>
  Effect.callback<A, GitError>((resume) => {
    const abort = new AbortController();
    const settled = Promise.resolve()
      .then(() => run(abort.signal))
      .then(
        (value) => resume(Effect.succeed(value)),
        (error) => resume(Effect.fail(new GitError({ message: errorText(error) }))),
      );
    return Effect.promise(() => {
      abort.abort();
      return settled;
    });
  });

export const inWorktree = <A, E>(project: Project, job: Assignment, use: (dir: string) => Effect.Effect<A, E>) =>
  Effect.gen(function* () {
    const { repo } = project;
    yield* attempt((signal) => git(repo, ["cat-file", "-e", `${job.commit}^{commit}`], signal)).pipe(
      Effect.catch(() =>
        project.fetch
          ? attempt((signal) => git(repo, ["fetch", "--no-tags", "origin", job.commit], signal)).pipe(
              Effect.mapError(
                () =>
                  new GitError({
                    message: `Could not fetch ${job.commit} from origin. Check that the commit is published and accessible on this worker.`,
                  }),
              ),
            )
          : Effect.fail(
              new GitError({
                message: `Worker lacks ${job.commit}. Fetch it in the worker checkout or enable fetch in the project config.`,
              }),
            ),
      ),
    );
    let added = false;
    return yield* Effect.acquireUseRelease(
      // Git lists worktrees by their real path, which is what the release compares against.
      attempt(async () => realpath(await mkdtemp(join(tmpdir(), "rig-job-")))),
      (temp) =>
        Effect.gen(function* () {
          const path = join(temp, "work");
          const hooks = join(temp, "hooks");
          yield* attempt(() => mkdir(hooks));
          // A hook could leave a process behind that writes into the worktree after Git has exited,
          // and Windows cannot find such a process to end it. The job gets the commit and the patch only.
          const noHooks = `core.hooksPath=${hooks.replaceAll("\\", "/")}`;
          yield* attempt((signal) =>
            git(repo, ["-c", noHooks, "worktree", "add", "--detach", path, job.commit], signal),
          );
          added = true;
          if (job.patch) {
            const input = join(temp, "changes.patch");
            yield* attempt(() => writeFile(input, job.patch, { encoding: "base64", mode: 0o600 }));
            yield* attempt((signal) => git(path, ["apply", "--binary", "--whitespace=nowarn", input], signal));
          }
          return yield* use(path);
        }),
      (temp) =>
        attempt(async () => {
          const path = join(temp, "work");
          try {
            // Git refuses to remove a worktree it was stopped while creating, but not one whose folder is gone.
            await rm(temp, { recursive: true, force: true });
          } finally {
            // An interrupted `worktree add` may already have registered the worktree.
            added ||= (await git(repo, ["worktree", "list", "--porcelain", "-z"]))
              .split("\0")
              .includes(`worktree ${path.replaceAll("\\", "/")}`);
            if (added) {
              await git(repo, ["worktree", "remove", "--force", "--force", path]);
            }
          }
        }),
    );
  });
