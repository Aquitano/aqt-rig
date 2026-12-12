import {
  ArrowUpRight,
  Bot,
  ChartNoAxesColumn,
  ChevronRight,
  Database,
  GitBranch,
  Layers,
  Monitor,
  Network,
  Plus,
  TreePine,
  Wrench,
} from "lucide-react";
import {
  age,
  capacity,
  count,
  fleetReport,
  offline,
  reportTone,
  total,
  type ReportState,
} from "../../../domain/fleet";
import { live, useHub } from "../../hub";
import { Traffic } from "../../ui/chart";
import { routerHealth } from "../../../domain/traffic";
import { Gauge, LinkRow, Meter, Metric } from "../../ui";

const issueIcons = { sync: GitBranch, disk: Database, upgrade: Wrench, timer: Wrench, agent: Bot };
const rigStates = {
  none: "Waiting",
  accepted: "Reporting",
  stale: "Report overdue",
  failed: "Collection failed",
  rejected: "Report rejected",
} satisfies Record<ReportState["kind"], string>;

export function Attention({ all = false }: { all?: boolean }) {
  const { open, devices, findings, sources, now } = useHub();
  const health = routerHealth(sources, now);
  const { traffic } = sources;
  const issue =
    sources.router?.error ??
    (health.tone === "amber"
      ? traffic?.failed && health.state === "Some failed"
        ? `${traffic.failed} of ${traffic.count} calls failed`
        : health.state
      : null);
  const services = [
    { name: "CLIProxyAPI", issue, icon: Network, page: "Router" },
    { name: "Observer", issue: traffic?.dropped && `${traffic.dropped} events dropped`, icon: Network, page: "Router" },
    { name: "Turnstash", issue: sources.turnstash?.error, icon: ChartNoAxesColumn, page: "Tokens" },
    { name: "Traces", issue: sources.traces?.error, icon: Network, page: "Traces" },
  ] as const;
  const links = [
    ...[...findings.filter((f) => f.rejected), ...findings.filter((f) => !f.rejected)].map((f) => ({
      text: `${f.id} · ${f.issue}`,
      icon: issueIcons[f.kind],
      go: () => open(devices.find((m) => m.name === f.id)!),
    })),
    ...services.flatMap(({ name, issue, icon, page }) =>
      issue ? [{ text: `${name} · ${issue}`, icon, go: () => open(page) }] : [],
    ),
  ];
  return (
    <section className="attention">
      <div className="section-title">
        <h2>Needs attention</h2>
        <span className={links.length ? "amber numeric" : "green numeric"}>{links.length}</span>
      </div>
      {!links.length && (
        <p className="empty">{devices.length ? "No issues reported." : "No machines connected."}</p>
      )}
      {links.slice(0, all ? links.length : 6).map(({ icon, text, go }, i) => (
        <LinkRow key={i} icon={icon} onClick={go}>
          {text}
        </LinkRow>
      ))}
      {!all && links.length > 6 && (
        <a className="more blue" href="#maintenance">
          See all {links.length} findings
        </a>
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
          Register the machine under its Rig ID, then start the collector on it. Add named jobs when you want it to
          take Forge work.
        </p>
      </div>
      <div className="tw:flex tw:flex-wrap tw:gap-1.5">
        <a className="action" href="/demo" target="_blank" rel="noreferrer">
          Sample fleet <ArrowUpRight size={15} />
        </a>
        <button type="button" className="action primary" onClick={() => open("Connect")}>
          <Plus size={16} />
          Connect machine
        </button>
      </div>
    </div>
  );
}

export function Overview() {
  const { open, devices, workload, sources, now, real } = useHub();
  const { workers, running, queued, used, slots } = workload;
  const reporting = devices.filter((m) => !offline(m)).length;
  const hosts = real?.hosts ?? [];
  const rig = live ? fleetReport(hosts, now) : "accepted";
  const reportProblem = rig !== "accepted" && rig !== "none";
  const online = workers.filter((w) => w.state !== "Offline").length;
  const disks = devices.filter((m) => m.total > 0);
  const storage = [...disks]
    .sort((a, b) => b.free - a.free)
    .slice(0, 2)
    .reverse();
  const { turnstash, router, traffic } = sources;
  const health = routerHealth(sources, now);
  const usage = turnstash?.data?.overall;
  const profiles = total(devices, (m) => m.agents.length);
  const recent = (at?: number) => (at ? age((now - at) / 1000) : "");
  const services = [
    {
      name: "Forge",
      icon: Layers,
      value: running,
      unit: "running",
      info: `${queued} queued`,
      time: online ? age(Math.min(...workers.map((w) => w.machine.age))) : "",
      page: "Forge",
      state: online ? "Online" : "No workers",
      tone: online ? "green" : "",
    },
    {
      name: "CLIProxyAPI",
      icon: Network,
      value: traffic?.count ?? router?.data?.models.length ?? "N/A",
      unit: traffic ? "calls · 1h" : "models",
      info: traffic ? `${traffic.failed} failed` : "Model access",
      time: recent(traffic?.seen ?? router?.at),
      page: "Router",
      state: health.state,
      tone: health.tone,
    },
    {
      name: "Turnstash",
      icon: ChartNoAxesColumn,
      value: usage ? count(usage.inputTokens + usage.outputTokens) : "N/A",
      unit: "tokens · 24h",
      info: "Usage by model",
      time: recent(turnstash?.at),
      page: "Tokens",
      state: turnstash?.error ? "Error" : turnstash ? "Ready" : "Not linked",
      tone: turnstash?.error ? "amber" : turnstash ? "green" : "",
    },
    {
      name: "Rig",
      icon: Bot,
      value: profiles,
      unit: "agent profiles",
      info: reportProblem ? "Report details" : "Agent inventory",
      time: !live ? "1m ago" : reportProblem ? "" : recent(Math.max(0, ...hosts.map((h) => h.history[0]?.at ?? 0))),
      page: reportProblem ? "Maintenance" : "Agents",
      state: rigStates[rig],
      tone: rig === "accepted" ? "green" : reportTone[rig],
    },
  ] as const;
  return (
    <>
      <div className="metrics">
        <Metric
          icon={Monitor}
          label="Machines"
          value={reporting}
          unit={`/ ${devices.length}`}
          sub={live ? "Workers online" : "Reporting now"}
          chart={<Meter value={reporting} max={devices.length} />}
          onClick={() => open("Machines")}
        />
        <Metric
          icon={Layers}
          label="Forge workers"
          value={online}
          unit={`/ ${workers.length}`}
          sub={`${running} running · ${queued} queued`}
          chart={<Meter value={online} max={workers.length} />}
          onClick={() => open("Forge")}
        />
        {storage.map((m, i) => {
          const [value, unit] = capacity(m.free).split(" ");
          return (
            <Metric
              key={m.name}
              icon={i ? Database : TreePine}
              color={i ? "var(--blue)" : "var(--green)"}
              label={`${m.name} free`}
              value={value}
              unit={unit}
              sub={i ? `${capacity(m.total)} total` : `${m.reserve} GiB target reserve`}
              chart={<Gauge value={m.free / m.total} />}
              onClick={() => open(m)}
            />
          );
        })}
        {!storage.length && (
          <Metric
            icon={Database}
            label="Volumes"
            value={0}
            sub="Awaiting telemetry"
            onClick={() => open("Storage")}
          />
        )}
        {storage.length < 2 && (
          <Metric
            icon={Bot}
            label="Agent profiles"
            value={profiles}
            sub="Configured agents"
            onClick={() => open("Agents")}
          />
        )}
      </div>
      {!devices.length ? (
        <Onboarding />
      ) : (
        <div className="overview-columns">
          <Traffic memory="overview" choices={disks} initial={storage[0]?.name} />
          <Attention />
        </div>
      )}
      <a className="forge-strip" href="#forge">
        <Layers size={17} />
        <b>Forge</b>
        <span>Capacity</span>
        <progress value={used} max={slots || 1} />
        <span>
          {used} / {slots} slots in use
        </span>
        <ChevronRight size={17} />
      </a>
      <section className="services">
        <h2>Services</h2>
        {services.map(({ name, icon: Icon, value, unit, info, time, page, state, tone }) => (
          <button type="button" key={name} className="service" onClick={() => open(page)}>
            <span>
              <Icon size={17} />
              <strong>{name}</strong>
              <ArrowUpRight size={15} />
            </span>
            <span className={tone}>
              <i className="dot" />
              {state}
            </span>
            <span>
              <b>{value}</b>
              {unit}
            </span>
            <span className="blue">
              {info}
              <ChevronRight size={14} />
            </span>
            <small>{time}</small>
            <ChevronRight size={14} />
          </button>
        ))}
      </section>
    </>
  );
}
