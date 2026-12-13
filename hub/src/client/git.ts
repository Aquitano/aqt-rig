import { execFile } from "node:child_process";
import { copyFile, mkdtemp, rm } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join, resolve } from "node:path";
import { Schema } from "effect";
import { commit, maxPatch } from "../contract/index.ts";

const timeout = 60_000;

function gitBytes(cwd: string, args: Array<string>, index?: string) {
  const env = {
    ...process.env,
    GIT_TERMINAL_PROMPT: "0",
    GIT_LITERAL_PATHSPECS: "1",
    ...(index && { GIT_INDEX_FILE: index }),
  };
  return new Promise<Buffer>((resolve, reject) => {
    execFile(
      "git",
      args,
      { cwd, env, maxBuffer: maxPatch + 1, timeout, windowsHide: true, encoding: "buffer" },
      (error, stdout) => (error ? reject(error) : resolve(stdout)),
    );
  });
}

export async function git(cwd: string, args: Array<string>, index?: string) {
  return new TextDecoder("utf-8", { fatal: true }).decode(await gitBytes(cwd, args, index));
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
      await git(root, ["add", "--", ...names], index);
      patch = await gitBytes(root, diff, index);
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
