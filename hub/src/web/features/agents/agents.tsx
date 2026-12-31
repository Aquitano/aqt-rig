import { useState } from "react";
import { Link } from "@tanstack/react-router";
import { ArrowUpRight } from "lucide-react";
import { group, inspect, type Category } from "../../../domain/inventory";
import { message, paths, useHub } from "../../hub";
import { Detail, Modal } from "../../ui";
import { Refresh } from "../../ui/icons";
import { useAgentHosts, useCatalog } from "./catalog";
import { useDrafts } from "./drafts";
import { Editor } from "./editor";
import { Inventory } from "./inventory";
import { Onboarding } from "../overview/overview";
import { Rollout } from "./rollout";

const categories: Array<Category> = ["Instructions", "Configs", "Skills"];

export function Agents() {
  const { drafts } = useDrafts();
  const { devices } = useHub();
  const { catalog, error, connected, refreshing, refresh } = useCatalog();
  const [editing, edit] = useState<Category | null>(null);
  const [inventory, showInventory] = useState(false);
  const { hosts, error: inventoryError } = useAgentHosts();
  const rows = devices.map((m) => inspect(m, hosts?.get(m.name), catalog));
  const comparison = !connected ? "off" : catalog && hosts ? "ready" : error || inventoryError ? "unavailable" : "loading";
  return (
    <>
      {!connected && devices.length > 0 && (
        <p className="explain tw:mb-4">
          Argus can show which machines have other instructions or skills than your config repository, and propose changes as pull
          requests. Link the repository in{" "}
          <Link className="tw:text-blue tw:underline" to={paths.Integrations}>
            Settings › Integrations
          </Link>
          . Until then nothing is compared.
        </p>
      )}
      {devices.length ? <Inventory rows={rows} comparison={comparison} /> : <Onboarding />}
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
          <div className="baseline tw:flex tw:flex-wrap tw:items-center tw:gap-4.5 tw:py-[17px] tw:text-(length:--fs) tw:text-muted tw:max-[760px]:gap-x-4 tw:max-[760px]:gap-y-3 tw:max-[760px]:text-[13px]">
            <span className="tw:max-[760px]:basis-full">
              Baseline <code>{catalog.base.slice(0, 10)}</code>
            </span>
            {categories.map((category) => {
              if (!catalog.files.some((f) => group(f.path) === category)) {
                return null;
              }
              const dirty = Object.entries(drafts).some(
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
            <Editor catalog={catalog} category={editing} close={() => edit(null)} refresh={refresh} />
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
        connected && (
          <p className="empty" role="status">
            Loading config baseline…
          </p>
        )
      )}
    </>
  );
}
