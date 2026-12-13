import { Plus } from "lucide-react";
import { age, reported, reportState, reportTone, status, type Device } from "../../../domain/fleet";
import { live, useHub } from "../../hub";
import { Attention } from "../overview/overview";
import { Credentials } from "../quick-view/credentials";
import { Badge, Detail } from "../../ui";
import { Records } from "../records";
import { ago, MachineName, reportLine } from "../shared";

const known = (m: Device, value: string) => (reported(m) ? value : "Unknown");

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
            <button type="button" className="action" onClick={() => open("Connect")}>
              <Plus size={15} /> Connect client
            </button>
          )}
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
            { label: "Apply", cell: (m) => status(m.host)?.apply.state ?? known(m, m.revision) },
            { label: "Timer", cell: (m) => known(m, m.timer) },
            { label: "Upgrade", cell: (m) => known(m, m.upgrade) },
            {
              label: "Last report",
              className: (m) => (m.host ? `aside ${reportTone[reportState(m.host, now).kind]}` : "aside"),
              cell: (m) => (m.host ? reportLine(reportState(m.host, now), now) : age(m.syncMinutes * 60)),
            },
          ]}
        />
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
