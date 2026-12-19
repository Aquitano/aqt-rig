import { Link } from "@tanstack/react-router";
import { useMemo } from "react";
import { Check, ChevronRight, CircleCheck, CircleDashed } from "lucide-react";
import { minutes, total } from "../../../domain/fleet";
import { occupancy } from "../../../domain/job-history";
import { routerHealth } from "../../../domain/traffic";
import { paths, useHub } from "../../hub";
import { Badge, Detail, Meter, Metric } from "../../ui";
import { Anvil, Bot, Clock, Monitor, Network, Pulse, Route } from "../../ui/icons";
import { Onboarding } from "../overview/overview";
import { accepting } from "../shared";
import { holdOf, workerWord } from "../words";

function Sparkline({ values, gold = false }: { values: ReadonlyArray<number>; gold?: boolean }) {
  const max = Math.max(...values, 1);
  return (
    <svg className={gold ? "spark amber" : "spark blue"} viewBox="0 0 120 32" aria-hidden="true">
      <polyline
        stroke="currentColor"
        strokeWidth="1.8"
        points={values.map((n, i) => `${2 * i + 1},${29 - (26 * n) / max}`).join(" ")}
        fill="none"
      />
    </svg>
  );
}

function busySummary(data: ReadonlyArray<number | undefined>) {
  const reported = data.filter((n) => n !== undefined);
  if (!reported.length) {
    return "No report in the last hour";
  }
  const average = reported.reduce((sum, n) => sum + n, 0) / reported.length;
  return `${Math.round(average * 100)}% busy on average, ${data.length - reported.length} of ${data.length} minutes without a report`;
}

export function Activity() {
  const { devices, workload, jobs, sources, now, open, real } = useHub();
  const { running, queued, workers, projects, used, slots } = workload;
  const online = workers.filter((w) => w.state !== "Offline").length;
  const takers = workers.filter(accepting);
  const stats = real?.jobStats;
  const history = useMemo(() => {
    if (stats?.running.length === 60 && stats.queued.length === 60) {
      return stats;
    }
    return occupancy(jobs, now);
  }, [stats, jobs, now]);
  const health = routerHealth(sources, now);
  const section = [
    {
      icon: Bot,
      title: "Agents",
      caption: `${total(devices, (m) => m.agents.length)} configured profiles`,
      ok: devices.some((m) => m.agents.length),
    },
    {
      icon: Network,
      title: "Router",
      caption: sources.traffic ? `${health.state} · ${sources.traffic.count} calls` : health.state,
      ok: health.tone === "green",
    },
    {
      icon: Route,
      title: "Traces",
      caption: sources.traces?.data
        ? `${sources.traces.data.sessions.length} recent sessions`
        : (sources.traces?.error ?? "No sessions"),
      ok: !!sources.traces?.data,
    },
  ] as const;
  if (!devices.length) {
    return <Onboarding />;
  }
  return (
    <>
      <div className="metrics activity-metrics">
        <Metric
          icon={Anvil}
          label="Forge"
          value={running}
          unit="running"
          chart={<Sparkline values={history.running} />}
          onClick={() => open("Forge")}
        />
        <Metric
          icon={Clock}
          label="Queue"
          value={queued}
          unit="waiting"
          chart={<Sparkline gold values={history.queued} />}
          onClick={() => open("Forge")}
        />
        <Metric
          icon={Monitor}
          label="Workers"
          value={online}
          unit={`/ ${workers.length} online`}
          chart={<Meter value={online} max={workers.length} />}
          onClick={() => open("Machines")}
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
      <div className="overview-columns activity">
        <section>
          <div className="section-title">
            <h2>Worker activity</h2>
            <small className="key">
              Idle <i />
              <i />
              <i />
              <i /> Busy
            </small>
          </div>
          <div className="heat heat-index">
            <span>Last hour</span>
            <span className="section-title">
              <span>−60m</span>
              <span>−30m</span>
              <span>Now</span>
            </span>
            <span>Slots</span>
          </div>
          {!workers.length && <p className="empty">No workers have advertised named jobs.</p>}
          {workers.map((w) => {
            const { machine: m, assigned, state } = w;
            const { label, tone } = workerWord(w);
            const hold = state === "Busy" && holdOf(w);
            const data = minutes(m.host, now).map((reading) => reading?.busy);
            return (
              <button type="button" key={m.name} className="heat" onClick={() => open(m)}>
                <span className="inline">
                  <Badge small machine={m} />
                  <span className="tw:min-w-0">
                    <span className="tw:line-clamp-2" title={m.name}>
                      {m.name}
                    </span>
                    {hold && <small className={`tw:block ${hold.tone}`}>{hold.label}</small>}
                  </span>
                </span>
                <span className="ticks">
                  <span className="tw:sr-only">{busySummary(data)}</span>
                  {data.map((n, i) => (
                    <i
                      key={i}
                      title={`${59 - i}m ago · ${n === undefined ? "No report" : Math.round(n * 100) + "% busy"}`}
                      style={{
                        opacity: n === undefined ? 0 : n === 0 ? 1 : 0.24 + n * 0.76,
                        background: n === 0 ? "var(--track)" : undefined,
                      }}
                    />
                  ))}
                </span>
                {state !== "Busy" && state !== "Ready" ? (
                  <span className={tone}>{label}</span>
                ) : (
                  <span className="blue">
                    {assigned.length} / {m.slots}
                  </span>
                )}
              </button>
            );
          })}
          {!!workers.length && (
            <details>
              <summary>Worker details</summary>
              {workers.map((w) => (
                <Detail key={w.machine.name} name={w.machine.name}>
                  {w.machine.system} · {w.assigned.map((j) => j.task).join(", ") || w.state}
                </Detail>
              ))}
            </details>
          )}
        </section>
        <section>
          <div className="section-title">
            <h2>
              <Link to={paths.Forge}>
                Forge queue <ChevronRight size={16} />
              </Link>
            </h2>
            <small className="inline">
              {takers.length ? <Check size={16} className="green" /> : <Clock />}
              {takers.length ? "Accepting jobs" : "Waiting for capacity"}
            </small>
          </div>
          {!projects.length && <p className="empty">Add named jobs to a worker to populate the queue.</p>}
          {projects.slice(0, 4).map((p) => {
            const active = [
              ...new Set(
                workers.filter((w) => w.assigned.some((j) => j.project === p.name)).map((w) => w.machine.name),
              ),
            ];
            return (
              <Link className="queue-item" to={paths.Forge} search={{ project: p.name }} key={p.name}>
                <strong>{p.name}</strong>
                <ChevronRight size={16} />
                <small>
                  {active.length
                    ? active[0] + (active.length > 1 ? ` +${active.length - 1}` : "")
                    : `${p.waiting} waiting`}
                </small>
              </Link>
            );
          })}
          <Link className="more section-title" to={paths.Forge}>
            View all {projects.length} projects <ChevronRight size={15} />
          </Link>
          <details>
            <summary>Coordinator details</summary>
            <Detail name="Available slots">{total(takers, (w) => w.free)}</Detail>
            <Detail name="Waiting for a specific machine">
              {total(stats?.queuedByProject ?? [], (queue) => queue.pinned)}
            </Detail>
            <Detail name="Publishing">{workload.publishing}</Detail>
          </details>
        </section>
      </div>
      <div className="service-strip">
        {section.map(({ icon: Icon, title, caption, ok }) => (
          <button type="button" key={title} className="inline" onClick={() => open(title)}>
            <Icon size={20} className="blue" />
            <span>
              <b>{title}</b>
              <small>{caption}</small>
            </span>
            {ok ? <CircleCheck size={18} className="green" /> : <CircleDashed size={18} className="muted" />}
          </button>
        ))}
      </div>
    </>
  );
}
