import { ChevronRight } from "lucide-react";
import type { Turnstash } from "../../../contract";
import { absent, count, total } from "../../../domain/fleet";
import { useHub } from "../../hub";
import { Metric, Tabs } from "../../ui";
import { Bars, Coin, Down, Up } from "../../ui/icons";
import { Chart } from "../../ui/chart";
import { Records, type Column } from "../records";
import { ago, turnstashId, useChoice } from "../shared";
import { day } from "../time";
import { usd } from "./format";
import { Unavailable } from "./unavailable";

const usageBy = ["Models", "Machines", "Projects", "Subscriptions"] as const;

const number = (n: number) => n.toLocaleString();

function Machines({ machines }: { machines: Turnstash["byMachine"] }) {
  const { devices, now, open } = useHub();
  const workers = new Map(devices.map((d) => [turnstashId(d), d]));
  return (
    <Records
      rows={machines}
      id={(m) => m.id}
      columns={[
        {
          label: "Machine",
          cell: (m) => (
            <>
              {m.name}
              <small className="machine-id">{m.id === m.name ? "" : m.id}</small>
            </>
          ),
        },
        {
          label: "Argus machine",
          cell: (m) => {
            const worker = workers.get(m.id);
            return worker ? (
              <button type="button" className="blue inline" aria-haspopup="dialog" onClick={() => open(worker)}>
                {worker.name} <ChevronRight size={14} />
              </button>
            ) : (
              "Not linked"
            );
          },
        },
        {
          label: "Turnstash agent",
          cell: (m) => (
            <>
              {m.agentVersion ?? absent}
              <small className="machine-id">{[m.os, m.arch].filter(Boolean).join(" · ")}</small>
            </>
          ),
        },
        { label: "Sessions", numeric: true, cell: (m) => m.conversations },
        { label: "Last seen", cell: (m) => (m.lastSeenAt ? ago(now, Date.parse(m.lastSeenAt)) : "Never") },
        { label: "API estimate", numeric: true, className: "aside", cell: (m) => usd(m.costUsd) },
      ]}
    />
  );
}

const modelColumns: Array<Column<Turnstash["byModel"][number]>> = [
  { label: "Model", cell: (m) => <b>{m.modelId}</b> },
  { label: "Route", cell: (m) => m.route ?? absent },
  { label: "Requests", numeric: true, cell: (m) => number(m.requests) },
  { label: "Input", numeric: true, cell: (m) => number(m.inputTokens) },
  { label: "Output", numeric: true, cell: (m) => number(m.outputTokens) },
  { label: "Cache read", numeric: true, cell: (m) => number(m.cacheReadTokens) },
  { label: "Cache write", numeric: true, cell: (m) => number(m.cacheWriteTokens) },
  { label: "API estimate", numeric: true, className: "aside", cell: (m) => usd(m.costUsd) },
];

const projectColumns: Array<Column<NonNullable<Turnstash["byProject"]>[number]>> = [
  { label: "Project", cell: (p) => p.projectKey },
  { label: "Sessions", numeric: true, cell: (p) => p.conversations },
  { label: "Requests", numeric: true, cell: (p) => number(p.requests) },
  { label: "API estimate", numeric: true, className: "aside", cell: (p) => usd(p.costUsd) },
];

const subscriptionColumns: Array<Column<NonNullable<Turnstash["subscriptions"]>[number]>> = [
  { label: "Agent", cell: (s) => s.provider },
  { label: "Plans", cell: (s) => s.plans.join(", ") || "No plan" },
  {
    label: "Prorated plan cost",
    numeric: true,
    cell: (s) =>
      s.planCosts
        .map((c) =>
          c.amount.toLocaleString("en-US", { style: "currency", currency: c.currency, currencyDisplay: "code" }),
        )
        .join(" + ") || absent,
  },
  { label: "API equivalent", numeric: true, className: "aside", cell: (s) => usd(s.apiUsd) },
];

export function Tokens() {
  const {
    sources: { turnstash },
    now,
  } = useHub();
  const [by, setBy] = useChoice("tokens.usage", usageBy);
  const usage = turnstash?.data;
  if (!usage) {
    return <Unavailable name="Turnstash" error={turnstash?.error} />;
  }
  const { overall, daily, byMachine, byModel, byProject, subscriptions } = usage;
  const recent = daily.toSorted((a, b) => a.date.localeCompare(b.date)).slice(-14);
  const peak = Math.max(...recent.map((d) => d.inputTokens + d.outputTokens), 0);
  const ranked = byModel.toSorted((a, b) => b.costUsd - a.costUsd);
  return (
    <>
      <div className="metrics compact">
        <Metric
          icon={Down}
          label="Input tokens · 24h"
          value={count(overall.inputTokens)}
          sub={`${count(overall.cacheReadTokens)} cache reads`}
        />
        <Metric
          icon={Up}
          label="Output tokens · 24h"
          value={count(overall.outputTokens)}
          sub={`${count(overall.reasoningTokens)} reasoning`}
        />
        <Metric
          icon={Bars}
          label="Requests · 24h"
          value={count(overall.requests)}
          sub={`${count(overall.conversations)} sessions`}
        />
        <Metric
          icon={Coin}
          label="API estimate · 24h"
          value={usd(overall.costUsd)}
          sub={`${overall.unpricedRequests} unpriced requests`}
        />
      </div>
      <div className="overview-columns">
        <Chart
          title="Daily tokens"
          labels={["Input", "Output"]}
          samples={recent.map((d) => [d.inputTokens, d.outputTokens])}
          summary={[total(recent, (d) => d.inputTokens), total(recent, (d) => d.outputTokens)]}
          period={`${recent.length}-day total`}
          dates={recent.map((d) => day(d.date))}
          format={(n) => (n === null ? absent : count(n))}
          peak={`Peak day in total · ${count(peak)}`}
          controls={<small>{ago(now, turnstash.at)}</small>}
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
      {by === "Models" && <Records rows={ranked} columns={modelColumns} />}
      {by === "Machines" && <Machines machines={byMachine} />}
      {by === "Projects" &&
        (byProject?.length ? (
          <Records rows={byProject.toSorted((a, b) => b.costUsd - a.costUsd)} columns={projectColumns} />
        ) : (
          <p className="empty">Turnstash reported no project totals for this period.</p>
        ))}
      {by === "Subscriptions" &&
        (subscriptions?.length ? (
          <Records rows={subscriptions} id={(s) => s.provider} columns={subscriptionColumns} />
        ) : (
          <p className="empty">No subscription data. Set up plans in Turnstash to compare costs.</p>
        ))}
      {by === "Subscriptions" && !!subscriptions?.length && (
        <p className="explain">
          Turnstash prorates your plans over this period. The API equivalent estimates what the same usage would
          cost at API rates. Each amount keeps its original currency.
        </p>
      )}
      {by === "Machines" && (
        <p className="explain">
          Set the worker’s <code>turnstashId</code> to the ID under its Turnstash name. Last seen reflects contact
          with Turnstash. A shared session can appear on multiple machines.
        </p>
      )}
    </>
  );
}
