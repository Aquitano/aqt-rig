import { Link } from "@tanstack/react-router";
import { useRef, useState, type ReactNode } from "react";
import { flushSync } from "react-dom";
import { ChevronRight } from "lucide-react";
import type { Finding } from "../../../contract";
import { capacity, count, fleetReport, offline, reportsOnly, reportState, total, type Device } from "../../../domain/fleet";
import { paths, useHub, type MachineFinding, type Page } from "../../hub";
import { routerHealth } from "../../../domain/traffic";
import { Badge, Metric } from "../../ui";
import { Anvil, Bars, Bot, HardDrive, Network, Plus, type Icon } from "../../ui/icons";
import { presentation } from "../findings";
import { ago } from "../shared";
import { reportStates, severities, type Word } from "../words";

const preview = 6;

type Issue = {
  key: string;
  severity: Finding["severity"];
  icon: Icon;
  who: ReactNode;
  label: string;
  message: string;
  more: number;
  since?: number;
  go: () => void;
};

/** One row per machine with its most severe finding first, then one per service that reports a problem. */
function Attention() {
  const { open, devices, findings, sources, now } = useHub();
  const [all, showAll] = useState(false);
  const firstHidden = useRef<HTMLButtonElement>(null);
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
  const issues: Array<Issue> = [
    ...Array.from(byMachine, ([id, [top, ...rest]]: [string, Array<MachineFinding>]) => {
      const machine = devices.find((m) => m.name === id);
      return {
        key: id,
        severity: top.severity,
        icon: presentation(top).icon,
        who: (
          <>
            {machine && <Badge machine={machine} small />}
            {id}
          </>
        ),
        label: presentation(top).label,
        message: top.message,
        more: rest.length,
        since: top.since,
        go: () => machine && open(machine),
      };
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
              more: 0,
              go: () => open(page),
            },
          ]
        : [],
    ),
  ];
  const failing = issues.filter((i) => i.severity === "failing").length;
  if (!devices.length && !issues.length) {
    return null;
  }
  return (
    <section className="attention">
      <div className="section-title">
        <h2>Needs attention</h2>
        {issues.length > 0 && (
          <small>
            {failing > 0 && <span className="red">{failing} failing · </span>}
            {issues.length - failing > 0 && <span className="amber">{issues.length - failing} to check</span>}
          </small>
        )}
      </div>
      {!issues.length && <p className="empty">No issues reported.</p>}
      {issues.slice(0, all ? issues.length : preview).map(({ key, severity, icon: Icon, who, label, message, more, since, go }, i) => (
        <button type="button" key={key} ref={i === preview ? firstHidden : undefined} className="issue" onClick={go}>
          <span className={severities[severity].tone}>
            <Icon />
            {severities[severity].label}
          </span>
          <strong>{who}</strong>
          <span>
            <b>{label}</b> {message}
            {more > 0 && <small> +{more} more</small>}
          </span>
          <small>{since !== undefined && ago(now, since)}</small>
          <ChevronRight size={14} />
        </button>
      ))}
      {!all && issues.length > preview && (
        <button
          type="button"
          className="more blue tw:w-full tw:text-left"
          onClick={() => {
            flushSync(() => showAll(true));
            firstHidden.current?.focus();
          }}
        >
          See all {issues.length}
        </button>
      )}
    </section>
  );
}

export function Onboarding() {
  const { open } = useHub();
  return (
    <div className="tw:flex tw:items-center tw:justify-between tw:gap-5 tw:py-9 tw:max-[760px]:flex-col tw:max-[760px]:items-start">
      <div>
        <h2>Connect your first machine</h2>
        <p className="tw:mt-3 tw:max-w-[610px] tw:text-sm tw:text-muted">
          Register the machine under its Rig ID, then start argus-worker on it. Add named jobs when you want it to
          take Forge work.
        </p>
      </div>
      <div className="tw:flex tw:flex-wrap tw:gap-1.5">
        <button type="button" className="action primary" onClick={() => open("Connect")}>
          <Plus size={16} />
          Connect machine
        </button>
      </div>
    </div>
  );
}

/** One state word per machine: whether its worker answers, then how bad its worst finding is. */
function standing(m: Device): Word {
  const quiet = reportsOnly(m.host);
  if (offline(m) && !quiet) {
    return { label: "Offline", tone: "amber" };
  }
  const [worst] = m.host.findings;
  if (worst) {
    return severities[worst.severity];
  }
  return quiet ? { label: "Reports only", tone: "muted" } : { label: "Online", tone: "green" };
}

/** Machines whose free space is within twice their reserve, the closest first. */
const nearReserve = (devices: ReadonlyArray<Device>) =>
  devices
    .filter((m) => m.reserve > 0 && m.total > 0 && m.free < 2 * m.reserve)
    .toSorted((a, b) => a.free / a.reserve - b.free / b.reserve)
    .slice(0, 2);

function Fleet() {
  const { open, devices } = useHub();
  const workers = devices.filter((m) => !reportsOnly(m.host));
  const online = workers.filter((m) => !offline(m)).length;
  const disks = nearReserve(devices);
  return (
    <section className="fleet">
      <div className="section-title">
        <h2>Machines</h2>
        {workers.length > 0 && (
          <small>
            {online} of {workers.length} online
          </small>
        )}
        <Link className="blue" to={paths.Telemetry}>
          All machines
        </Link>
      </div>
      <div className="fleet-strip">
        {devices.map((m) => {
          const { label, tone } = standing(m);
          return (
            <button type="button" key={m.name} onClick={() => open(m)}>
              <Badge machine={m} small />
              <span>{m.name}</span>
              <small className={tone}>{label}</small>
            </button>
          );
        })}
      </div>
      {disks.length > 0 && (
        <div className="metrics overview-metrics">
          {disks.map((m) => {
            const [value, unit] = capacity(m.free).split(" ");
            const below = m.free < m.reserve;
            return (
              <Metric
                key={m.name}
                icon={HardDrive}
                color={below ? "var(--amber)" : "var(--blue)"}
                label={`Free on ${m.name}`}
                value={value}
                unit={unit}
                sub={`${below ? "Below" : "Close to"} its ${capacity(m.reserve)} reserve`}
                onClick={() => open(m)}
              />
            );
          })}
        </div>
      )}
    </section>
  );
}

type Service = {
  name: string;
  icon: Icon;
  state: string;
  tone: string;
  value: string | number;
  unit: string;
  info: string;
  time: string;
  page: Page;
};

function Services() {
  const { open, workload, sources, now, real, devices } = useHub();
  const { workers, running, queued, used, slots } = workload;
  const hosts = real?.hosts ?? [];
  const rig = fleetReport(hosts, now);
  const reportProblem = rig !== "accepted" && rig !== "none";
  const current = hosts.filter((h) => reportState(h, now).kind === "accepted").length;
  const ready = workers.filter((w) => w.state !== "Offline").length;
  const { turnstash, router, traffic } = sources;
  const health = routerHealth(sources, now);
  const usage = turnstash?.data?.overall;
  const recent = (at?: number) => (at ? ago(now, at) : "");
  const services: Array<Service> = [
    ...(workers.length
      ? [
          {
            name: "Forge",
            icon: Anvil,
            state: ready ? `${ready} of ${workers.length} workers online` : "No worker online",
            tone: ready ? "green" : "amber",
            value: running,
            unit: "running",
            info: `${queued} queued · ${used} of ${slots} slots in use`,
            time: "",
            page: "Forge",
          } satisfies Service,
        ]
      : []),
    ...(router || traffic
      ? [
          {
            name: "CLIProxyAPI",
            icon: Network,
            state: health.state,
            tone: health.tone,
            value: traffic?.count ?? router?.data?.models.length ?? "",
            unit: traffic ? "calls · 1h" : router?.data ? "models" : "",
            info: traffic ? `${traffic.failed} failed` : "",
            time: recent(traffic?.seen ?? router?.at),
            page: "Router",
          } satisfies Service,
        ]
      : []),
    ...(turnstash
      ? [
          {
            name: "Turnstash",
            icon: Bars,
            state: turnstash.error ? "Error" : "Ready",
            tone: turnstash.error ? "amber" : "green",
            value: usage ? count(usage.inputTokens + usage.outputTokens) : "",
            unit: usage ? "tokens · 24h" : "",
            info: "",
            time: recent(turnstash.at),
            page: "Tokens",
          } satisfies Service,
        ]
      : []),
  ];
  if (devices.length) {
    services.push({
      name: "Rig",
      icon: Bot,
      state: `Reports from ${current} of ${hosts.length} machines`,
      tone: rig === "accepted" ? "green" : reportStates[rig].tone,
      value: total(devices, (m) => m.agents.length),
      unit: "agent profiles",
      info: reportProblem ? reportStates[rig].label : "",
      time: reportProblem ? "" : recent(Math.max(0, ...hosts.map((h) => h.lastReport?.at ?? 0))),
      page: reportProblem ? "Rig" : "Agents",
    });
  }
  if (!services.length) {
    return null;
  }
  return (
    <section className="services">
      <h2>Forge and services</h2>
      {services.map(({ name, icon: Icon, value, unit, info, time, page, state, tone }) => (
        <button type="button" key={name} className="service" onClick={() => open(page)}>
          <span>
            <Icon />
            <strong>{name}</strong>
          </span>
          <span className={tone}>
            <i className="dot" />
            {state}
          </span>
          <span>
            <b>{value}</b>
            {unit}
          </span>
          <span>{info}</span>
          <small>{time}</small>
          <ChevronRight size={14} />
        </button>
      ))}
    </section>
  );
}

export function Overview() {
  const { devices } = useHub();
  if (!devices.length) {
    return (
      <>
        <Attention />
        <Onboarding />
        <Services />
      </>
    );
  }
  return (
    <>
      <Attention />
      <Fleet />
      <Services />
    </>
  );
}
