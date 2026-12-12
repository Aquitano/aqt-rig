import { useState } from "react";
import {
  Activity as Pulse,
  Bot,
  Check,
  ChevronRight,
  CircleCheck,
  CircleDashed,
  Clock3,
  Database,
  HardDrive,
  Layers,
  Monitor,
  Network,
  Plus,
  Route,
  TriangleAlert,
} from "lucide-react";
import { age, capacity, io, lastHour, percent, rate, status, total, waveform, type Device } from "./fleet";
import { live, useHub } from "./hub";
import { Attention, Onboarding } from "./overview";
import { Credentials } from "./quick-view";
import { Traffic } from "./chart";
import { Badge, Detail, Meter, Metric, Tabs } from "./ui";
import { routerHealth } from "./traffic";

const modes = ["Resources", "Transfers", "Thermals"] as const;
type Mode = (typeof modes)[number];
const columns = {
  Resources: ["CPU", "Memory", "GPU", "Disk free"],
  Transfers: ["Disk read", "Disk write", "Received", "Sent"],
  Thermals: ["CPU", "GPU", "Fan", "Power"],
};

function values(m: Device, mode: Mode, revision: number, now: number) {
  const temperature = (n: number | null) => (n === null ? "N/A" : `${Math.round(n)} °C`);
  switch (mode) {
    case "Resources":
      return [
        percent(m.cpu),
        m.memory ? `${percent(m.ram)} of ${capacity(m.memory)}` : "N/A",
        percent(m.gpu),
        m.total ? capacity(m.free) : "N/A",
      ];
    case "Transfers": {
      const current = m.host?.info?.sample;
      const disk = current ? [current.read, current.write] : io(m, revision, now).at(-1)!;
      return [...disk.map(rate), rate(m.received), rate(m.sent)];
    }
    case "Thermals":
      return [
        temperature(m.cpuTemp),
        temperature(m.gpuTemp),
        m.host ? percent(m.fan) : m.fan ? `${m.fan} rpm` : "N/A",
        m.power,
      ];
  }
}

export function Machines() {
  const [mode, setMode] = useState<Mode>("Resources");
  const { devices, revision, now, open, sources } = useHub();
  const showArchive = !live || devices.some((d) => d.host?.info?.turnstashId);
  const archive = new Map(sources.turnstash?.data?.byMachine.map((m) => [m.id, m]));
  function lastSeen(machine: Device) {
    const id = live ? machine.host?.info?.turnstashId : machine.name;
    if (!id) return "Not linked";
    const record = archive.get(id);
    if (!record) return "N/A";
    return record.lastSeenAt ? age((now - Date.parse(record.lastSeenAt)) / 1000) : "Never";
  }
  if (!devices.length) return <Onboarding />;
  return (
    <section className="machines">
      <div className="section-title">
        <h2 className="inline">
          Fleet telemetry <small>{age(Math.min(...devices.map((m) => m.age)))}</small>
        </h2>
        <Tabs label="Telemetry" choices={modes} value={mode} onChange={setMode} />
      </div>
      <div className="grid-scroll">
        <table>
          <thead>
            <tr>
              <th>Machine</th>
              {columns[mode].map((c) => (
                <th key={c}>{c}</th>
              ))}
              <th>Rig sync</th>
              {showArchive && <th>Turnstash</th>}
            </tr>
          </thead>
          <tbody>
            {devices.map((m) => (
              <tr key={m.name} className="row" onClick={() => open(m)}>
                <td>
                  <button className="inline">
                    <Badge machine={m} />
                    <span>
                      {m.name}
                      <small>
                        <i className={m.age < 45 ? "dot green" : "dot amber"} /> {age(m.age)}
                      </small>
                    </span>
                  </button>
                </td>
                {values(m, mode, revision, now).map((value, i) => (
                  <td className={value === "N/A" || m.age >= 45 ? "numeric muted" : "numeric"} key={i}>
                    {value}
                  </td>
                ))}
                <td className={m.sync === "ok" ? "numeric" : "numeric amber"}>{age(m.syncMinutes * 60)}</td>
                {showArchive && <td className="numeric">{lastSeen(m)}</td>}
              </tr>
            ))}
          </tbody>
        </table>
      </div>
      <div className="section-title page-note">
        <small>
          Open a machine for reports, disk traffic and Forge settings. N/A means the machine did not report this
          reading.
        </small>
        {live && (
          <button className="blue inline" onClick={() => open("Connect")}>
            <Plus size={16} />
            Connect machine
          </button>
        )}
      </div>
    </section>
  );
}

export function Storage() {
  const { devices, open } = useHub();
  const disks = devices.filter((m) => m.total > 0);
  const low = disks.filter((m) => m.free < m.reserve);
  if (!devices.length) return <Onboarding />;
  if (!disks.length)
    return <p className="empty">The worker reports its home volume by default. Waiting for the first reading.</p>;
  const [free, unit] = capacity(total(disks, (m) => m.free)).split(" ");
  const [size, measure] = capacity(total(disks, (m) => m.total)).split(" ");
  return (
    <>
      <div className="metrics compact">
        <Metric
          icon={HardDrive}
          label="Volumes"
          value={disks.length}
          sub={`${devices.length} enrolled machines`}
        />
        <Metric icon={Database} label="Capacity" value={size} unit={measure} sub="Monitored volumes" />
        <Metric icon={Pulse} label="Free space" value={free} unit={unit} sub="Available to workers" />
        <Metric
          icon={TriangleAlert}
          label="Below reserve"
          value={low.length}
          sub="New jobs paused"
          color={low.length ? "var(--amber)" : "var(--blue)"}
        />
      </div>
      <div className="overview-columns volumes">
        <Traffic choices={disks} />
        <section>
          <div className="section-title">
            <h2>Space used</h2>
            <small>Free / total</small>
          </div>
          {disks.map((m) => (
            <button key={m.name} className="disk" onClick={() => open(m)}>
              <span className="inline">
                <Badge small machine={m} />
                {m.name} <small>{m.volume}</small>
              </span>
              <span className={m.free < m.reserve ? "amber" : ""}>
                {capacity(m.free)} / {capacity(m.total)}
              </span>
              <progress value={m.total - m.free} max={m.total} aria-label={`${m.name} space used`} />
            </button>
          ))}
        </section>
      </div>
      <h2>Disk reserves</h2>
      <div className="grid-scroll">
        <table>
          <thead>
            <tr>
              <th>Machine</th>
              <th>Volume</th>
              <th>Reserve</th>
              <th>Above reserve</th>
              <th>Worker</th>
              <th>Observed</th>
            </tr>
          </thead>
          <tbody>
            {disks.map((m) => (
              <tr className="row" key={m.name} onClick={() => open(m)}>
                <td>
                  <button className="inline">
                    <Badge small machine={m} />
                    {m.name}
                  </button>
                </td>
                <td>{m.volume}</td>
                <td>{capacity(m.reserve)}</td>
                <td>{capacity(Math.max(0, m.free - m.reserve))}</td>
                <td className={m.free < m.reserve ? "amber" : "muted"}>
                  {m.free < m.reserve ? "Held for disk space" : m.slots ? "Within reserve" : "Telemetry only"}
                </td>
                <td>{age(m.age)}</td>
              </tr>
            ))}
          </tbody>
        </table>
      </div>
    </>
  );
}

function Sparkline({ values, gold = false }: { values: number[]; gold?: boolean }) {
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
  const { devices, workload, jobs, sources, now, open } = useHub();
  const { running, queued, workers, projects, used, slots } = workload;
  const online = workers.filter((w) => w.state !== "Offline").length;
  const accepting = workers.some(
    (w) => w.state !== "Offline" && w.free && !w.machine.reserved && w.machine.free >= w.machine.reserve,
  );
  const window = lastHour(now);
  const minutes = window.map((t) => Math.min(t + 59999, now));
  const history = (waiting: boolean) =>
    !live
      ? waveform(waiting ? 72 : 93).map((n, i) => n * 0.19 + 0.52 + Math.sin(i / 7) * 0.17)
      : minutes.map(
          (t) =>
            jobs.filter(
              (j) =>
                j.created <= t &&
                (!j.finished || j.finished > t) &&
                (waiting ? !j.started || j.started > t : j.started && j.started <= t),
            ).length,
        );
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
          chart={<Sparkline values={history(false)} />}
          onClick={() => open("Forge")}
        />
        <Metric
          icon={Clock3}
          label="Queue"
          value={queued}
          unit="waiting"
          chart={<Sparkline gold values={history(true)} />}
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
              <button key={m.name} className="heat" onClick={() => open(m)}>
                <span className="inline">
                  <Badge small machine={m} />
                  {m.name}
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
          <button key={title} className="inline" onClick={() => open(title)}>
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

export function Maintenance() {
  const { devices, real, open, now } = useHub();
  const reports = devices
    .flatMap((m) => m.host?.history.map((r) => ({ ...r, machine: m })) ?? [])
    .sort((a, b) => b.at - a.at);
  return (
    <>
      <section>
        <div className="section-title">
          <h2>Rig maintenance</h2>
          {live && (
            <button className="action" onClick={() => open("Connect")}>
              <Plus size={15} /> Connect client
            </button>
          )}
        </div>
        <div className="grid-scroll">
          <table>
            <thead>
              <tr>
                <th>Machine</th>
                <th>Rig</th>
                <th>Sync</th>
                <th>Apply</th>
                <th>Timer</th>
                <th>Upgrade</th>
                <th>Last report</th>
              </tr>
            </thead>
            <tbody>
              {devices.map((m) => (
                <tr key={m.name} className="row" onClick={() => open(m)}>
                  <td>
                    <button className="inline">
                      <Badge small machine={m} />
                      {m.name}
                    </button>
                  </td>
                  <td>{m.version}</td>
                  <td className={m.sync === "ok" ? "green" : "amber"}>{m.sync}</td>
                  <td>{status(m.host)?.apply.state ?? m.revision}</td>
                  <td>{m.timer}</td>
                  <td>{m.upgrade}</td>
                  <td>{age(m.host ? (now - (m.host.history[0]?.at ?? -Infinity)) / 1000 : m.syncMinutes * 60)}</td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      </section>
      <div className="overview-columns maintenance">
        <Attention all />
        {live ? (
          <section>
            <div className="section-title">
              <h2>Client access</h2>
              <small>{devices.length + (real?.submitters.length ?? 0)} tokens</small>
            </div>
            <p className="explain">
              Revoking a worker removes it from the fleet and marks its active jobs as lost. Its report history
              stays in the hub.
            </p>
            <h3>Workers</h3>
            {devices.map((m) => (
              <Credentials key={m.name} id={m.name} kind="worker" />
            ))}
            <h3>Submitters</h3>
            {real?.submitters.map((id) => (
              <Credentials key={id} id={id} kind="submitter" />
            ))}
          </section>
        ) : (
          <section>
            <h2>Sample access</h2>
            <p className="explain">
              In the live hub you can create individual tokens for collectors and agents, and revoke them here.
            </p>
            {devices.map((m) => (
              <Detail key={m.name} name={m.name}>
                {m.profile} · {m.system}
              </Detail>
            ))}
          </section>
        )}
      </div>
      {reports.length > 0 && (
        <section>
          <h2>Recent reports</h2>
          {reports.slice(0, 20).map((r, i) => (
            <button key={i} className="link-row" onClick={() => open(r.machine)}>
              <Badge small machine={r.machine} />
              {r.machine.name} · {r.event} · {r.source} · {r.verdict}
              <small>{r.summary}</small>
              <small>{age((now - r.at) / 1000)}</small>
            </button>
          ))}
        </section>
      )}
    </>
  );
}
