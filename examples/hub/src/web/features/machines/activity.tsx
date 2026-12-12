import { useMemo } from "react";
import {
  Activity as Pulse,
  Bot,
  Check,
  ChevronRight,
  CircleCheck,
  CircleDashed,
  Clock3,
  Layers,
  Monitor,
  Network,
  Route,
} from "lucide-react";
import type { Job } from "../../../contract";
import { lastHour, total, waveform } from "../../../domain/fleet";
import { routerHealth } from "../../../domain/traffic";
import { live, useHub } from "../../hub";
import { Badge, Detail, Meter, Metric } from "../../ui";

const sampleWave = (seed: number) => waveform(seed).map((n, i) => n * 0.19 + 0.52 + Math.sin(i / 7) * 0.17);
const sampleHistory = { running: sampleWave(93), queued: sampleWave(72) };

/** Jobs open at the end of each minute, split by whether they had started. The last minute ends now. */
function occupancy(jobs: readonly Job[], minutes: readonly number[], now: number) {
  const running = minutes.map(() => 0);
  const queued = minutes.map(() => 0);
  for (const job of jobs)
    for (const [i, start] of minutes.entries()) {
      const t = Math.min(start + 59999, now);
      if (job.created > t || (job.finished && job.finished <= t)) continue;
      if (job.started && job.started <= t) running[i]++;
      else queued[i]++;
    }
  return { running, queued };
}

function Sparkline({ values, gold = false }: { values: readonly number[]; gold?: boolean }) {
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

export function Activity() {
  const { devices, workload, jobs, sources, now, open, real } = useHub();
  const { running, queued, workers, projects, used, slots } = workload;
  const online = workers.filter((w) => w.state !== "Offline").length;
  const accepting = workers.some(
    (w) => w.state !== "Offline" && w.free && !w.machine.reserved && w.machine.free >= w.machine.reserve,
  );
  const window = lastHour(now);
  const stats = real?.jobStats;
  const history = useMemo(() => {
    if (!live) return sampleHistory;
    if (stats?.running.length === 60 && stats.queued.length === 60) return stats;
    return occupancy(jobs, lastHour(now), now);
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
  return (
    <>
      <div className="metrics activity-metrics">
        <Metric
          icon={Layers}
          label="Forge"
          value={running}
          unit="running"
          chart={<Sparkline values={history.running} />}
          onClick={() => open("Forge")}
        />
        <Metric
          icon={Clock3}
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
          {workers.map(({ machine: m, assigned, state }) => {
            const points = new Map(m.host?.readings.map((r) => [r.at, r.busy]));
            const data = live
              ? window.map((t) => points.get(t))
              : waveform(m.cores * 253, 60).map((n, i) =>
                  m.reserved
                    ? 0
                    : i === 59
                      ? assigned.length / m.slots
                      : Math.round((n * 0.7 + 0.3) * m.slots) / m.slots,
                );
            return (
              <button type="button" key={m.name} className="heat" onClick={() => open(m)}>
                <span className="inline">
                  <Badge small machine={m} />
                  <span className="tw:line-clamp-2" title={m.name}>
                    {m.name}
                  </span>
                </span>
                <span className="ticks">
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
                {state === "Reserved" || state === "Offline" ? (
                  <span className="amber">{state === "Reserved" ? "Held" : "Offline"}</span>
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
              <a href="#forge">
                Forge queue <ChevronRight size={16} />
              </a>
            </h2>
            <small className="inline">
              {accepting ? <Check size={16} className="green" /> : <Clock3 size={15} />}
              {accepting ? "Accepting jobs" : "Waiting for capacity"}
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
              <a className="queue-item" href={`#forge?project=${encodeURIComponent(p.name)}`} key={p.name}>
                <strong>{p.name}</strong>
                <ChevronRight size={16} />
                <small>
                  {active.length
                    ? active[0] + (active.length > 1 ? ` +${active.length - 1}` : "")
                    : `${p.waiting} waiting`}
                </small>
                <small className="blue">{p.progress}% finished</small>
                <progress value={p.progress} max={100} aria-label="Jobs finished" />
              </a>
            );
          })}
          <a className="more section-title" href="#forge">
            View all {projects.length} projects <ChevronRight size={15} />
          </a>
          <details>
            <summary>Coordinator details</summary>
            <Detail name="Available slots">
              {total(
                workers.filter(
                  (w) => w.state !== "Offline" && !w.machine.reserved && w.machine.free >= w.machine.reserve,
                ),
                (w) => w.free,
              )}
            </Detail>
            <Detail name="Waiting for a specific machine">
              {jobs.filter((j) => j.pin && j.state === "queued").length}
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
