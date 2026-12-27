import { absent, reportState, rigStatus, type Device } from "../../../domain/fleet";
import { useHub } from "../../hub";
import { Onboarding } from "../overview/overview";
import { Records } from "../records";
import { ago, MachineName, reportLine } from "../shared";
import {
  applyStates,
  named,
  reportStates,
  syncStates,
  timerStates,
  upgradeStates,
  type Word,
} from "../words";

type Status = NonNullable<ReturnType<typeof rigStatus>>;

/** A Rig state column: its word from the machine's last full status, or a dash without one. */
function state(label: string, read: (rig: Status) => Word) {
  const word = (m: Device) => {
    const rig = rigStatus(m.host);
    return rig ? read(rig) : { label: absent, tone: "muted" as const };
  };
  return { label, className: (m: Device) => word(m).tone, cell: (m: Device) => word(m).label };
}

export function Rig() {
  const { devices, open, now } = useHub();
  if (!devices.length) {
    return <Onboarding />;
  }
  const newest = Math.max(0, ...devices.map((m) => m.host.lastReport?.at ?? 0));
  return (
    <section>
      <Records
        rows={devices}
        id={(m) => m.name}
        open={open}
        columns={[
          { label: "Machine", cell: (m) => <MachineName machine={m} /> },
          { label: "Rig", className: (m) => (m.version === absent ? "muted" : ""), cell: (m) => m.version.split(" ", 1)[0] },
          { label: "Config", className: (m) => (m.revision === absent ? "muted" : ""), cell: (m) => <code>{m.revision}</code> },
          state("Sync", (rig) => named(syncStates, rig.sync)),
          state("Apply", (rig) => named(applyStates, rig.apply)),
          state("Timer", (rig) => named(timerStates, rig.timer)),
          state("Upgrade", (rig) => named(upgradeStates, rig.upgrade)),
          {
            label: "Last report",
            className: (m) => `aside ${reportStates[reportState(m.host, now).kind].tone}`,
            cell: (m) => reportLine(reportState(m.host, now), now),
          },
        ]}
      />
      <p className="explain">
        {newest > 0 ? `Newest report ${ago(now, newest)}. ` : "No report yet. "}
        Open a machine for its findings, the reports that changed something and the full report.
      </p>
    </section>
  );
}
