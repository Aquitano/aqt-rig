import { capacity, total } from "../../../domain/fleet";
import { useHub } from "../../hub";
import { Onboarding } from "../overview/overview";
import { Traffic } from "../../ui/chart";
import { Badge, Metric } from "../../ui";
import { Database, HardDrive, Pulse, Warning } from "../../ui/icons";
import { Records } from "../records";
import { ago, MachineName } from "../shared";
import { blocks } from "../words";

export function Storage() {
  const { devices, open, now } = useHub();
  const disks = devices.filter((m) => m.total > 0);
  const low = disks.filter((m) => m.free < m.reserve);
  if (!devices.length) {
    return <Onboarding />;
  }
  if (!disks.length) {
    return <p className="empty">The worker reports its home volume by default. Waiting for the first reading.</p>;
  }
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
          icon={Warning}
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
      <Records
        rows={disks}
        id={(m) => m.name}
        open={open}
        columns={[
          { label: "Machine", cell: (m) => <MachineName machine={m} /> },
          { label: "Volume", cell: (m) => m.volume },
          { label: "Reserve", numeric: true, cell: (m) => capacity(m.reserve) },
          { label: "Above reserve", numeric: true, cell: (m) => capacity(Math.max(0, m.free - m.reserve)) },
          {
            label: "Worker",
            className: (m) => `tw:max-md:col-span-full ${m.free < m.reserve ? "amber" : "muted"}`,
            cell: (m) => (m.free < m.reserve ? blocks.disk : m.slots ? "Within reserve" : "Telemetry only"),
          },
          { label: "Observed", className: "aside", cell: (m) => ago(now, m.host.seen) },
        ]}
      />
    </>
  );
}
