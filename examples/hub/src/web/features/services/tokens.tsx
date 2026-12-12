import { ArrowDown, ArrowUp, ChartNoAxesColumn, ChevronRight, Coins } from "lucide-react";
import type { Turnstash } from "../../../contract";
import { age, count } from "../../../domain/fleet";
import { live, useHub, usePreference } from "../../hub";
import { Metric, Tabs } from "../../ui";
import { Chart } from "../../ui/chart";
import { oneOf, usd } from "./format";
import { Unavailable } from "./unavailable";

const usageBy = ["Models", "Machines", "Projects", "Subscriptions"] as const;

function Models({ models }: { models: Turnstash["byModel"] }) {
  return (
    <table className="records">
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
        {models.map((m, i) => (
          <tr key={i}>
            <td>
              <b>{m.modelId}</b>
            </td>
            <td data-label="Route">{m.route ?? "N/A"}</td>
            <td data-label="Requests" className="numeric">
              {m.requests.toLocaleString()}
            </td>
            <td data-label="Input" className="numeric">
              {m.inputTokens.toLocaleString()}
            </td>
            <td data-label="Output" className="numeric">
              {m.outputTokens.toLocaleString()}
            </td>
            <td data-label="Cache read" className="numeric">
              {m.cacheReadTokens.toLocaleString()}
            </td>
            <td data-label="Cache write" className="numeric">
              {m.cacheWriteTokens.toLocaleString()}
            </td>
            <td data-label="API estimate" className="numeric aside">
              {usd(m.costUsd)}
            </td>
          </tr>
        ))}
      </tbody>
    </table>
  );
}

function Machines({ machines }: { machines: Turnstash["byMachine"] }) {
  const { devices, now, open } = useHub();
  const workers = new Map(devices.map((d) => [live ? d.host?.info?.turnstashId : d.name, d]));
  return (
    <table className="records">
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
        {machines.map((m) => {
          const worker = workers.get(m.id);
          return (
            <tr key={m.id}>
              <td>
                {m.name}
                <small className="machine-id">{m.id !== m.name ? m.id : ""}</small>
              </td>
              <td data-label="Rig worker">
                {worker ? (
                  <button className="blue inline" aria-haspopup="dialog" onClick={() => open(worker)}>
                    {worker.name} <ChevronRight size={14} />
                  </button>
                ) : (
                  "Not linked"
                )}
              </td>
              <td data-label="Collector">
                {m.agentVersion ?? "N/A"}
                <small className="machine-id">{[m.os, m.arch].filter(Boolean).join(" · ")}</small>
              </td>
              <td data-label="Sessions">{m.conversations}</td>
              <td data-label="Last seen">
                {m.lastSeenAt ? age((now - Date.parse(m.lastSeenAt)) / 1000) : "Never"}
              </td>
              <td data-label="API estimate" className="aside">
                {usd(m.costUsd)}
              </td>
            </tr>
          );
        })}
      </tbody>
    </table>
  );
}

function Projects({ projects }: { projects: NonNullable<Turnstash["byProject"]> }) {
  return (
    <table className="records">
      <thead>
        <tr>
          <th>Project</th>
          <th>Sessions</th>
          <th>Requests</th>
          <th>API estimate</th>
        </tr>
      </thead>
      <tbody>
        {projects
          .toSorted((a, b) => b.costUsd - a.costUsd)
          .map((f, i) => (
            <tr key={i}>
              <td>{f.projectKey}</td>
              <td data-label="Sessions">{f.conversations}</td>
              <td data-label="Requests">{f.requests.toLocaleString()}</td>
              <td data-label="API estimate" className="aside">
                {usd(f.costUsd)}
              </td>
            </tr>
          ))}
      </tbody>
    </table>
  );
}

function Subscriptions({ subscriptions }: { subscriptions: NonNullable<Turnstash["subscriptions"]> }) {
  return (
    <table className="records">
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
            <td data-label="Plans">{s.plans.join(", ") || "No plan"}</td>
            <td data-label="Prorated plan cost">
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
            <td data-label="API equivalent" className="aside">
              {usd(s.apiUsd)}
            </td>
          </tr>
        ))}
      </tbody>
    </table>
  );
}

export function Tokens() {
  const {
    sources: { turnstash },
    now,
  } = useHub();
  const [by, setBy] = usePreference("tokens.usage", usageBy[0], oneOf(usageBy));
  const usage = turnstash?.data;
  if (!usage) return <Unavailable name="Turnstash" error={turnstash?.error} />;
  const { overall, daily, byMachine, byModel, byProject, subscriptions } = usage;
  const recent = daily.toSorted((a, b) => a.date.localeCompare(b.date)).slice(-14);
  const peak = Math.max(...recent.map((d) => d.inputTokens + d.outputTokens), 0);
  const ranked = byModel.toSorted((a, b) => b.costUsd - a.costUsd);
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
      <div className="tw:overflow-x-auto">
        {by === "Models" && <Models models={ranked} />}
        {by === "Machines" && <Machines machines={byMachine} />}
        {by === "Projects" &&
          (byProject?.length ? (
            <Projects projects={byProject} />
          ) : (
            <p className="empty">Turnstash reported no project totals for this period.</p>
          ))}
        {by === "Subscriptions" &&
          (subscriptions?.length ? (
            <Subscriptions subscriptions={subscriptions} />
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
