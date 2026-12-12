import { useState } from "react";
import {
  ArrowDown,
  ArrowUp,
  ArrowUpRight,
  ChartNoAxesColumn,
  ChevronRight,
  Clock3,
  Coins,
  GitBranch,
  Layers,
  MessagesSquare,
  Monitor,
  Search,
} from "lucide-react";
import { age, count, total } from "./fleet";
import { Pilot, RouterReadings, RouterCalls } from "./router";
import { MatchedCalls, Timeline } from "./timeline";
import { live, useHub } from "./hub";
import { Chart } from "./chart";
import { Detail, Metric, Modal, Tabs } from "./ui";
import type { SessionList } from "./server/sources";

const usd = (n: number) => n.toLocaleString("en-US", { style: "currency", currency: "USD" });
const palette = ["var(--bar-blue)", "var(--bar-green)", "#ad9ad8", "#e7b874", "#de9086", "#66b6c8"];

function Unavailable({ name, error }: { name: "Turnstash" | "CLIProxyAPI"; error?: string }) {
  const turnstash = name === "Turnstash";
  return (
    <section className="unavailable">
      <h2>
        {name} {error ? "could not refresh" : "is not connected"}
      </h2>
      <p>
        {error ??
          `Set the ${turnstash ? "turnstash" : "router"} section of the hub settings and restart the service.`}
      </p>
      <pre>
        {JSON.stringify(
          turnstash
            ? { turnstash: { url: "https://turnstash.example", tokenFile: "/run/secrets/turnstash" } }
            : { router: { url: "https://proxy.example", keyFile: "/run/secrets/router" } },
          null,
          2,
        )}
      </pre>
      <p>
        {turnstash
          ? "The hub reads aggregated usage and session metadata, excluding titles and message content."
          : "The hub reads the model list and measures response time. Give it a model API key if required."}
      </p>
      <a className="blue inline" href="/demo" target="_blank" rel="noreferrer">
        Open the sample fleet <ArrowUpRight size={15} />
      </a>
    </section>
  );
}

export function Router() {
  const {
    sources: { router, traffic },
  } = useHub();
  const [query, setQuery] = useState("");
  const catalog = router?.data;
  if (!catalog && !traffic)
    return (
      <>
        <Pilot />
        <Unavailable name="CLIProxyAPI" error={router?.error} />
      </>
    );
  const models = catalog?.models ?? [];
  const owners = Object.entries(Object.groupBy(models, (m) => m.owned_by || "Unspecified"))
    .map(([name, list]) => ({ name, list: list ?? [] }))
    .sort((a, b) => b.list.length - a.list.length);
  const needle = query.trim().toLowerCase();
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
            {owners.map(({ name, list }, i) => (
              <i
                key={name}
                style={{ flex: list.length, background: palette[i % palette.length] }}
                title={`${name} · ${list.length} ${list.length === 1 ? "model" : "models"}`}
              />
            ))}
          </div>
          {owners.map(({ name, list }, i) => {
            const shown = list.filter((m) => !needle || (name + " " + m.id).toLowerCase().includes(needle));
            if (!shown.length) return null;
            return (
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
            );
          })}
          {!models.some((m) => ((m.owned_by || "Unspecified") + " " + m.id).toLowerCase().includes(needle)) && (
            <p className="empty">No models found.</p>
          )}
        </>
      )}
    </>
  );
}

const usageBy = ["Models", "Machines", "Projects", "Subscriptions"] as const;

export function Tokens() {
  const {
    sources: { turnstash },
    now,
    devices,
    open,
  } = useHub();
  const [by, setBy] = useState<(typeof usageBy)[number]>("Models");
  const usage = turnstash?.data;
  if (!usage) return <Unavailable name="Turnstash" error={turnstash?.error} />;
  const { overall, daily, byMachine, byModel, byProject, subscriptions } = usage;
  const recent = daily.toSorted((a, b) => a.date.localeCompare(b.date)).slice(-14);
  const peak = Math.max(...recent.map((d) => d.inputTokens + d.outputTokens), 0);
  const ranked = byModel.toSorted((a, b) => b.costUsd - a.costUsd);
  const machines = new Map(devices.map((d) => [live ? d.host?.info?.turnstashId : d.name, d]));
  return (
    <>
      <div className="metrics compact">
        <Metric
          icon={ArrowDown}
          label="Input tokens"
          value={count(overall.inputTokens)}
          sub={`${count(overall.cacheReadTokens)} cache reads`}
        />
        <Metric
          icon={ArrowUp}
          label="Output tokens"
          value={count(overall.outputTokens)}
          sub={`${count(overall.reasoningTokens)} reasoning`}
        />
        <Metric
          icon={ChartNoAxesColumn}
          label="Requests"
          value={count(overall.requests)}
          sub={`${count(overall.conversations)} sessions`}
        />
        <Metric
          icon={Coins}
          label="API estimate"
          value={usd(overall.costUsd)}
          sub={`${overall.unpricedRequests} unpriced requests`}
        />
      </div>
      <div className="overview-columns">
        <Chart
          title="Daily tokens"
          labels={["Input", "Output"]}
          samples={recent.map((d) => [d.inputTokens, d.outputTokens])}
          dates={recent.map((d) => d.date.slice(5))}
          format={(n) => (n === null ? "N/A" : count(n))}
          peak={`Peak day · ${count(peak)}`}
          controls={<small>{age((now - turnstash.at) / 1000)}</small>}
          caption="Turnstash · Last 14 days"
          detail={usage.dailyError ?? `Daily totals · ${usage.timeZone ?? "UTC"}`}
        />
        <section>
          <div className="section-title">
            <h2>API estimate by model</h2>
            <small>Last 24 hours</small>
          </div>
          {ranked.slice(0, 5).map((model, i) => (
            <div className="disk" key={i}>
              <span>{model.modelId}</span>
              <b>{usd(model.costUsd)}</b>
              <progress aria-label={model.modelId} value={model.costUsd} max={overall.costUsd || 1} />
            </div>
          ))}
          {!ranked.length && <p className="empty">No model usage reported.</p>}
        </section>
      </div>
      <div className="section-title searchable">
        <h2>Usage · Last 24 hours</h2>
        <Tabs label="Group usage" choices={usageBy} value={by} onChange={setBy} />
      </div>
      <div className="grid-scroll">
        {by === "Models" && (
          <table>
            <thead>
              <tr>
                <th>Model</th>
                <th>Route</th>
                <th>Requests</th>
                <th>Input</th>
                <th>Output</th>
                <th>Cache read</th>
                <th>Cache write</th>
                <th>API estimate</th>
              </tr>
            </thead>
            <tbody>
              {ranked.map((m, i) => (
                <tr key={i}>
                  <td>
                    <b>{m.modelId}</b>
                  </td>
                  <td>{m.route ?? "N/A"}</td>
                  {[m.requests, m.inputTokens, m.outputTokens, m.cacheReadTokens, m.cacheWriteTokens].map(
                    (n, k) => (
                      <td className="numeric" key={k}>
                        {n.toLocaleString()}
                      </td>
                    ),
                  )}
                  <td className="numeric">{usd(m.costUsd)}</td>
                </tr>
              ))}
            </tbody>
          </table>
        )}
        {by === "Machines" && (
          <table>
            <thead>
              <tr>
                <th>Machine</th>
                <th>Rig worker</th>
                <th>Collector</th>
                <th>Sessions</th>
                <th>Last seen</th>
                <th>API estimate</th>
              </tr>
            </thead>
            <tbody>
              {byMachine.map((m) => {
                const machine = machines.get(m.id);
                return (
                  <tr key={m.id}>
                    <td>
                      {m.name}
                      <small className="machine-id">{m.id !== m.name ? m.id : ""}</small>
                    </td>
                    <td>
                      {machine ? (
                        <button className="blue inline" onClick={() => open(machine)}>
                          {machine.name} <ChevronRight size={14} />
                        </button>
                      ) : (
                        "Not linked"
                      )}
                    </td>
                    <td>
                      {m.agentVersion ?? "N/A"}
                      <small className="machine-id">{[m.os, m.arch].filter(Boolean).join(" · ")}</small>
                    </td>
                    <td>{m.conversations}</td>
                    <td>{m.lastSeenAt ? age((now - Date.parse(m.lastSeenAt)) / 1000) : "Never"}</td>
                    <td>{usd(m.costUsd)}</td>
                  </tr>
                );
              })}
            </tbody>
          </table>
        )}
        {by === "Projects" &&
          (byProject?.length ? (
            <table>
              <thead>
                <tr>
                  <th>Project</th>
                  <th>Sessions</th>
                  <th>Requests</th>
                  <th>API estimate</th>
                </tr>
              </thead>
              <tbody>
                {byProject
                  .toSorted((a, b) => b.costUsd - a.costUsd)
                  .map((f, i) => (
                    <tr key={i}>
                      <td>{f.projectKey}</td>
                      <td>{f.conversations}</td>
                      <td>{f.requests.toLocaleString()}</td>
                      <td>{usd(f.costUsd)}</td>
                    </tr>
                  ))}
              </tbody>
            </table>
          ) : (
            <p className="empty">Turnstash reported no project totals for this period.</p>
          ))}
        {by === "Subscriptions" &&
          (subscriptions?.length ? (
            <table>
              <thead>
                <tr>
                  <th>Agent</th>
                  <th>Plans</th>
                  <th>Prorated plan cost</th>
                  <th>API equivalent</th>
                </tr>
              </thead>
              <tbody>
                {subscriptions.map((s) => (
                  <tr key={s.provider}>
                    <td>{s.provider}</td>
                    <td>{s.plans.join(", ") || "No plan"}</td>
                    <td>
                      {s.planCosts
                        .map((c) =>
                          c.amount.toLocaleString("en-US", {
                            style: "currency",
                            currency: c.currency,
                            currencyDisplay: "code",
                          }),
                        )
                        .join(" + ") || "N/A"}
                    </td>
                    <td>{usd(s.apiUsd)}</td>
                  </tr>
                ))}
              </tbody>
            </table>
          ) : (
            <p className="empty">No subscription data. Set up plans in Turnstash to compare costs.</p>
          ))}
      </div>
      {by === "Subscriptions" && !!subscriptions?.length && (
        <p className="explain">
          Turnstash prorates your plans over this period. The API equivalent estimates what the same usage would
          cost at API rates. Each amount keeps its original currency.
        </p>
      )}
      {by === "Machines" && live && (
        <p className="explain">
          Set the worker’s <code>turnstashId</code> to the ID under its Turnstash name. Last seen reflects contact
          with Turnstash. A shared session can appear on multiple machines.
        </p>
      )}
    </>
  );
}

type Session = SessionList["sessions"][number];
function duration(s: Session) {
  const seconds = Math.max(0, Math.round((Date.parse(s.endedAt) - Date.parse(s.startedAt)) / 1000));
  return seconds < 60
    ? `${seconds}s`
    : seconds < 3600
      ? `${Math.floor(seconds / 60)}m ${seconds % 60}s`
      : `${Math.floor(seconds / 3600)}h ${Math.floor(seconds / 60) % 60}m`;
}

export function Traces() {
  const {
    sources: { turnstash, traces, traffic },
    now,
    traceId,
    setTraceId,
  } = useHub();
  const [query, setQuery] = useState("");
  const data = traces?.data;
  if (!data) return <Unavailable name="Turnstash" error={traces?.error} />;
  const selected = data.sessions.find((s) => s.id === traceId);
  const calls = new Map(traffic?.sessions.map((s) => [s.name, s]));
  const names = new Map(turnstash?.data?.byMachine.map((m) => [m.id, m.name]));
  const machines = (s: Session) => s.machineIds.map((id) => names.get(id) ?? id).join(", ") || "Unknown";
  const sessions = data.sessions.filter((s) =>
    [s.provider, s.projectKey, s.id, s.gitBranch, machines(s)]
      .join(" ")
      .toLowerCase()
      .includes(query.trim().toLowerCase()),
  );
  return (
    <>
      <div className="metrics compact">
        <Metric
          icon={MessagesSquare}
          label="Sessions"
          value={sessions.length}
          sub={`${data.sessions.length} recent records`}
        />
        <Metric
          icon={GitBranch}
          label="Projects"
          value={new Set(sessions.map((s) => s.projectKey).filter(Boolean)).size}
          sub="Across these sessions"
        />
        <Metric
          icon={Monitor}
          label="Machines"
          value={new Set(sessions.flatMap((s) => s.machineIds)).size}
          sub="Seen by Turnstash"
        />
        <Metric
          icon={Clock3}
          label="Requests"
          value={count(total(sessions, (s) => s.requestCount))}
          sub={`${usd(total(sessions, (s) => s.costUsd))} API estimate`}
        />
      </div>
      <div className="section-title searchable separated">
        <h2>Session traces</h2>
        <label className="search">
          <Search size={15} />
          <input
            type="search"
            placeholder="Project, machine or agent"
            aria-label="Filter traces"
            value={query}
            onChange={(e) => setQuery(e.target.value)}
          />
        </label>
      </div>
      <div className="grid-scroll">
        <table>
          <thead>
            <tr>
              <th>Project</th>
              <th>Agent</th>
              <th>Machine</th>
              <th>Duration</th>
              <th>Requests</th>
              {traffic && <th>Proxy calls · 1h</th>}
              <th>API estimate</th>
              <th>Last activity</th>
            </tr>
          </thead>
          <tbody>
            {sessions.map((s) => (
              <tr className="row" key={s.id} onClick={() => setTraceId(s.id)}>
                <td>
                  <button>{s.projectKey || s.id.slice(0, 10)}</button>
                  <small>{s.gitBranch || s.id.slice(0, 10)}</small>
                </td>
                <td>{s.provider}</td>
                <td>{machines(s)}</td>
                <td>{duration(s)}</td>
                <td>{s.requestCount}</td>
                {traffic && <td>{calls.get(s.id)?.count ?? "N/A"}</td>}
                <td>{usd(s.costUsd)}</td>
                <td>
                  {age((now - Date.parse(s.endedAt)) / 1000)} <ChevronRight size={14} />
                </td>
              </tr>
            ))}
          </tbody>
        </table>
      </div>
      {!sessions.length && <p className="empty">No matching sessions.</p>}
      {selected && (
        <Modal wide title={selected.projectKey || "Session trace"} close={() => setTraceId(null)}>
          <p>{selected.id}</p>
          <div className="session-columns">
            <section>
              <h3>Turnstash</h3>
              <Detail name="Provider">{selected.provider}</Detail>
              <Detail name="Machines">{machines(selected)}</Detail>
              <Detail name="Branch">{selected.gitBranch ?? "Not recorded"}</Detail>
              <Detail name="Start">{new Date(selected.startedAt).toLocaleString()}</Detail>
              <Detail name="Last activity">{new Date(selected.endedAt).toLocaleString()}</Detail>
              <Detail name="Messages">{selected.messageCount}</Detail>
              <Detail name="Requests">{selected.requestCount}</Detail>
              <Detail name="API estimate">{usd(selected.costUsd)}</Detail>
              <MatchedCalls calls={calls.get(selected.id)} />
              {data.url && (
                <div className="actions">
                  <a
                    href={data.url.replace(/\/$/, "") + "/conversations/" + encodeURIComponent(selected.id)}
                    target="_blank"
                    rel="noreferrer"
                    className="action"
                  >
                    Open in Turnstash <ArrowUpRight size={15} />
                  </a>
                </div>
              )}
            </section>
            <section>
              <Timeline key={selected.id} session={selected} />
            </section>
          </div>
        </Modal>
      )}
    </>
  );
}
