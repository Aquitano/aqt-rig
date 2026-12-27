import { capacity, diskUsed, type Device } from "../../../domain/fleet";
import { useHub } from "../../hub";
import { Traffic } from "../../ui/chart";
import { Onboarding } from "../overview/overview";
import { Records } from "../records";
import { ago, MachineName } from "../shared";

export const diskLow = (m: Device) =>
  m.host.findings.some((f) => f.code === "disk-below-reserve" || f.code === "disk-nearly-full");

/** How full the machine's volume is, amber while the hub reports a disk finding for it. */
export function DiskUse({ machine: m }: { machine: Device }) {
  const used = diskUsed(m);
  return (
    <span className={diskLow(m) ? "disk-use amber" : "disk-use"}>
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
      {disks.length > 0 && (
        <div className="section-title">
          <small className={low ? "amber" : ""}>{low ? `${low} below reserve` : "Every disk is above its reserve"}</small>
        </div>
      )}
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
      <p className="explain">A worker below its reserve takes no new job.</p>
      {disks.length > 0 && (
        <Traffic
          memory="fleet"
          choices={disks}
          initial={disks.find((m) => m.host.findings.some((f) => f.code.startsWith("disk-")))?.name}
        />
      )}
    </section>
  );
}
