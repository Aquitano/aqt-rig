import { Activity as Pulse, Database, HardDrive, TriangleAlert } from "lucide-react";
import { age, capacity, total } from "../../../domain/fleet";
import { useHub } from "../../hub";
import { Onboarding } from "../overview/overview";
import { Traffic } from "../../ui/chart";
import { Badge, Metric } from "../../ui";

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
        <Traffic memory="storage" choices={disks} />
        <section>
          <div className="section-title">
            <h2>Space used</h2>
            <small>Free / total</small>
          </div>
          {disks.map((m) => (
            <button type="button" key={m.name} className="disk" onClick={() => open(m)}>
              <span className="inline" title={m.name}>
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
      <div className="tw:overflow-x-auto">
        <table className="records">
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
                  <button type="button" className="inline">
                    <Badge small machine={m} />
                    <span className="tw:line-clamp-2 tw:wrap-anywhere" title={m.name}>
                      {m.name}
                    </span>
                  </button>
                </td>
                <td data-label="Volume">{m.volume}</td>
                <td data-label="Reserve">{capacity(m.reserve)}</td>
                <td data-label="Above reserve">{capacity(Math.max(0, m.free - m.reserve))}</td>
                <td
                  data-label="Worker"
                  className={`tw:max-md:col-span-full ${m.free < m.reserve ? "amber" : "muted"}`}
                >
                  {m.free < m.reserve ? "Held for disk space" : m.slots ? "Within reserve" : "Telemetry only"}
                </td>
                <td data-label="Observed" className="aside">
                  {age(m.age)}
                </td>
              </tr>
            ))}
          </tbody>
        </table>
      </div>
    </>
  );
}
