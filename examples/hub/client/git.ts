import { execFile } from "node:child_process";
import { mkdtemp, rm, writeFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { promisify } from "node:util";
import { commit, maxPatch, type Assignment } from "../contract.ts";
import type { Project } from "./config.ts";

const exec = promisify(execFile);

async function gitBytes(cwd: string, args: string[], signal?: AbortSignal, index?: string) {
  const { stdout } = await exec("git", args, {
    cwd,
    signal,
    maxBuffer: maxPatch + 1,
    timeout: 60_000,
    windowsHide: true,
    encoding: "buffer",
    env: {
      ...process.env,
      GIT_TERMINAL_PROMPT: "0",
      GIT_LITERAL_PATHSPECS: "1",
      ...(index && { GIT_INDEX_FILE: index }),
    },
  });
  return stdout;
}

export async function git(cwd: string, args: string[], signal?: AbortSignal, index?: string) {
  return new TextDecoder("utf-8", { fatal: true }).decode(await gitBytes(cwd, args, signal, index));
}

export async function head(repo: string) {
  return commit.parse((await git(repo, ["rev-parse", "--verify", "HEAD"])).trim());
}

export async function capture(repo: string, include: string[]) {
  const root = (await git(repo, ["rev-parse", "--show-toplevel"])).trimEnd();
  const base = await head(root);
  if (await git(root, ["ls-files", "-u"])) throw new Error("Resolve merge conflicts before submitting a job");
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
  let patch = await gitBytes(root, diff);
  if (include.length) {
    const temp = await mkdtemp(join(tmpdir(), "rig-index-"));
    const index = join(temp, "index");
    try {
      const names = new Set(
        (await git(root, ["ls-files", "-z", "--others", "--exclude-standard", "--", ...include]))
          .split("\0")
          .filter(Boolean),
      );
      for (const path of include) {
        if (!names.has(path))
          throw new Error(`${path} must be an untracked, non-ignored file relative to the repo root`);
      }
      await git(root, ["read-tree", base], undefined, index);
      await git(root, ["add", "--", ...names], undefined, index);
      const extra = await gitBytes(root, ["diff", "--cached", ...diff.slice(1), ...names], undefined, index);
      patch = Buffer.concat([patch, extra]);
    } finally {
      await rm(temp, { recursive: true, force: true });
    }
  }
  if (patch.length > maxPatch) throw new Error("The patch exceeds the 4 MiB limit");
  return { commit: base, patch: patch.toString("base64") };
}

export async function inWorktree<T>(
  project: Project,
  job: Assignment,
  signal: AbortSignal,
  run: (dir: string) => Promise<T>,
) {
  const { repo } = project;
  try {
    await git(repo, ["cat-file", "-e", `${job.commit}^{commit}`], signal);
  } catch {
    signal.throwIfAborted();
    if (!project.fetch)
      throw new Error(
        `Worker lacks ${job.commit}. Fetch it in the worker checkout or enable fetch in the project config.`,
      );
    try {
      await git(repo, ["fetch", "--no-tags", "origin", job.commit], signal);
    } catch {
      signal.throwIfAborted();
      throw new Error(
        `Could not fetch ${job.commit} from origin. Check that the commit is published and accessible on this worker.`,
      );
    }
  }
  const temp = await mkdtemp(join(tmpdir(), "rig-job-"));
  const path = join(temp, "work");
  let added = false;
  try {
    await git(repo, ["worktree", "add", "--detach", path, job.commit], signal);
    added = true;
    if (job.patch) {
      const input = join(temp, "changes.patch");
      await writeFile(input, job.patch, { encoding: "base64", mode: 0o600 });
      await git(path, ["apply", "--binary", "--whitespace=nowarn", input], signal);
    }
    return await run(path);
  } finally {
    try {
      if (!added && signal.aborted) {
        const registered = await git(repo, ["worktree", "list", "--porcelain", "-z"]);
        added = registered.split("\0").includes(`worktree ${path.replaceAll("\\", "/")}`);
      }
      if (added) await git(repo, ["worktree", "remove", "--force", path]);
    } finally {
      await rm(temp, { recursive: true, force: true });
    }
  }
}
