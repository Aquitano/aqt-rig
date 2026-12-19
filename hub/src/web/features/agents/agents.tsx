import { useState } from "react";
import { ArrowUpRight } from "lucide-react";
import { offline } from "../../../domain/fleet";
import { group, inspect, type Category } from "../../../domain/inventory";
import { message, useHub } from "../../hub";
import { Code, Detail, Metric, Modal } from "../../ui";
import { Bot, Database, Monitor, Refresh, Tick } from "../../ui/icons";
import { useAgentHosts, useCatalog } from "./catalog";
import { Editor, type DraftProps } from "./editor";
import { Inventory } from "./inventory";
import { Onboarding } from "../overview/overview";
import { Rollout } from "./rollout";

export type { Drafts } from "./editor";

const categories: Array<Category> = ["Instructions", "Configs", "Skills"];

export function Agents(props: DraftProps) {
  const { devices, now } = useHub();
  const { catalog, error, connected, refreshing, refresh } = useCatalog();
  const [editing, edit] = useState<Category | null>(null);
  const [inventory, showInventory] = useState(false);
  const held = useAgentHosts();
  const rows = devices.map((m) => inspect(m, held.get(m.name), catalog));
  const profiles = rows.flatMap((r) => r.profiles);
  const reporting = rows.filter(
    ({ machine: m, scanned }) =>
      (!offline(m) && scanned && !m.host.info?.inventoryError) ||
      (m.host.lastReport && now - m.host.lastReport.at < m.host.interval * 3000),
  ).length;
  const aligned = (key: "files" | "skills") => `${profiles.filter((p) => p[key]).length} / ${profiles.length}`;
  const alignmentNote = (key: "files" | "skills") => {
    const unknown = profiles.filter((p) => p[key] === null).length;
    return unknown ? `Agent profiles · ${unknown} without data` : "Agent profiles";
  };
  return (
    <>
      {devices.length ? (
        <>
          <div className="metrics compact">
            <Metric icon={Monitor} label="Reporting" value={`${reporting} / ${devices.length}`} sub="Managed machines" />
            <Metric icon={Bot} label="Profiles" value={profiles.length} sub="Configured agents" />
            <Metric icon={Database} label="Instructions aligned" value={aligned("files")} sub={alignmentNote("files")} />
            <Metric icon={Tick} label="Skills aligned" value={aligned("skills")} sub={alignmentNote("skills")} />
          </div>
          <Inventory rows={rows} compared={!!catalog} />
        </>
      ) : (
        <Onboarding />
      )}
      {error && (
        <div className="notice" role="alert">
          {message(error)} {catalog && "Showing the last baseline."}{" "}
          <button type="button" className="blue" onClick={refresh}>
            Retry
          </button>
        </div>
      )}
      {catalog ? (
        <>
          <div className="baseline tw:flex tw:flex-wrap tw:items-center tw:gap-4.5 tw:py-[17px] tw:text-[14px] tw:text-muted tw:max-[760px]:gap-x-4 tw:max-[760px]:gap-y-3 tw:max-[760px]:text-[13px]">
            <span className="tw:max-[760px]:basis-full">
              Baseline <code>{catalog.base.slice(0, 10)}</code>
            </span>
            {categories.map((category) => {
              if (!catalog.files.some((f) => group(f.path) === category)) {
                return null;
              }
              const dirty = Object.entries(props.drafts).some(
                ([p, draft]) => group(p) === category && draft.text !== draft.original,
              );
              return (
                <button type="button" key={category} aria-haspopup="dialog" onClick={() => edit(category)}>
                  {category}
                  {dirty && <span className="amber"> · Draft</span>} <ArrowUpRight size={15} />
                </button>
              );
            })}
            <button type="button" aria-haspopup="dialog" onClick={() => showInventory(true)}>
              Inventory <ArrowUpRight size={15} />
            </button>
            <small className="tw:ml-auto tw:max-[760px]:ml-0">
              <button type="button" className="inline" disabled={refreshing} onClick={refresh}>
                <Refresh size={13} className={refreshing ? "tw:motion-safe:animate-spin" : ""} />
                Refresh baseline
              </button>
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
        (connected ? (
          <p className="empty" role="status">
            Loading config baseline…
          </p>
        ) : (
          <section className="unavailable">
            <h2>Connect a config repository</h2>
            <p>Set the GitHub repository and token file in the hub settings to review and propose changes.</p>
            <Code>
              {JSON.stringify(
                { github: { repo: "owner/config", branch: "main", tokenFile: "/run/secrets/github" } },
                null,
                2,
              )}
            </Code>
          </section>
        ))
      )}
    </>
  );
}
