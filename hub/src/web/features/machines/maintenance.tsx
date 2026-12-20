import { keepPreviousData, useQuery } from "@tanstack/react-query";
import { Plus } from "../../ui/icons";
import { absent, eventful, reportState, rigStatus, type Device } from "../../../domain/fleet";
import { requests, useHub } from "../../hub";
import { Attention, Onboarding } from "../overview/overview";
import { Credentials } from "../quick-view/credentials";
import { Badge } from "../../ui";
import { Records } from "../records";
import { ago, MachineName, reportLine } from "../shared";
import {
  applyStates,
  named,
  reportEvents,
  reportSources,
  reportStates,
  syncStates,
  timerStates,
  upgradeStates,
  verdicts,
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

export function Maintenance() {
  const { devices, real, open, now } = useHub();
  // The log changes only when a report arrives, which moves the newest report time of the fleet.
  const newest = Math.max(0, ...devices.map((m) => m.host.lastReport?.at ?? 0));
  const log = useQuery({
    queryKey: ["reports", newest],
    queryFn: ({ signal }) => requests.reports(signal),
    placeholderData: keepPreviousData,
  });
  const machines = new Map(devices.map((m) => [m.name, m]));
  const reports = eventful(
    (log.data?.reports ?? []).flatMap((r) => {
      const machine = machines.get(r.id);
      return machine ? [{ ...r, machine }] : [];
    }),
  );
  const row = (r: (typeof reports.shown)[number], i: number) => (
    <button type="button" key={i} className="link-row report tw:max-md:flex-wrap" onClick={() => open(r.machine)}>
      <Badge small machine={r.machine} />
      <span>
        <b>{r.machine.name}</b> · {reportEvents[r.event].label} · {reportSources[r.source].label} ·{" "}
        <span className={verdicts[r.verdict].tone}>{verdicts[r.verdict].label}</span>
        <small className="tw:block">{r.summary}</small>
      </span>
      <small className="tw:ml-auto">{ago(now, r.at)}</small>
    </button>
  );
  return (
    <>
      {devices.length ? (
        <section>
          <div className="section-title">
            <h2>Rig maintenance</h2>
            <button type="button" className="action" onClick={() => open("Connect")}>
              <Plus size={15} /> Connect machine
            </button>
          </div>
          <Records
            rows={devices}
            id={(m) => m.name}
            open={open}
            columns={[
              { label: "Machine", cell: (m) => <MachineName machine={m} /> },
              { label: "Rig", cell: (m) => m.version },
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
        </section>
      ) : (
        <Onboarding />
      )}
      <div className="overview-columns maintenance">
        <Attention all />
        <section>
          <div className="section-title">
            <h2>Client access</h2>
            <small>{devices.length + (real?.submitters.length ?? 0)} tokens</small>
          </div>
          <p className="explain">
            Revoking a worker removes it from the fleet and marks its active jobs as lost. Its report history stays
            in the hub.
          </p>
          {devices.length > 0 && <h3>Workers</h3>}
          {devices.map((m) => (
            <Credentials key={m.name} id={m.name} kind="worker" />
          ))}
          <h3>Submitters</h3>
          {real?.submitters.map((id) => (
            <Credentials key={id} id={id} kind="submitter" />
          ))}
        </section>
      </div>
      {reports.shown.length + reports.quiet.length > 0 && (
        <section>
          <h2>Recent reports</h2>
          {reports.shown.slice(0, 20).map(row)}
          {reports.quiet.length > 0 && (
            <details>
              <summary>
                {reports.quiet.length === 1
                  ? "1 report repeats its machine's previous result"
                  : `${reports.quiet.length} reports repeat their machine's previous result`}
              </summary>
              {reports.quiet.map(row)}
            </details>
          )}
        </section>
      )}
    </>
  );
}
