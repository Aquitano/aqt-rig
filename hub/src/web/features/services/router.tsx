import { ChevronRight } from "lucide-react";
import { useHub, usePreference } from "../../hub";
import { Stack } from "../../ui/icons";
import { Pilot } from "./pilot";
import { RouterCalls } from "./router-calls";
import { RouterReadings } from "./router-readings";
import { Search } from "../shared";
import { Unavailable } from "./unavailable";
import { count } from "../../../domain/fleet";
import { success, successTone } from "./format";

const palette = ["var(--bar-blue)", "var(--bar-green)", "#ad9ad8", "#e7b874", "#de9086", "#66b6c8"];

export function Router() {
  const {
    sources: { router, traffic },
  } = useHub();
  const [query, setQuery] = usePreference("router.models", "");
  const catalog = router?.data;
  if (!catalog && !traffic) {
    return (
      <>
        <Pilot />
        <Unavailable name="CLIProxyAPI" error={router?.error} />
      </>
    );
  }
  const calls = new Map(traffic?.models.map((m) => [m.name, m]));
  const listed = new Set(catalog?.models.map((m) => m.id));
  const models = [
    ...(catalog?.models ?? []).map((m) => ({ id: m.id, owner: m.owned_by || "Unspecified" })),
    ...(traffic?.models ?? []).filter((m) => !listed.has(m.name)).map((m) => ({ id: m.name, owner: "Not in the catalog" })),
  ].map((m) => ({ ...m, calls: calls.get(m.id) }));
  const needle = query.trim().toLowerCase();
  const owners = Object.entries(Object.groupBy(models, (m) => m.owner))
    .map(([name, list = []]) => ({
      name,
      list,
      calls: list.reduce((sum, m) => sum + (m.calls?.count ?? 0), 0),
      shown: list
        .filter((m) => !needle || (name + " " + m.id).toLowerCase().includes(needle))
        .toSorted((a, b) => (b.calls?.count ?? 0) - (a.calls?.count ?? 0) || a.id.localeCompare(b.id)),
    }))
    .sort((a, b) => b.calls - a.calls || b.list.length - a.list.length);
  return (
    <>
      <Pilot />
      <RouterReadings />
      {traffic && <RouterCalls data={traffic} />}
      {models.length > 0 && (
        <>
          <div className="section-title searchable">
            <h2>Models</h2>
            <Search label="Filter models" value={query} onChange={setQuery} />
          </div>
          <div className="coverage" aria-hidden="true">
            {owners.map(({ name, list, shown }, i) => (
              <i
                key={name}
                className={`tw:transition-opacity tw:duration-200 tw:motion-reduce:transition-none ${shown.length ? "" : "tw:opacity-25"}`}
                style={{ flex: list.length, background: palette[i % palette.length] }}
              />
            ))}
          </div>
          {owners.map(({ name, list, shown, calls: used }, i) =>
            shown.length ? (
              <details className="owner" key={name + needle} open={!!needle}>
                <summary>
                  <span className="inline">
                    <span className="disc" style={{ color: palette[i % palette.length] }}>
                      <Stack />
                    </span>
                    <b>{name}</b>
                  </span>
                  <span>
                    {shown.length} <small>{shown.length === 1 ? "model" : "models"}</small>
                  </span>
                  <small>{Math.round((100 * list.length) / models.length)}% of the list</small>
                  <span className={used ? "" : "muted"}>{traffic ? `${count(used)} calls · 1h` : ""}</span>
                  <ChevronRight size={15} />
                </summary>
                <div className="model-list">
                  {shown.map((m) => (
                    <span key={m.id}>
                      <code>{m.id}</code>
                      {traffic && (
                        <small className={m.calls ? successTone(m.calls) : "muted"}>
                          {m.calls ? `${count(m.calls.count)} calls · ${success(m.calls)} ok` : "No calls"}
                        </small>
                      )}
                    </span>
                  ))}
                </div>
              </details>
            ) : null,
          )}
          {!owners.some((owner) => owner.shown.length) && <p className="empty">No models found.</p>}
        </>
      )}
    </>
  );
}
