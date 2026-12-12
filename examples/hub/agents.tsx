import { useEffect, useState } from "react";
import { ArrowUpRight, Bot, Check, ChevronRight, Database, Minus, Monitor, RefreshCw } from "lucide-react";
import { age } from "./fleet";
import { api, live, message, useHub } from "./hub";
import { Badge, Detail, Metric, Modal } from "./ui";
import { group, inspect, type Category, type Inspection } from "./inventory";
import { Editor, sampleCatalog, type DraftProps } from "./editor";
import type { Catalog } from "./server/github";

export type { Drafts } from "./editor";

function Report({ row, close }: { row: Inspection; close: () => void }) {
  const { open } = useHub();
  const { machine, profiles } = row;
  return (
    <Modal title={machine.name + " · Agents"} close={close}>
      <Detail name="Profile">{machine.profile}</Detail>
      <Detail name="Applied revision">
        <code>{machine.revision}</code>
      </Detail>
      {machine.host?.info?.configHead && (
        <Detail name="Config checkout">
          <code>{machine.host.info.configHead.slice(0, 10)}</code>
        </Detail>
      )}
      {!profiles.length && <p className="empty">Configure agent directories on the worker or send a rig report.</p>}
      {profiles.map((p) => (
        <div key={p.agent}>
          <h3>{p.agent}</h3>
          <Detail name="Instructions">{p.files === null ? "Unknown" : p.files ? "Aligned" : "Differs"}</Detail>
          <Detail name="Skills">{p.skills === null ? "Unknown" : p.skills ? "Aligned" : "Differ"}</Detail>
          <p>{p.observations.join(" ")}</p>
        </div>
      ))}
      <div className="actions">
        <button
          className="action"
          onClick={() => {
            close();
            open(machine);
          }}
        >
          Machine details <ChevronRight size={14} />
        </button>
      </div>
    </Modal>
  );
}

function Inventory({ rows, catalog }: { rows: Inspection[]; catalog?: Catalog }) {
  const { devices, now } = useHub();
  const [selected, select] = useState("");
  const names = [...new Set(rows.flatMap((r) => r.machine.agents))];
  const row = rows.find((r) => r.machine.name === selected);
  const elapsed = (m: Inspection["machine"]) => {
    if (!m.host) return m.syncMinutes * 60;
    const timestamp = m.host.info?.inventory?.length
      ? (m.host.observed ?? -Infinity)
      : (m.host.history[0]?.at ?? -Infinity);
    return (now - timestamp) / 1000;
  };
  return (
    <>
      <div className="section-title inventory-title">
        <h2>Agent inventory</h2>
        <small>{age(Math.min(...devices.map(elapsed)))}</small>
      </div>
      {!devices.length ? (
        <p className="empty">Connect a machine to see the instructions and skills it reports.</p>
      ) : (
        <div className="grid-scroll">
          <table className="inventory">
            <thead>
              <tr>
                <th>Machine</th>
                <th>Status</th>
                {names.map((n) => (
                  <th key={n}>{n}</th>
                ))}
                <th>Observed</th>
                <th />
              </tr>
            </thead>
            <tbody>
              {rows.map(({ machine: m, profiles, tone, label }) => (
                <tr key={m.name} className="row" onClick={() => select(m.name)}>
                  <td>
                    <button className="inline">
                      <Badge machine={m} small />
                      {m.name}
                    </button>
                  </td>
                  <td className={tone}>{label}</td>
                  {names.map((n) => {
                    const profile = profiles.find((p) => p.agent === n);
                    const differs = profile && (profile.files === false || profile.skills === false);
                    return (
                      <td key={n} title={profile?.observations.join(" ")}>
                        {!profile ? (
                          <Minus size={16} aria-label="Not configured" />
                        ) : differs ? (
                          <b className="amber" aria-label="Differs">
                            !
                          </b>
                        ) : profile.files && profile.skills ? (
                          <Check className="green" size={18} aria-label="Aligned" />
                        ) : (
                          <span className="muted" aria-label="Unknown">
                            ?
                          </span>
                        )}
                      </td>
                    );
                  })}
                  <td className="numeric">{age(elapsed(m))}</td>
                  <td>
                    <ChevronRight size={15} />
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}
      {row && <Report row={row} close={() => select("")} />}
      {live && !catalog && (
        <p className="explain">
          Rig reports show linked and missing skills. Connect the config repository and report agent directories to
          compare content.
        </p>
      )}
    </>
  );
}

function Rollout({ changes }: { changes: Catalog["changes"] }) {
  const { devices } = useHub();
  if (!changes.length) return null;
  return (
    <section className="rollout">
      <h2>Review and rollout</h2>
      {changes.map((change) => (
        <details key={change.number}>
          <summary>
            <span>
              #{change.number} · {change.path}
            </span>
            <span className={change.state === "merged" ? "green" : "blue"}>
              {change.state}
              {change.merge && ` · ${change.applied.length} / ${devices.length} applied`}
            </span>
          </summary>
          <Detail name="Branch">{change.branch}</Detail>
          {change.merge && (
            <Detail name="Merge">
              <code>{change.merge.slice(0, 10)}</code>
            </Detail>
          )}
          {change.merge &&
            devices.map((m) => {
              const applied = change.applied.includes(m.name);
              return (
                <Detail key={m.name} name={m.name}>
                  <span className={applied ? "green" : "muted"}>
                    {applied
                      ? "Applied"
                      : change.checkedOut.includes(m.name)
                        ? "Checked out"
                        : change.unknown.includes(m.name)
                          ? "Unknown"
                          : "Pending"}
                  </span>
                </Detail>
              );
            })}
          {change.url && (
            <a className="blue more inline" href={change.url} target="_blank" rel="noreferrer">
              View pull request <ArrowUpRight size={16} />
            </a>
          )}
        </details>
      ))}
    </section>
  );
}

export function Agents(props: DraftProps) {
  const { devices, real, revision, refresh, now } = useHub();
  const [catalog, setCatalog] = useState<Catalog | undefined>(live ? undefined : sampleCatalog);
  const [error, setError] = useState("");
  const [editing, edit] = useState<Category | null>(null);
  const [inventory, showInventory] = useState(false);
  useEffect(() => {
    if (!real?.config) return;
    let stopped = false;
    let timer: number;
    async function read() {
      try {
        const config = await api<Catalog>("config");
        if (!stopped) {
          setCatalog(config);
          setError("");
        }
      } catch (e) {
        if (!stopped) setError(message(e));
      }
      if (!stopped) timer = window.setTimeout(read, 60_000);
    }
    void read();
    return () => {
      stopped = true;
      clearTimeout(timer);
    };
  }, [real?.config, revision]);
  const rows = devices.map((m) => inspect(m, catalog));
  const profiles = rows.flatMap((r) => r.profiles);
  const reporting = devices.filter(
    (m) =>
      !m.host ||
      (m.age < 45 && m.host.info?.inventory?.length && !m.host.info.inventoryError) ||
      (m.host.history[0] && now - m.host.history[0].at < m.host.interval * 3000),
  ).length;
  const aligned = (key: "files" | "skills") => `${profiles.filter((p) => p[key]).length} / ${profiles.length}`;
  const alignmentNote = (key: "files" | "skills") => {
    const unknown = profiles.filter((p) => p[key] === null).length;
    return unknown ? `Profiles aligned · ${unknown} unknown` : "Profiles aligned";
  };
  const categories: Category[] = ["Instructions", "Configs", "Skills"];
  return (
    <>
      <div className="metrics compact">
        <Metric icon={Monitor} label="Reporting" value={`${reporting} / ${devices.length}`} sub="Managed machines" />
        <Metric icon={Bot} label="Profiles" value={profiles.length} sub="Configured agents" />
        <Metric icon={Database} label="Managed files" value={aligned("files")} sub={alignmentNote("files")} />
        <Metric icon={Check} label="Skills" value={aligned("skills")} sub={alignmentNote("skills")} />
      </div>
      <Inventory rows={rows} catalog={catalog} />
      {error && (
        <div className="notice" role="alert">
          {error}{" "}
          <button className="blue" onClick={refresh}>
            Retry
          </button>
        </div>
      )}
      {catalog ? (
        <>
          <div className="baseline">
            <span>
              Baseline <code>{catalog.base.slice(0, 10)}</code>
            </span>
            {categories
              .filter((category) => catalog.files.some((f) => group(f.path) === category))
              .map((category) => {
                const dirty = Object.entries(props.drafts).some(
                  ([p, draft]) => group(p) === category && draft.text !== draft.original,
                );
                return (
                  <button key={category} onClick={() => edit(category)}>
                    {category}
                    {dirty && <span className="amber"> · Draft</span>} <ArrowUpRight size={15} />
                  </button>
                );
              })}
            <button onClick={() => showInventory(true)}>
              Inventory <ArrowUpRight size={15} />
            </button>
            <small>
              {live ? (
                <button className="inline" onClick={refresh}>
                  <RefreshCw size={13} />
                  Refresh baseline
                </button>
              ) : (
                "Sample config"
              )}
            </small>
          </div>
          {catalog.files.length === 0 && (
            <p className="empty">The repository has no supported agent files. Check the paths under common/agents.</p>
          )}
          <Rollout changes={catalog.changes} />
          {editing && (
            <Editor {...props} catalog={catalog} category={editing} close={() => edit(null)} refresh={refresh} />
          )}
          {inventory && (
            <Modal title="Managed files" close={() => showInventory(false)} wide>
              <p>
                {catalog.repo} · {catalog.files.length} files in the baseline
              </p>
              {catalog.files.map((f) => (
                <Detail key={f.path} name={f.path}>
                  <code>{f.sha.slice(0, 10)}</code>
                </Detail>
              ))}
            </Modal>
          )}
        </>
      ) : (
        !error &&
        (real?.config ? (
          <p className="empty">Loading config baseline…</p>
        ) : (
          <section className="unavailable">
            <h2>Connect a config repository</h2>
            <p>Set the GitHub repository and token file in the hub settings to review and propose changes.</p>
            <pre>
              {JSON.stringify(
                { github: { repo: "owner/config", branch: "main", tokenFile: "/run/secrets/github" } },
                null,
                2,
              )}
            </pre>
          </section>
        ))
      )}
    </>
  );
}
