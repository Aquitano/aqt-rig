import { ChevronRight, Layers, Search } from "lucide-react";
import { useHub, usePreference } from "../../hub";
import { Pilot } from "./pilot";
import { RouterCalls } from "./router-calls";
import { RouterReadings } from "./router-readings";
import { Unavailable } from "./unavailable";

const palette = ["var(--bar-blue)", "var(--bar-green)", "#ad9ad8", "#e7b874", "#de9086", "#66b6c8"];

export function Router() {
  const {
    sources: { router, traffic },
  } = useHub();
  const [query, setQuery] = usePreference("router.models", "");
  const catalog = router?.data;
  if (!catalog && !traffic)
    return (
      <>
        <Pilot />
        <Unavailable name="CLIProxyAPI" error={router?.error} />
      </>
    );
  const models = catalog?.models ?? [];
  const needle = query.trim().toLowerCase();
  const owners = Object.entries(Object.groupBy(models, (m) => m.owned_by || "Unspecified"))
    .map(([name, list = []]) => ({
      name,
      list,
      shown: list.filter((m) => !needle || (name + " " + m.id).toLowerCase().includes(needle)),
    }))
    .sort((a, b) => b.list.length - a.list.length);
  return (
    <>
      <Pilot />
      <RouterReadings />
      {traffic && <RouterCalls data={traffic} />}
      {catalog && (
        <>
          <div className="section-title searchable">
            <h2>Model coverage</h2>
            <label className="search">
              <Search size={15} />
              <input
                aria-label="Filter models"
                type="search"
                value={query}
                placeholder="Filter models"
                onChange={(e) => setQuery(e.target.value)}
              />
            </label>
          </div>
          <div className="coverage">
            {owners.map(({ name, list, shown }, i) => (
              <i
                key={name}
                className={`tw:transition-opacity tw:duration-200 tw:motion-reduce:transition-none ${shown.length ? "" : "tw:opacity-25"}`}
                style={{ flex: list.length, background: palette[i % palette.length] }}
                title={`${name} · ${list.length} ${list.length === 1 ? "model" : "models"}`}
              />
            ))}
          </div>
          {owners.map(({ name, list, shown }, i) =>
            shown.length ? (
              <details className="owner" key={name + needle} open={!!needle}>
                <summary>
                  <span className="inline">
                    <span className="disc" style={{ color: palette[i % palette.length] }}>
                      <Layers size={18} />
                    </span>
                    <b>{name}</b>
                  </span>
                  <span>
                    {shown.length} <small>{shown.length === 1 ? "model" : "models"}</small>
                  </span>
                  <small>{Math.round((100 * list.length) / models.length)}% of catalog</small>
                  <span className="green inline">
                    <i className="dot" />
                    Listed
                  </span>
                  <ChevronRight size={15} />
                </summary>
                <div className="model-list">
                  {shown.map((m, j) => (
                    <code key={j}>{m.id}</code>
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
