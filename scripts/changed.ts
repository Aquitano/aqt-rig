import { execFileSync } from "node:child_process";

export const run = (program: string, ...args: string[]) => execFileSync(program, args, { encoding: "utf8", maxBuffer: 1 << 28 });

/** The files that differ from where this branch left the given commit, committed or not. */
export function changedFiles(since: string): string[] {
  const base = run("git", "merge-base", since, "HEAD").trim();
  const files = run("git", "diff", "--name-only", "--no-renames", "-z", base) + run("git", "ls-files", "--others", "--exclude-standard", "-z");
  return files.split("\0").filter((file) => file !== "");
}
