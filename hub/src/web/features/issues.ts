import type { Finding, Job } from "../../contract";
import type { Device } from "../../domain/fleet";
import { routerHealth } from "../../domain/traffic";
import { failures, overtakenBy, passedBefore, rerunOf, takers } from "../../domain/work";
import { useHub, useDismissed, useSession, type Hub, type MachineFinding } from "../hub";
import { Anvil, Bars, Clock, Network, type Icon } from "../ui/icons";
import { again } from "./forge/jobs";
import { cause, memoryWarning, presentation } from "./findings";
import { ago, seen } from "./shared";
import { jobName, jobStates } from "./words";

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

/** What is wrong with the router, or null. */
function routerIssue({ router, traffic }: Hub["sources"], { tone, state }: ReturnType<typeof routerHealth>) {
  if (router?.error) {
    return router.error;
  }
  if (tone !== "amber") {
    return null;
  }
  return traffic?.failed && state === "Some failed" ? `${traffic.failed} of ${traffic.count} calls failed` : state;
}

/** What became of a failed job's commit elsewhere, or of the job itself. */
function sinceThen(job: Job, jobs: ReadonlyArray<Job>, now: number) {
  const run = rerunOf(job, jobs);
  if (run) {
    return again(run, now);
  }
  const pass = overtakenBy(job, jobs);
  if (pass) {
    return `Commit ${pass.commit.slice(0, 8)} passed ${ago(now, pass.finished)}.`;
  }
  const before = passedBefore(job, jobs);
  return before ? `The same commit passed before on ${before.worker}.` : "";
}

/** What needs the operator: each machine under its most severe finding, then failed jobs nobody dismissed, then what the page itself sees in the readings and the queue. */
export function useIssues(): Array<Issue> {
  const { open, visit, setJobId, devices, findings, sources, now, jobs, workload } = useHub();
  const dismissed = useDismissed();
  const unoffered = jobs.filter((job) => job.state === "queued" && !takers(job, workload.workers).length);
  // The hub sends only the newest queued jobs of a long queue.
  const more = workload.queued > jobs.filter((job) => job.state === "queued").length ? "+" : "";
  const reasons = [
    ...new Set(
      unoffered.map((job) =>
        job.pin ? `${jobName(job)} is pinned to ${job.pin}, which does not offer it.` : `No machine offers ${jobName(job)}.`,
      ),
    ),
  ];
  const { traffic } = sources;
  const services = [
    { name: "CLIProxyAPI", issue: routerIssue(sources, routerHealth(sources, now)), icon: Network, page: "Router", at: sources.router?.at },
    { name: "Observer", issue: traffic?.dropped && `${traffic.dropped} events dropped`, icon: Network, page: "Router", at: traffic?.seen },
    { name: "Turnstash", issue: sources.turnstash?.error, icon: Bars, page: "Tokens", at: sources.turnstash?.at },
    { name: "Traces", issue: sources.traces?.error, icon: Network, page: "Traces", at: sources.traces?.at },
  ] as const;
  const byMachine = Map.groupBy(findings, (f) => f.id);
  const issues: Array<Issue> = [
    ...Array.from(byMachine, ([id, [top, ...rest]]: [string, Array<MachineFinding>]): Issue => {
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
    ...failures(jobs, dismissed, now).map(({ job, times }): Issue => ({
      key: `failed ${job.project} ${job.task}`,
      severity: overtakenBy(job, jobs) ? "attention" : "failing",
      icon: Anvil,
      who: jobName(job),
      label: times > 1 ? `Failed ${times} times` : jobStates[job.state].label,
      message: [(job.error ?? `Exit code ${job.exitCode ?? "unknown"} on ${job.worker ?? "no machine"}`).replace(/\.?$/, "."), sinceThen(job, jobs, now)].join(" "),
      since: job.finished ?? undefined,
      opens: job.id,
      failed: job.state === "failed",
      go: () => setJobId(job.id),
    })),
    ...devices
      .filter(({ host }) => host.awaiting?.length)
      .map((machine): Issue => ({
        key: `approve ${machine.name}`,
        severity: "attention",
        icon: Anvil,
        machine,
        opens: machine.name,
        who: machine.name,
        label: "Waits for approval",
        age: seen(now, machine.host.seen),
        message: `It offers jobs for ${[...new Set(machine.host.awaiting?.map((offer) => offer.project))].join(", ")}.`,
        go: () => {
          open(machine);
          useSession.setState({ lead: machine.name });
        },
      })),
    ...devices
      .filter(({ memoryFull }) => memoryFull)
      .map((machine): Issue => ({
        key: `memory ${machine.name}`,
        machine,
        opens: machine.name,
        who: machine.name,
        ...memoryWarning(machine, now),
        go: () => open(machine),
      })),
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
