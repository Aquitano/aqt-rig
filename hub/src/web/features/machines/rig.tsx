import { absent, reportState, rigStatus, type Device } from "../../../domain/fleet";
import { useHub } from "../../hub";
import { Onboarding } from "../overview/overview";
import { Records } from "../records";
import { ago, MachineName, reportLine, useMachines } from "../shared";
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
  // The worst comes first.
  const rank = (m: Device) => (rigStatus(m.host) ? ["muted", "", "amber", "red"].indexOf(word(m).tone) : null);
  return { label, by: rank, className: (m: Device) => word(m).tone, cell: (m: Device) => word(m).label };
}

export function Rig() {
  const { devices, open, now } = useHub();
  const listed = useMachines();
  if (!devices.length) {
    return <Onboarding />;
  }
  const newest = Math.max(0, ...devices.map((m) => m.host.lastReport?.at ?? 0));
  return (
    <section>
      <Records
        memory="rig"
        tools={listed.toggle}
        rows={listed.devices}
        id={(m) => m.name}
        open={open}
        columns={[
          { label: "Machine", by: (m) => m.name, cell: (m) => <MachineName machine={m} /> },
          { label: "Rig", by: (m) => (m.version === absent ? null : m.version), className: (m) => (m.version === absent ? "muted" : ""), cell: (m) => m.version.split(" ", 1)[0] },
          { label: "Config", by: (m) => (m.revision === absent ? null : m.revision), className: (m) => (m.revision === absent ? "muted" : ""), cell: (m) => <code>{m.revision}</code> },
          state("Sync", (rig) => named(syncStates, rig.sync)),
          state("Apply", (rig) => named(applyStates, rig.apply)),
          state("Timer", (rig) => named(timerStates, rig.timer)),
          state("Upgrade", (rig) => named(upgradeStates, rig.upgrade)),
          {
            label: "Last report",
            by: (m) => m.host.lastReport?.at ?? null,
            className: (m) => `aside ${reportStates[reportState(m.host, now).kind].tone}`,
            cell: (m) => reportLine(reportState(m.host, now), now),
          },
        ]}
      />
      {listed.none}
      <p className="explain">
        {newest > 0 ? `Newest report ${ago(now, newest)}. ` : "No report yet. "}
        Open a machine for its findings, the reports that changed something and the full report.
      </p>
      <p className="explain">
        Sync exchanges your config with the Git repository. Apply writes it to the machine. The timer does both on a
        schedule. Upgrade updates the installed packages.
      </p>
    </section>
  );
}
