import type { Finding } from "../../contract";
import type { Device } from "../../domain/fleet";
import { routerHealth } from "../../domain/traffic";
import { useHub, type MachineFinding } from "../hub";
import { Anvil, Bars, Network, type Icon } from "../ui/icons";
import { presentation } from "./findings";

type Issue = {
  key: string;
  severity: Finding["severity"];
  icon: Icon;
  machine?: Device;
  who: string;
  label: string;
  message: string;
  since?: number;
  go: () => void;
};

/** What needs the operator: one entry per machine under its most severe finding, then one per service with a problem. */
export function useIssues(): Array<Issue> {
  const { open, devices, findings, sources, now } = useHub();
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
    { name: "CLIProxyAPI", issue: routerIssue, icon: Network, page: "Router" },
    { name: "Observer", issue: traffic?.dropped && `${traffic.dropped} events dropped`, icon: Network, page: "Router" },
    { name: "Turnstash", issue: sources.turnstash?.error, icon: Bars, page: "Tokens" },
    { name: "Traces", issue: sources.traces?.error, icon: Network, page: "Traces" },
  ] as const;
  const byMachine = Map.groupBy(findings, (f) => f.id);
  return [
    ...Array.from(byMachine, ([id, [top, ...rest]]: [string, Array<MachineFinding>]) => {
      const machine = devices.find((m) => m.name === id);
      return {
        key: id,
        severity: top.severity,
        icon: presentation(top).icon,
        machine,
        who: id,
        label: presentation(top).label,
        message: rest.length ? `${top.message} Also: ${rest.map((f) => presentation(f).label.toLowerCase()).join(", ")}.` : top.message,
        since: top.since,
        go: () => machine && open(machine),
      };
    }),
    ...devices.flatMap((machine) => {
      const projects = [...new Set(machine.host.awaiting?.map((offer) => offer.project))];
      return projects.length
        ? [
            {
              key: `approve ${machine.name}`,
              severity: "attention" as const,
              icon: Anvil,
              machine,
              who: machine.name,
              label: "Waits for approval",
              message: `It offers jobs for ${projects.join(", ")}. Approve the project or leave it out.`,
              go: () => open(machine),
            },
          ]
        : [];
    }),
    ...services.flatMap(({ name, issue, icon: Icon, page }) =>
      issue
        ? [
            {
              key: name,
              severity: "attention" as const,
              icon: Icon,
              who: name,
              label: issue,
              message: "",
              go: () => open(page),
            },
          ]
        : [],
    ),
  ];
}
