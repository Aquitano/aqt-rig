import { useState } from "react";
import { ArrowUpRight, ChevronRight, Waypoints } from "lucide-react";
import { Chart } from "./chart";
import { age, count, lastHour, total } from "./fleet";
import { api, message, pilot, useHub } from "./hub";
import { routerHealth, type Call, type Traffic } from "./traffic";
import { Detail, Metric, Modal, Tabs } from "./ui";

const ms = (n: number | null) => (n === null ? "N/A" : n < 1000 ? `${n} ms` : `${(n / 1000).toFixed(2)} s`);
const success = (t: Pick<Traffic, "failed" | "count">) =>
  t.count ? `${((100 * (t.count - t.failed)) / t.count).toFixed(1)}%` : "N/A";
const charts = ["Inference", "Volume", "Catalog"] as const;
const filters = ["Recent", "Failed"] as const;
const breakdown = ["Providers", "Models"] as const;

export function Pilot() {
  const { refresh } = useHub();
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  async function send() {
    setBusy(true);
    setError("");
    try {
      await api("pilot", {});
      refresh();
    } catch (e) {
      setError(message(e));
    } finally {
      setBusy(false);
    }
  }
  if (!pilot) return null;
  return (
    <div className="notice pilot">
      <span>CLIProxyAPI uses a local test provider. Each run includes two successes and one HTTP 400.</span>
      <button className="action" disabled={busy} onClick={send}>
        {busy ? "Sending…" : "Run pilot again"}
      </button>
      {error && <span role="alert">{error}</span>}
    </div>
  );
}

export function RouterReadings() {
  const { sources, now } = useHub();
  const { router, traffic: t } = sources;
  const [mode, choose] = useState<(typeof charts)[number]>();
  const { state, tone } = routerHealth(sources, now);
  const show = mode ?? (t?.count ? "Inference" : "Catalog");
  const catalog = router?.data;
  const timings = catalog?.timings ?? [];
  const times = new Map(timings.map((s) => [s.at, s]));
  const requests = new Map(t?.timings.map((s) => [Number(s.name), s]));
  const checks = total(timings, (x) => x.checks);
  const mean = checks ? Math.round(total(timings, (x) => x.mean * x.checks) / checks) : null;
  const peak = checks ? Math.max(...timings.map((x) => x.peak)) : null;
  const minutes = lastHour(now);
  const controls = t ? <Tabs label="Router chart" choices={charts} value={show} onChange={choose} /> : null;
  const models = catalog?.models.length;
  const owners = new Set(catalog?.models.map((m) => m.owned_by || "Unspecified")).size;
  const since = router ? age((now - router.at) / 1000) : "";
  const observed = t?.seen ? age((now - t.seen) / 1000) : "Waiting";
  return (
    <>
      <div className="metrics framed compact">
        <Metric
          label="Models"
          value={models ?? "N/A"}
          sub={catalog ? `${owners} catalog ${owners === 1 ? "owner" : "owners"}` : "Catalog unavailable"}
        />
        {t ? (
          <>
            <Metric label="Calls" value={count(t.count)} sub={t.limited ? "Latest 20,000 calls" : "Last hour"} />
            <Metric label="Success" value={success(t)} sub={`${t.failed} failed`} />
            <Metric
              label="First token"
              value={ms(t.first)}
              sub={`Median · ${t.streams} ${t.streams === 1 ? "stream" : "streams"}`}
            />
          </>
        ) : (
          <>
            <Metric label="Model owners" value={owners} sub="CLIProxyAPI catalog" />
            <Metric label="Catalog checks" value={checks} sub="Last hour" />
            <Metric label="Peak latency" value={ms(peak)} sub="Catalog · Last hour" />
          </>
        )}
      </div>
      <div className="overview-columns router-columns">
        {show === "Catalog" ? (
          <Chart
            title="Catalog latency"
            controls={controls}
            labels={["Mean", "Peak"]}
            samples={minutes.map((at) => [times.get(at)?.mean ?? null, times.get(at)?.peak ?? null])}
            summary={[mean, peak]}
            peak={`Peak · ${ms(peak)}`}
            format={ms}
            caption="Model list · /v1/models"
            detail={`${checks} successful checks`}
          />
        ) : show === "Volume" ? (
          <Chart
            title="Call volume"
            controls={controls}
            labels={["Calls", "Failed"]}
            samples={minutes.map((at) => [requests.get(at)?.count ?? null, requests.get(at)?.failed ?? null])}
            summary={[t?.count ?? null, t?.failed ?? null]}
            peak="Per minute"
            format={(n) => (n === null ? "N/A" : count(n))}
            caption="Upstream executions"
            detail="Retries count separately"
          />
        ) : (
          <Chart
            title="Request latency"
            controls={controls}
            labels={["Median", "P95"]}
            samples={minutes.map((at) => [requests.get(at)?.p50 ?? null, requests.get(at)?.p95 ?? null])}
            summary={[t?.p50 ?? null, t?.p95 ?? null]}
            peak="Per minute"
            format={ms}
            caption="Successful calls"
            detail="P95 · 95th percentile"
          />
        )}
        <section>
          <div className="section-title">
            <h2>Model access</h2>
            <small>{since}</small>
          </div>
          <div className="provider-title section-title">
            <h2 className="inline">
              <Waypoints size={20} className="blue" /> CLIProxyAPI
            </h2>
            <span className={`status ${tone}`}>
              <i className="dot" />
              {state}
            </span>
          </div>
          <Detail name="Model catalog">
            {catalog
              ? `${models} listed · ${ms(timings.at(-1)?.mean ?? null)} avg`
              : (router?.error ?? "Not linked")}
          </Detail>
          <Detail name="Usage observer">{t ? observed : "Not configured"}</Detail>
          {t ? (
            <>
              <Detail name="Last call">
                {t.recent[0] ? age((now - t.recent[0].at) / 1000) : "No calls this hour"}
              </Detail>
              <Detail name="Events dropped">
                {t.seen === null ? (
                  "N/A"
                ) : (
                  <span className={t.dropped ? "amber" : ""}>{t.dropped} since start</span>
                )}
              </Detail>
            </>
          ) : (
            <>
              <Detail name="Model API key">{catalog?.auth ? "Configured" : "None supplied"}</Detail>
              <p className="explain">
                Connect the usage observer to measure inference. The catalog check only lists models.
              </p>
            </>
          )}
          {catalog?.panel && (
            <a className="section-title more green" target="_blank" rel="noreferrer" href={catalog.panel}>
              Manage router <ArrowUpRight size={16} />
            </a>
          )}
        </section>
      </div>
    </>
  );
}

export function RouterCalls({ data }: { data: Traffic }) {
  const { sources, now, open, setTraceId } = useHub();
  const [filter, choose] = useState<(typeof filters)[number]>("Recent");
  const [by, setBy] = useState<(typeof breakdown)[number]>("Providers");
  const [expanded, expand] = useState(false);
  const [active, select] = useState<Call | null>(null);
  const rows = filter === "Recent" ? data.recent : data.failures;
  const groups = by === "Providers" ? data.providers : data.models;
  const session = active?.sessionId ? sources.traces?.data?.sessions.find((s) => s.id === active.sessionId) : null;
  if (!data.count)
    return (
      <p className="empty">
        No model requests observed in the last hour. The hub never sends a paid model request to check
        availability.
      </p>
    );
  return (
    <section className="request-table">
      <div className="section-title">
        <h2>Request performance</h2>
        <small>
          Last hour · {count(data.input)} input · {count(data.output)} output
        </small>
        <Tabs label="Group requests" choices={breakdown} value={by} onChange={setBy} />
      </div>
      <div className="grid-scroll">
        <table>
          <thead>
            <tr>
              <th>{by === "Providers" ? "Provider" : "Model · Top 50"}</th>
              <th>Calls</th>
              <th>Success</th>
              <th>Median</th>
              <th>P95</th>
              <th>First token</th>
              <th>Cache reads</th>
            </tr>
          </thead>
          <tbody>
            {groups.map((item) => (
              <tr key={item.name}>
                <td>
                  <b>{item.name}</b>
                </td>
                <td>{item.count}</td>
                <td className={item.failed ? "amber" : "green"}>{success(item)}</td>
                <td>{ms(item.p50)}</td>
                <td>{ms(item.p95)}</td>
                <td>{ms(item.first)}</td>
                <td>{count(item.cached)}</td>
              </tr>
            ))}
          </tbody>
        </table>
      </div>
      <div className="section-title separated">
        <h2>Model calls</h2>
        <Tabs label="Call status" choices={filters} value={filter} onChange={choose} />
      </div>
      <div className="grid-scroll">
        <table>
          <thead>
            <tr>
              <th>Model</th>
              <th>Provider</th>
              <th>Result</th>
              <th>Latency</th>
              <th>First token</th>
              <th>Received</th>
            </tr>
          </thead>
          <tbody>
            {(expanded ? rows : rows.slice(0, 6)).map((call, i) => (
              <tr className="row" key={i} onClick={() => select(call)}>
                <td>
                  <button>{call.model}</button>
                  {call.alias && <small>Alias · {call.alias}</small>}
                </td>
                <td>{call.provider}</td>
                <td className={call.failed ? "amber" : "green"}>
                  {call.failed ? (call.code ? `HTTP ${call.code}` : "Failed") : "Success"}
                </td>
                <td>{ms(call.ms)}</td>
                <td>{ms(call.first ?? null)}</td>
                <td>
                  {age((now - call.at) / 1000)} <ChevronRight size={14} />
                </td>
              </tr>
            ))}
          </tbody>
        </table>
      </div>
      {!rows.length && <p className="empty">No failures this hour.</p>}
      {rows.length > 6 && (
        <button className="more blue" onClick={() => expand(!expanded)}>
          {expanded
            ? "Show fewer calls"
            : `Show latest ${rows.length} ${filter === "Failed" ? "failures" : "calls"}`}
        </button>
      )}
      {active && (
        <Modal title={active.model} close={() => select(null)}>
          <Detail name="Received">{new Date(active.at).toLocaleString()}</Detail>
          <Detail name="Requested as">{active.alias ?? active.model}</Detail>
          <Detail name="Provider">{active.provider}</Detail>
          <Detail name="Result">
            {active.failed ? (active.code ? `HTTP ${active.code}` : "Failed") : "Success"}
          </Detail>
          <Detail name="Latency">{ms(active.ms)}</Detail>
          <Detail name="First token">{ms(active.first ?? null)}</Detail>
          <Detail name="Input / output">
            {active.input.toLocaleString()} / {active.output.toLocaleString()}
          </Detail>
          <Detail name="Cached tokens">{active.cached.toLocaleString()}</Detail>
          {session ? (
            <button
              className="link-row more blue"
              onClick={() => {
                setTraceId(session.id);
                open("Traces");
              }}
            >
              Open Turnstash trace · {session.projectKey ?? session.provider}
              <ChevronRight size={14} />
            </button>
          ) : (
            <Detail name="Turnstash">
              {sources.traces?.data ? "No matching recent session" : (sources.traces?.error ?? "Not linked")}
            </Detail>
          )}
        </Modal>
      )}
    </section>
  );
}
