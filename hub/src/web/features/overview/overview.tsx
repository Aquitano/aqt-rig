import { Link } from "@tanstack/react-router";
import { useRef, useState, type ReactNode } from "react";
import { flushSync } from "react-dom";
import { ChevronRight } from "lucide-react";
import { Anvil, Bars, Bot, Clock, Network, Plus, Pulse, Warning, type Icon } from "../../ui/icons";
import type { Finding } from "../../../contract";
import { absent, capacity, count, fleetReport, offline, percent, reportsOnly, reportState, rigStatus, total, usage, type Device } from "../../../domain/fleet";
import { paths, useHub, type MachineFinding, type Page } from "../../hub";
import { routerHealth } from "../../../domain/traffic";
import { failedLately } from "../../../domain/work";
import { Badge, Meter, Metric } from "../../ui";
import { Traffic } from "../../ui/chart";
import { minuteLabel, usePointedMinute, Usage } from "../../ui/usage";
import { showJobs } from "../forge/forge";
import { Sparkline, useJobHistory, WorkerLoad } from "../forge/heat";
import type { Section } from "../forge/jobs";
import { presentation } from "../findings";
import { ago, standing } from "../shared";
import { DiskUse } from "../machines/disk";
import { holdOf, named, reportStates, severities, syncStates, type Word } from "../words";

const preview = 6;

type Issue = {
  key: string;
  severity: Finding["severity"];
  icon: Icon;
  who: ReactNode;
  label: string;
  message: string;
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
              who: (
                <>
                  <Badge machine={machine} small />
                  {machine.name}
                </>
              ),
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
      {!issues.length && (
        <p className="all-clear green">
          <i className="dot" />
          Nothing needs you right now
        </p>
      )}
      {issues.slice(0, all ? issues.length : preview).map(({ key, severity, icon: Icon, who, label, message, since, go }, i) => (
        <button type="button" key={key} ref={i === preview ? firstHidden : undefined} className="issue" onClick={go}>
          <span className={severities[severity].tone}>
            <Icon />
            {severities[severity].label}
          </span>
          <strong>{who}</strong>
          <span>
            <b>{label}</b> {message}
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

function Readings({ machine: m }: { machine: Device }) {
  const { now } = useHub();
  const cpu = usage(m.host, "cpu", now);
  const ram = usage(m.host, "ram", now);
  const [at, pointed] = usePointedMinute(cpu.length);
  return (
    <>
      <span className="readings" {...pointed}>
        <span>CPU</span>
        <Usage values={cpu} at={at} />
        <b>{percent(at === null ? m.cpu : cpu[at])}</b>
        <span>Memory</span>
        <Usage values={ram} at={at} />
        <b>{percent(at === null ? m.ram : ram[at])}</b>
        <span>Disk</span>
        <DiskUse machine={m} />
      </span>
      <span className="card-foot">
        <span>{capacity(m.free)} free</span>
        <span>{at === null ? m.slots > 0 && <Slots machine={m} /> : minuteLabel(at, cpu.length)}</span>
      </span>
    </>
  );
}

/** What Forge does with the machine: how many slots it uses, or why it takes no new job. */
function Slots({ machine }: { machine: Device }) {
  const worker = useHub().workload.workers.find((w) => w.machine.name === machine.name);
  if (!worker || worker.state === "Offline") {
    return null;
  }
  const hold = holdOf(worker);
  return hold ? (
    <span className={hold.tone}>{hold.label}</span>
  ) : (
    `${worker.assigned.length} of ${machine.slots} slots busy`
  );
}

/** What a machine without a worker still tells the hub. */
function Reported({ machine: m }: { machine: Device }) {
  const { now } = useHub();
  const rig = rigStatus(m.host);
  const sync: Word = rig ? named(syncStates, rig.sync) : { label: absent, tone: "muted" };
  return (
    <>
      <span className="readings reported">
        <span>Rig</span>
        <b>{m.version.split(" ", 1)[0]}</b>
        <span>Config</span>
        <b>{m.revision}</b>
        <span>Sync</span>
        <b className={sync.tone}>{sync.label}</b>
      </span>
      <span className="card-foot">
        <span>{m.host.lastReport ? `Reported ${ago(now, m.host.lastReport.at)}` : "No report yet"}</span>
      </span>
    </>
  );
}

function Fleet() {
  const { open, devices } = useHub();
  const workers = devices.filter((m) => !reportsOnly(m.host));
  const online = workers.filter((m) => !offline(m)).length;
  return (
    <section className="fleet">
      <div className="section-title">
        <h2>Machines</h2>
        {workers.length > 0 && (
          <small>
            {online} of {workers.length} online · last hour
          </small>
        )}
        <Link className="blue" to={paths.Telemetry}>
          All machines
        </Link>
      </div>
      <div className="fleet-cards">
        {devices.map((m) => {
          const { label, tone } = standing(m);
          return (
            <button type="button" key={m.name} onClick={() => open(m)}>
              <span className="card-title">
                <Badge machine={m} />
                <strong>{m.name}</strong>
                <small className={tone}>
                  <i className="dot" />
                  {label}
                </small>
              </span>
              {m.host.info ? <Readings machine={m} /> : <Reported machine={m} />}
            </button>
          );
        })}
      </div>
    </section>
  );
}

const listed = 6;

/** Forge's last hour: what runs, waits and failed, how busy each worker was, and what each project has in the queue. */
function Activity() {
  const { open, workload, jobs, now } = useHub();
  const { workers, projects, running, publishing, queued, used, slots } = workload;
  const history = useJobHistory();
  const failed = failedLately(jobs, now).length;
  const show = (section: Section) => {
    showJobs(section);
    open("Forge");
  };
  if (!workers.length) {
    return (
      <p className="activity-none">
        <Anvil />
        No machine takes Forge jobs yet. Add a project and a named job to a worker config to run builds and tests here.
      </p>
    );
  }
  return (
    <section className="activity">
      <div className="section-title">
        <h2>Activity</h2>
        <small>last hour</small>
        <Link className="blue" to={paths.Forge}>
          Open Forge
        </Link>
      </div>
      <div className="metrics">
        <Metric
          icon={Anvil}
          label="Jobs"
          value={running + publishing}
          unit="running"
          chart={<Sparkline values={history.running} />}
          onClick={() => show("Running")}
        />
        <Metric
          icon={Clock}
          label="Queue"
          value={queued}
          unit="waiting"
          chart={<Sparkline values={history.queued} />}
          onClick={() => show("Queued")}
        />
        <Metric
          icon={Warning}
          color={failed ? "var(--red)" : undefined}
          label="Failures"
          value={failed}
          unit="failed"
          tone={failed ? "red" : undefined}
          onClick={() => show("Failed")}
        />
        <Metric
          icon={Pulse}
          label="Slots"
          value={used}
          unit={`/ ${slots} busy`}
          chart={<Meter value={used} max={slots} />}
          onClick={() => open("Forge")}
        />
      </div>
      <div className="overview-columns">
        <div className="last-hour">
          <WorkerLoad workers={workers} />
        </div>
        <div className="queues">
          <h3>Projects</h3>
          {projects.slice(0, listed).map((p) => (
            <Link key={p.name} to={paths.Forge} search={{ project: p.name }} onClick={() => showJobs("All", false)}>
              <strong>{p.name}</strong>
              <span className={p.active ? "blue" : "muted"}>{p.active} running</span>
              <span className={p.waiting ? "" : "muted"}>{p.waiting} waiting</span>
              <ChevronRight size={14} />
            </Link>
          ))}
          {projects.length > listed && (
            <Link className="more" to={paths.Forge}>
              All {projects.length} projects
              <ChevronRight size={14} />
            </Link>
          )}
        </div>
      </div>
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
  const { open, sources, now, real, devices } = useHub();
  const hosts = real?.hosts ?? [];
  const rig = fleetReport(hosts, now);
  const reportProblem = rig !== "accepted" && rig !== "none";
  const current = hosts.filter((h) => reportState(h, now).kind === "accepted").length;
  const { turnstash, router, traffic } = sources;
  const health = routerHealth(sources, now);
  const usage = turnstash?.data?.overall;
  const recent = (at?: number) => (at ? ago(now, at) : "");
  const services: Array<Service> = [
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
    <section className="services" aria-label="Services">
      {services.map(({ name, icon: Icon, value, unit, info, time, page, state, tone }) => (
        <button type="button" key={name} onClick={() => open(page)}>
          <Icon />
          <strong>{name}</strong>
          <span className={tone}>
            <i className="dot" />
            {state}
          </span>
          <span>
            {[value !== "" && `${value} ${unit}`, info, time].filter(Boolean).join(" · ")}
          </span>
          <ChevronRight size={14} />
        </button>
      ))}
    </section>
  );
}

export function Overview() {
  const { devices } = useHub();
  const disks = devices.filter((m) => m.total > 0);
  const flagged = disks.find((m) => m.host.findings.some((f) => f.code.startsWith("disk-")));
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
      <Activity />
      <Services />
      {disks.length > 0 && <Traffic memory="overview" choices={disks} initial={flagged?.name} />}
    </>
  );
}
