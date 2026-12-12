import { Plus } from "lucide-react";
import { age, status } from "../../../domain/fleet";
import { live, useHub } from "../../hub";
import { Attention } from "../overview/overview";
import { Credentials } from "../quick-view/credentials";
import { Badge, Detail } from "../../ui";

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
        <div className="tw:overflow-x-auto">
          <table className="records">
            <thead>
              <tr>
                <th>Machine</th>
                <th>Rig</th>
                <th>Sync</th>
                <th>Apply</th>
                <th>Timer</th>
                <th>Upgrade</th>
                <th>Last report</th>
              </tr>
            </thead>
            <tbody>
              {devices.map((m) => (
                <tr key={m.name} className="row" onClick={() => open(m)}>
                  <td>
                    <button type="button" className="inline">
                      <Badge small machine={m} />
                      <span className="tw:line-clamp-2 tw:wrap-anywhere" title={m.name}>
                        {m.name}
                      </span>
                    </button>
                  </td>
                  <td data-label="Rig">{m.version}</td>
                  <td data-label="Sync" className={m.sync === "ok" ? "green" : "amber"}>{m.sync}</td>
                  <td data-label="Apply">{status(m.host)?.apply.state ?? m.revision}</td>
                  <td data-label="Timer">{m.timer}</td>
                  <td data-label="Upgrade">{m.upgrade}</td>
                  <td data-label="Last report" className="aside">
                    {age(m.host ? (now - (m.host.history[0]?.at ?? -Infinity)) / 1000 : m.syncMinutes * 60)}
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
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
              <small className="tw:ml-auto">{age((now - r.at) / 1000)}</small>
            </button>
          ))}
        </section>
      )}
    </>
  );
}
