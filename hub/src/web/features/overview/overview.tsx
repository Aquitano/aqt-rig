import { useQuery } from "@tanstack/react-query";
import { Link } from "@tanstack/react-router";
import { useRef, useState } from "react";
import { flushSync } from "react-dom";
import { ChevronRight } from "lucide-react";
import { Anvil, Bars, Bot, Clock, Monitor, Network, Plus, Warning, type Icon } from "../../ui/icons";
import { absent, capacity, count, fleetReport, offline, percent, reportsOnly, reportState, rigStatus, total, usage, type Device } from "../../../domain/fleet";
import { firstError } from "../../../domain/brief";
import { failures, hasFailed, overtakenBy, takers, unsettled } from "../../../domain/work";
import { paths, requests, useHub, useDismissed, type Page } from "../../hub";
import { routerHealth } from "../../../domain/traffic";
import { Badge, Meter, Metric } from "../../ui";
import { minuteLabel, usePointedMinute, Usage } from "../../ui/usage";
import { Sparkline, useJobHistory, WorkerLoad } from "../forge/heat";
import type { Section } from "../forge/jobs";
import { useIssues } from "../issues";
import { ago, Since, standing } from "../shared";
import { DiskUse } from "../machines/disk";
import { holdOf, named, reportStates, severities, syncStates, type Word } from "../words";

const preview = 12;

/** The line of a failed job's output that says what went wrong. An ended job keeps its output, so it is read once. */
function ErrorLine({ id }: { id: string }) {
  const { data } = useQuery({
    queryKey: ["forge", "error", id],
    queryFn: async ({ signal }) => firstError((await requests.job(id, undefined, signal)).log) ?? "",
    staleTime: "static",
  });
  return data && <span className="error-line">{data}</span>;
}

function Attention() {
  const { devices, now, jobs, visit, open } = useHub();
  const asking = useIssues();
  // While the mouse is over the list no row moves, so a click reaches the row it was meant for. New ones come last.
  const [held, hold] = useState<ReturnType<typeof useIssues> | null>(null);
  const issues = held
    ? [...held.map((row) => asking.find(({ key }) => key === row.key) ?? { ...row, over: true }), ...asking.filter(({ key }) => !held.some((row) => row.key === key))]
    : asking;
  const dismissed = useDismissed();
  const away = unsettled(jobs, [], now).filter((job) => dismissed.includes(job.id)).length;
  const ignoring = devices.filter((m) => m.ignored.length);
  const [all, showAll] = useState(false);
  const firstHidden = useRef<HTMLButtonElement>(null);
  // A button for a single hidden row would take that row's place.
  const shown = all || (held ?? asking).length <= preview + 1 ? issues.length : preview;
  const failing = asking.filter((i) => i.severity === "failing").length;
  if (!devices.length && !issues.length) {
    return null;
  }
  return (
    <section className="attention" onPointerEnter={({ pointerType }) => pointerType === "mouse" && hold(asking)} onPointerLeave={() => hold(null)}>
      <div className="section-title">
        <h2>Needs attention</h2>
        <small>
          {failing > 0 && <span className="red">{failing} failing</span>}
          {asking.length - failing > 0 && <span className="amber">{asking.length - failing} to check</span>}
          {away > 0 && (
            <button type="button" onClick={() => visit("Forge", "Failed")}>
              {away} dismissed
            </button>
          )}
          {ignoring.length > 0 && (
            <button type="button" onClick={() => open(ignoring.length > 1 ? "Telemetry" : ignoring[0])}>
              {total(ignoring, (m) => new Set(m.ignored.map((offer) => offer.project)).size)} ignored
            </button>
          )}
        </small>
      </div>
      {!issues.length && (
        <p className="all-clear green">
          <i className="dot" />
          Nothing needs you right now
        </p>
      )}
      {issues.slice(0, shown).map(({ key, severity, icon: Icon, machine, who, label, message, since, age, finding, leaves, opens, failed, over, go }, i) => (
        <button
          type="button"
          key={key}
          ref={i === preview ? firstHidden : undefined}
          className={over ? "issue over" : "issue"}
          data-leaves={leaves}
          data-opens={opens}
          onClick={() => {
            hold(null);
            go();
          }}
        >
          <span className={severities[severity].tone}>
            <Icon />
            {severities[severity].label}
          </span>
          <strong>
            {machine && <Badge machine={machine} small />}
            {who}
          </strong>
          <span>
            <b>{label}</b> {message} {failed && opens && <ErrorLine id={opens} />}
          </span>
          <small>{machine && finding ? <Since m={machine} of={finding} /> : since === undefined ? age : ago(now, since)}</small>
          <ChevronRight size={14} />
        </button>
      ))}
      {shown < issues.length && (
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
        <p className="tw:mt-3 tw:max-w-[610px] tw:text-(length:--fs) tw:text-muted">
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
        <b className={m.memoryFull && at === null ? "amber" : ""}>{percent(at === null ? m.ram : ram[at])}</b>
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
  const { open, devices, workload } = useHub();
  const connected = devices.filter((m) => !reportsOnly(m.host));
  // Without Forge workers the figures above, which count the machines online, are not shown.
  const online = workload.workers.length ? "" : `${connected.filter((m) => !offline(m)).length} of ${connected.length} online · `;
  return (
    <section className="fleet">
      <div className="section-title">
        <h2>Machines</h2>
        {connected.length > 0 && <small>{online}last hour</small>}
        <Link className="blue" to={paths.Telemetry}>
          All machines <ChevronRight size={14} />
        </Link>
      </div>
      <div className="fleet-cards">
        {devices.map((m) => {
          const { label, tone } = standing(m);
          return (
            <button type="button" key={m.name} data-opens={m.name} onClick={() => open(m)}>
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

/** The failed jobs under Needs attention as one figure: red, or amber when another commit has passed since each of them. */
export function useFailures() {
  const { workload, jobs, now, real } = useHub();
  const asking = failures(jobs, useDismissed(), now);
  // Only the newest finished jobs are known. An older failure could still be open.
  const known = jobs.filter((job) => hasFailed(job) && job.finished !== null && (real?.at ?? now) - job.finished < 3_600_000).length;
  const more = known < workload.failed;
  const tone = asking.some(({ job }) => !overtakenBy(job, jobs)) ? "red" : asking.length || more ? "amber" : undefined;
  return { open: `${asking.length}${more ? "+" : ""}`, failed: workload.failed, color: tone && `var(--${tone})`, tone };
}

/** The fleet and its jobs in four figures, each a way into the page behind it. */
function Summary() {
  const { open, visit, devices, workload, jobs } = useHub();
  const failing = useFailures();
  const { workers, running, publishing, queued, used, slots } = workload;
  const history = useJobHistory();
  const connected = devices.filter((m) => !reportsOnly(m.host));
  if (!connected.length || !workers.length) {
    return null;
  }
  const online = connected.filter((m) => !offline(m)).length;
  const waiting = jobs.filter((job) => job.state === "queued");
  const offers = waiting.map((job) => takers(job, workers));
  const stuck = offers.filter((list) => !list.length).length;
  const held = offers.filter((list) => list.length && list.every(({ block }) => block && block !== "full")).length;
  // The hub sends only the newest queued jobs of a long queue.
  const heldLine = [stuck && `${stuck} cannot start`, held && `${held} on hold`].filter(Boolean).join(" · ");
  const show = (section: Section) => visit("Forge", section);
  return (
    <section className="metrics" aria-label="Summary">
      <Metric
        icon={Monitor}
        label="Machines"
        value={online}
        unit={`/ ${connected.length} online`}
        sub={online === connected.length ? "All reporting now" : `${connected.length - online} not reporting`}
        chart={<Meter value={online} max={connected.length} />}
        onClick={() => open("Telemetry")}
      />
      <Metric
        icon={Anvil}
        label="Jobs"
        value={running + publishing}
        unit="running"
        sub={`${used} of ${slots} slots busy`}
        chart={<Sparkline values={history.running} />}
        onClick={() => show("Running")}
      />
      <Metric
        icon={Clock}
        label="Queue"
        value={queued}
        unit="waiting"
        sub={heldLine ? (queued > waiting.length ? `At least ${heldLine}` : heldLine) : queued ? "Waiting for a free slot" : "Nothing waits"}
        chart={<Sparkline values={history.queued} />}
        onClick={() => show("Queued")}
      />
      <Metric
        icon={Warning}
        color={failing.color}
        label="Failures"
        value={failing.open}
        unit="open"
        sub={`${failing.failed || "None"} failed in the last hour`}
        tone={failing.tone}
        onClick={() => show("Failed")}
      />
    </section>
  );
}

const listed = 6;

/** Forge's last hour: how busy each worker was, and what each project has in the queue. */
function Activity() {
  const { workers, projects } = useHub().workload;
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
          Open Forge <ChevronRight size={14} />
        </Link>
      </div>
      <div className="overview-columns">
        <div className="last-hour">
          <WorkerLoad workers={workers} />
        </div>
        <div className="queues">
          <h3>Projects</h3>
          {projects.slice(0, listed).map((p) => (
            <Link key={p.name} to={paths.Forge} search={{ project: p.name }}>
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
            unit: traffic ? "calls in the last hour" : router?.data ? "models" : "",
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
            unit: usage ? "tokens in 24 hours" : "",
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
      state: `${current} of ${hosts.length} reporting`,
      tone: rig === "accepted" ? "green" : reportStates[rig].tone,
      value: total(devices, (m) => m.agents.length),
      unit: "agent profiles",
      info: reportProblem ? `Report ${reportStates[rig].label.toLowerCase()}` : "",
      time: reportProblem ? "" : recent(Math.max(0, ...hosts.map((h) => h.lastReport?.at ?? 0))),
      page: reportProblem ? "Rig" : "Agents",
    });
  }
  if (!services.length) {
    return null;
  }
  return (
    <section className="services">
      <h2>Services</h2>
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
      <Summary />
      <Attention />
      <Fleet />
      <Activity />
      <Services />
    </>
  );
}
