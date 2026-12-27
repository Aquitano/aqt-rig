import type { JobDetail } from "../contract/index.ts";

const most = 200;

/** A failed job as text for a coding agent: what ran where, how it ended, and the end of its output. */
export function brief(job: JobDetail, { state, system }: { state: string; system?: string }) {
  const lines = job.log.trimEnd().split("\n");
  const shown = lines.slice(-most);
  // The output can hold a fence of its own, and only a longer one keeps it whole.
  const ticks = Math.max(2, ...Array.from(job.log.matchAll(/`{3,}/g), ([run]) => run.length));
  const fence = "`".repeat(ticks + 1);
  const facts = [
    ["Project", job.project],
    ["Job", `${job.task}. Its command is in the worker config${job.worker ? ` on ${job.worker}` : ""}.`],
    ["Commit", job.commit + (job.bytes ? " with uncommitted changes sent along" : "")],
    ["Machine", [job.worker ?? "none", system && `(${system})`].filter(Boolean).join(" ")],
    ["Result", [state, job.exitCode !== null && `exit code ${job.exitCode}`].filter(Boolean).join(", ")],
    ["Error", job.error],
    ["Job ID", job.id],
  ].flatMap(([name, value]) => (value ? [`- ${name}: ${value}`] : []));
  return [
    `The job "${job.task}" of ${job.project} did not succeed. Find the cause and fix it.`,
    "",
    ...facts,
    "",
    lines.length > most ? `Last ${most} lines of the output:` : "Output:",
    "",
    fence,
    shown.join("\n") || "(none)",
    fence,
    "",
  ].join("\n");
}

type Problem = { label: string; code: string; message: string; next?: string; run?: string };

/** A machine's problems as text for a coding agent. */
export function machineBrief(name: string, system: string, problems: ReadonlyArray<Problem>) {
  return [
    `The machine ${name} (${system}) needs attention. Find the cause of each problem and fix it.`,
    "Ask before you delete files, push, restart or upgrade anything, or need more rights. If the aqt-rig skill is installed, it explains the codes.",
    ...problems.flatMap(({ label, code, message, next, run }, i) => [
      "",
      `${i + 1}. ${label} (${code}): ${message}`,
      ...(next ? [`   ${next}`] : []),
      ...(run ? ["", ...run.split("\n").map((line) => `       ${line}`)] : []),
    ]),
    "",
  ].join("\n");
}
