import { capacity, type Device } from "../../../domain/fleet";
import { useHub } from "../../hub";
import { Onboarding } from "../overview/overview";
import { Records } from "../records";
import { ago, MachineName } from "../shared";

/** How full the machine's volume is, amber while the hub reports a disk finding for it. */
export function DiskUse({ machine: m }: { machine: Device }) {
  const used = 100 - Math.floor((100 * m.free) / m.total);
  const low = m.host.findings.some((f) => f.code === "disk-below-reserve" || f.code === "disk-nearly-full");
  return (
    <span className={low ? "disk-use amber" : "disk-use"}>
      <progress value={used} max={100} aria-label={`Disk used on ${m.name}`} />
      <b>{used}%</b>
    </span>
  );
}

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
          Disk space {low > 0 && <small className="amber">{low} below reserve</small>}
        </h2>
      </div>
      {disks.length ? (
        <Records
          rows={disks}
          id={(m) => m.name}
          open={open}
          columns={[
            { label: "Machine", cell: (m) => <MachineName machine={m} /> },
            { label: "Used", cell: (m) => <DiskUse machine={m} /> },
            {
              label: "Free",
              numeric: true,
              className: (m) => (m.free < m.reserve ? "amber" : ""),
              cell: (m) => `${capacity(m.free)} of ${capacity(m.total)}`,
            },
            { label: "Reserve", numeric: true, cell: (m) => capacity(m.reserve) },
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
