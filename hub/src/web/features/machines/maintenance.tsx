import { keepPreviousData, useQuery } from "@tanstack/react-query";
import { Plus } from "../../ui/icons";
import { reported, reportState, reportTone, rigStatus, type Device } from "../../../domain/fleet";
import { requests, useHub } from "../../hub";
import { Attention } from "../overview/overview";
import { Credentials } from "../quick-view/credentials";
import { Badge } from "../../ui";
import { Records } from "../records";
import { ago, MachineName, reportLine } from "../shared";

const known = (m: Device, value: string) => (reported(m) ? value : "Unknown");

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
  const reports = (log.data?.reports ?? []).flatMap((r) => {
    const machine = machines.get(r.id);
    return machine ? [{ ...r, machine }] : [];
  });
  return (
    <>
      <section>
        <div className="section-title">
          <h2>Rig maintenance</h2>
          <button type="button" className="action" onClick={() => open("Connect")}>
            <Plus size={15} /> Connect client
          </button>
        </div>
        <Records
          rows={devices}
          id={(m) => m.name}
          open={open}
          columns={[
            { label: "Machine", cell: (m) => <MachineName machine={m} /> },
            { label: "Rig", cell: (m) => m.version },
            {
              label: "Sync",
              className: (m) => {
                if (!reported(m)) {
                  return "muted";
                }
                return m.sync === "ok" ? "green" : "amber";
              },
              cell: (m) => known(m, m.sync),
            },
            { label: "Apply", cell: (m) => rigStatus(m.host)?.apply ?? known(m, m.revision) },
            { label: "Timer", cell: (m) => known(m, m.timer) },
            { label: "Upgrade", cell: (m) => known(m, m.upgrade) },
            {
              label: "Last report",
              className: (m) => `aside ${reportTone[reportState(m.host, now).kind]}`,
              cell: (m) => reportLine(reportState(m.host, now), now),
            },
          ]}
        />
      </section>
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
          <h3>Workers</h3>
          {devices.map((m) => (
            <Credentials key={m.name} id={m.name} kind="worker" />
          ))}
          <h3>Submitters</h3>
          {real?.submitters.map((id) => (
            <Credentials key={id} id={id} kind="submitter" />
          ))}
        </section>
      </div>
      {reports.length > 0 && (
        <section>
          <h2>Recent reports</h2>
          {reports.slice(0, 20).map((r, i) => (
            <button type="button" key={i} className="link-row tw:max-md:flex-wrap" onClick={() => open(r.machine)}>
              <Badge small machine={r.machine} />
              <span className="tw:line-clamp-2" title={r.machine.name}>
                {r.machine.name} · {r.event} · {r.source} · {r.verdict}
              </span>
              <small>{r.summary}</small>
              <small className="tw:ml-auto">{ago(now, r.at)}</small>
            </button>
          ))}
        </section>
      )}
    </>
  );
}
