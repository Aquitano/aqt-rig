import type { Finding, Job } from "../../contract";
import type { Device } from "../../domain/fleet";
import { routerHealth } from "../../domain/traffic";
import { failures, overtakenBy, passedBefore, rerunOf, takers } from "../../domain/work";
import { useHub, useDismissed, useSession, type MachineFinding } from "../hub";
import { Anvil, Bars, Clock, Network, type Icon } from "../ui/icons";
import { again } from "./forge/jobs";
import { cause, memoryWarning, presentation } from "./findings";
import { ago, seen } from "./shared";
import { jobStates } from "./words";

export type Issue = {
  key: string;
  severity: Finding["severity"];
  icon: Icon;
  machine?: Device;
  who: string;
  label: string;
  message: string;
  since?: number;
  /** The finding it stands for, which knows its own age. */
  finding?: Finding;
  /** Stands for the age where nobody knows since when. */
  age?: string;
  /** The machine or job it opens. */
  opens?: string;
  /** Its output says what went wrong. */
  failed?: boolean;
  /** It no longer asks, and stays only until the mouse leaves the list. */
  over?: boolean;
  /** It opens another view instead of a panel over this one. */
  leaves?: boolean;
  go: () => void;
};

/** What needs the operator: each machine under its most severe finding, then failed jobs nobody dismissed, then what the page itself sees in the readings and the queue. */
export function useIssues(): Array<Issue> {
  const { open, visit, setJobId, devices, findings, sources, now, jobs, workload } = useHub();
  const dismissed = useDismissed();
  const unoffered = jobs.filter((job) => job.state === "queued" && !takers(job, workload.workers).length);
  // The hub sends only the newest queued jobs of a long queue.
  const more = workload.queued > jobs.filter((job) => job.state === "queued").length ? "+" : "";
  const reasons = [
    ...new Set(
      unoffered.map(({ project, task, pin }) =>
        pin ? `${project} · ${task} is pinned to ${pin}, which does not offer it.` : `No machine offers ${project} · ${task}.`,
      ),
    ),
  ];
  const health = routerHealth(sources, now);
  const { traffic } = sources;
  const routerIssue =
    sources.router?.error ??
    (health.tone === "amber"
      ? traffic?.failed && health.state === "Some failed"
        ? `${traffic.failed} of ${traffic.count} calls failed`
        : health.state
      : null);
  const services = [
    { name: "CLIProxyAPI", issue: routerIssue, icon: Network, page: "Router", at: sources.router?.at },
    { name: "Observer", issue: traffic?.dropped && `${traffic.dropped} events dropped`, icon: Network, page: "Router", at: traffic?.seen },
    { name: "Turnstash", issue: sources.turnstash?.error, icon: Bars, page: "Tokens", at: sources.turnstash?.at },
    { name: "Traces", issue: sources.traces?.error, icon: Network, page: "Traces", at: sources.traces?.at },
  ] as const;
  const since = (job: Job) => {
    const run = rerunOf(job, jobs);
    const pass = overtakenBy(job, jobs);
    const before = passedBefore(job, jobs);
    return run ? again(run, now) : pass ? `Commit ${pass.commit.slice(0, 8)} passed ${ago(now, pass.finished)}.` : before ? `The same commit passed before on ${before.worker}.` : "";
  };
  const byMachine = Map.groupBy(findings, (f) => f.id);
  const issues: Array<Issue> = [
    ...Array.from(byMachine, ([id, [top, ...rest]]: [string, Array<MachineFinding>]) => {
      const machine = devices.find((m) => m.name === id);
      return {
        key: id,
        severity: top.severity,
        icon: presentation(top).icon,
        machine,
        opens: id,
        who: id,
        label: presentation(top).label,
        message: [cause(top), rest.length && `Also: ${rest.map((f) => presentation(f).label.toLowerCase()).join(", ")}.`]
          .filter(Boolean)
          .join(" "),
        finding: top,
        go: () => machine && open(machine),
      };
    }),
    ...failures(jobs, dismissed, now).map(({ job, times }) => ({
      key: `failed ${job.project} ${job.task}`,
      severity: overtakenBy(job, jobs) ? ("attention" as const) : ("failing" as const),
      icon: Anvil,
      who: `${job.project} · ${job.task}`,
      label: times > 1 ? `Failed ${times} times` : jobStates[job.state].label,
      message: [(job.error ?? `Exit code ${job.exitCode ?? "unknown"} on ${job.worker ?? "no machine"}`).replace(/\.?$/, "."), since(job)].join(" "),
      since: job.finished ?? undefined,
      opens: job.id,
      failed: job.state === "failed",
      go: () => setJobId(job.id),
    })),
    ...devices.flatMap((machine) => {
      const projects = [...new Set(machine.host.awaiting?.map((offer) => offer.project))];
      return projects.length
        ? [
            {
              key: `approve ${machine.name}`,
              severity: "attention" as const,
              icon: Anvil,
              machine,
              opens: machine.name,
              who: machine.name,
              label: "Waits for approval",
              age: seen(now, machine.host.seen),
              message: `It offers jobs for ${projects.join(", ")}.`,
              go: () => {
                open(machine);
                useSession.setState({ lead: machine.name });
              },
            },
          ]
        : [];
    }),
    ...devices.flatMap((machine) =>
      machine.memoryFull
        ? [
            {
              key: `memory ${machine.name}`,
              machine,
              opens: machine.name,
              who: machine.name,
              ...memoryWarning(machine, now),
              go: () => open(machine),
            },
          ]
        : [],
    ),
    ...(unoffered.length
      ? [
          {
            key: "unoffered",
            severity: "attention" as const,
            icon: Clock,
            who: "Forge",
            since: unoffered.at(-1)?.created,
            label: unoffered.length === 1 ? "A queued job cannot start" : `${unoffered.length}${more} queued jobs cannot start`,
            message: [...reasons.slice(0, 2), reasons.length > 2 && `And ${reasons.length - 2} more.`].filter(Boolean).join(" "),
            ...(unoffered.length === 1
              ? { opens: unoffered[0].id, go: () => setJobId(unoffered[0].id) }
              : { leaves: true, go: () => visit("Forge", "Queued") }),
          },
        ]
      : []),
    ...services.flatMap(({ name, issue, icon: Icon, page, at }) =>
      issue
        ? [
            {
              key: name,
              severity: "attention" as const,
              icon: Icon,
              who: name,
              label: issue,
              message: "",
              age: at ? seen(now, at) : undefined,
              leaves: true,
              go: () => open(page),
            },
          ]
        : [],
    ),
  ];
  return issues.toSorted((a, b) => Number(b.severity === "failing") - Number(a.severity === "failing"));
}
