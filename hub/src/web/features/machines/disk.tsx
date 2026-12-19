import { capacity } from "../../../domain/fleet";
import { useHub } from "../../hub";
import { Onboarding } from "../overview/overview";
import { Records } from "../records";
import { ago, MachineName } from "../shared";
import { blocks } from "../words";

export function Disk() {
  const { devices, open, now } = useHub();
  if (!devices.length) {
    return <Onboarding />;
  }
  const disks = devices.filter((m) => m.total > 0);
  const low = disks.filter((m) => m.free < m.reserve).length;
  return (
    <section>
      <div className="section-title">
        <h2 className="inline">
          Disk reserves {low > 0 && <small className="amber">{low} below reserve</small>}
        </h2>
      </div>
      {disks.length ? (
        <Records
          rows={disks}
          id={(m) => m.name}
          open={open}
          columns={[
            { label: "Machine", cell: (m) => <MachineName machine={m} /> },
            { label: "Volume", cell: (m) => m.volume },
            {
              label: "Free",
              numeric: true,
              className: (m) => (m.free < m.reserve ? "amber" : ""),
              cell: (m) => `${capacity(m.free)} of ${capacity(m.total)}`,
            },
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
      ) : (
        <p className="empty">The worker reports its home volume by default. Waiting for the first reading.</p>
      )}
      <p className="explain">
        A worker below its reserve takes no new job. Open a machine for its disk traffic over the last hour.
      </p>
    </section>
  );
}
