import type { JobDetail } from "../contract/index.ts";

const most = 200;

// How test runners, compilers and shells begin the line that says what went wrong.
const wrong = /(^|\s)(FAIL(ED|URE)?\b|ERROR\b|FATAL\b|not ok\b|[✖✗×]\s|(fatal|panic|error(\[\w+\]| \w+)?|\w*(Error|Exception)):)/;

/** The first line of a job's output that reads like an error. */
export const firstError = (log: string) => log.split("\n").find((line) => wrong.test(line))?.trim();

/** A failed job as text for a coding agent: what ran where, how it ended, and the end of its output. */
export function brief(job: JobDetail, { state, system, passed, notes = [] }: { state: string; system?: string; passed?: boolean; notes?: ReadonlyArray<string> }) {
  const lines = job.log.trimEnd().split("\n");
  const shown = lines.slice(-most);
  // The output can hold a fence of its own, and only a longer one keeps it whole.
  const ticks = shown.flatMap((line) => line.match(/`{3,}/g) ?? []).reduce((longest, run) => Math.max(longest, run.length), 2);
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
    ...(passed ? ["The same commit passed later, so the cause may be random, such as a race, or the machine."] : []),
    ...notes,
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
    "Ask before you delete files, push, restart or upgrade anything, and when you need more rights. If the aqt-rig skill is installed, it explains the codes.",
    ...problems.flatMap(({ label, code, message, next, run }, i) => [
      "",
      `${i + 1}. ${label} (${code}): ${message}`,
      ...(next ? [`   ${next}`] : []),
      ...(run ? ["", ...run.split("\n").map((line) => `       ${line}`)] : []),
    ]),
    "",
  ].join("\n");
}
