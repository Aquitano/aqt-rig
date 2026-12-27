import { ChevronRight } from "lucide-react";
import type { Turnstash } from "../../../contract";
import { absent, count, total } from "../../../domain/fleet";
import { groupBy } from "../../../domain/work";
import { useHub } from "../../hub";
import { Metric, Tabs } from "../../ui";
import { Bars, Coin, Down, Up } from "../../ui/icons";
import { Chart } from "../../ui/chart";
import { Records, type Column } from "../records";
import { ago, turnstashId, useChoice } from "../shared";
import { day } from "../time";
import { usd } from "./format";
import { Unavailable } from "./unavailable";

type Cost = NonNullable<Turnstash["subscriptions"]>[number]["planCosts"][number];

/** Costs added up per currency, such as "EUR 6.10 + USD 6.60". */
function money(costs: ReadonlyArray<Cost>) {
  return Array.from(groupBy(costs, (cost) => cost.currency), ([currency, list]) =>
    total(list, (cost) => cost.amount).toLocaleString("en-US", { style: "currency", currency, currencyDisplay: "code" }),
  ).join(" + ");
}

const charted = ["Tokens", "At API prices"] as const;
const usageBy = ["Models", "Machines", "Projects", "Subscriptions"] as const;

const number = (n: number) => n.toLocaleString();

function Machines({ machines }: { machines: Turnstash["byMachine"] }) {
  const { devices, now, open } = useHub();
  const workers = new Map(devices.map((d) => [turnstashId(d), d]));
  return (
    <Records
      memory="tokens"
      rows={machines}
      id={(m) => m.id}
      columns={[
        {
          label: "Machine",
          by: (m) => m.name,
          cell: (m) => (
            <>
              {m.name}
              <small className="machine-id">{m.id === m.name ? "" : m.id}</small>
            </>
          ),
        },
        {
          label: "Argus machine",
          by: (m) => workers.get(m.id)?.name ?? null,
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
          by: (m) => m.agentVersion ?? null,
          cell: (m) => (
            <>
              {m.agentVersion ?? absent}
              <small className="machine-id">{[m.os, m.arch].filter(Boolean).join(" · ")}</small>
            </>
          ),
        },
        { label: "Sessions", numeric: true, by: (m) => m.conversations, cell: (m) => m.conversations },
        { label: "Last seen", by: (m) => (m.lastSeenAt ? Date.parse(m.lastSeenAt) : null), cell: (m) => (m.lastSeenAt ? ago(now, Date.parse(m.lastSeenAt)) : "Never") },
        { label: "At API prices", numeric: true, className: "aside", by: (m) => m.costUsd, cell: (m) => usd(m.costUsd) },
      ]}
    />
  );
}

const modelColumns: Array<Column<Turnstash["byModel"][number]>> = [
  { label: "Model", by: (m) => m.modelId, cell: (m) => <b>{m.modelId}</b> },
  { label: "Route", by: (m) => m.route, cell: (m) => m.route ?? absent },
  { label: "Requests", numeric: true, by: (m) => m.requests, cell: (m) => number(m.requests) },
  { label: "Input", numeric: true, by: (m) => m.inputTokens, cell: (m) => number(m.inputTokens) },
  { label: "Output", numeric: true, by: (m) => m.outputTokens, cell: (m) => number(m.outputTokens) },
  { label: "Cache read", numeric: true, by: (m) => m.cacheReadTokens, cell: (m) => number(m.cacheReadTokens) },
  { label: "Cache write", numeric: true, by: (m) => m.cacheWriteTokens, cell: (m) => number(m.cacheWriteTokens) },
  { label: "At API prices", numeric: true, className: "aside", by: (m) => m.costUsd, cell: (m) => usd(m.costUsd) },
];

const projectColumns: Array<Column<NonNullable<Turnstash["byProject"]>[number]>> = [
  { label: "Project", by: (p) => p.projectKey, cell: (p) => p.projectKey },
  { label: "Sessions", numeric: true, by: (p) => p.conversations, cell: (p) => p.conversations },
  { label: "Requests", numeric: true, by: (p) => p.requests, cell: (p) => number(p.requests) },
  { label: "At API prices", numeric: true, className: "aside", by: (p) => p.costUsd, cell: (p) => usd(p.costUsd) },
];

const subscriptionColumns: Array<Column<NonNullable<Turnstash["subscriptions"]>[number]>> = [
  { label: "Agent", by: (s) => s.provider, cell: (s) => s.provider },
  { label: "Plans", cell: (s) => s.plans.join(", ") || "No plan" },
  {
    label: "Prorated plan cost",
    numeric: true,
    cell: (s) => money(s.planCosts) || absent,
  },
  { label: "At API prices", numeric: true, className: "aside", by: (s) => s.apiUsd, cell: (s) => usd(s.apiUsd) },
];

export function Tokens() {
  const {
    sources: { turnstash },
    now,
  } = useHub();
  const [by, setBy] = useChoice("by", "tokens.usage", usageBy);
  const [chart, setChart] = useChoice("columns", "tokens.chart", charted);
  const usage = turnstash?.data;
  if (!usage) {
    return <Unavailable name="Turnstash" error={turnstash?.error} />;
  }
  const { overall, daily, byMachine, byModel, byProject, subscriptions } = usage;
  const recent = daily.toSorted((a, b) => a.date.localeCompare(b.date)).slice(-14);
  const plans = money(subscriptions?.flatMap((s) => s.planCosts) ?? []);
  const priced = chart === "At API prices";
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
          label="At API prices · 24h"
          value={usd(overall.costUsd)}
          sub={plans ? `Your plans cost ${plans}` : "An estimate, not a bill"}
        />
      </div>
      <div className="overview-columns">
        <Chart
          title={priced ? "Daily cost at API prices" : "Daily tokens"}
          labels={priced ? ["At API prices"] : ["Input", "Output"]}
          samples={recent.map((d) => (priced ? [d.costUsd] : [d.inputTokens, d.outputTokens]))}
          summary={
            priced
              ? [total(recent, (d) => d.costUsd)]
              : [total(recent, (d) => d.inputTokens), total(recent, (d) => d.outputTokens)]
          }
          period={`${recent.length}-day total`}
          dates={recent.map((d) => day(d.date))}
          format={(n) => (n === null ? absent : priced ? usd(n) : count(n))}
          peak={priced ? `Peak day · ${usd(Math.max(...recent.map((d) => d.costUsd), 0))}` : `Peak day in total · ${count(peak)}`}
          controls={
            <>
              <small>{ago(now, turnstash.at)}</small>
              <Tabs label="Daily chart" choices={charted} value={chart} onChange={setChart} />
            </>
          }
          caption="From Turnstash, which records your coding agents’ sessions"
          detail={usage.dailyError ?? `Daily totals · ${usage.timeZone ?? "UTC"}`}
        />
        <section>
          <div className="section-title">
            <h2>Models at API prices</h2>
            <small>
              24 hours{overall.unpricedRequests > 0 && ` · ${number(overall.unpricedRequests)} calls without a price`}
            </small>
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
      {by === "Models" && <Records memory="tokens" rows={ranked} columns={modelColumns} />}
      {by === "Machines" && <Machines machines={byMachine} />}
      {by === "Projects" &&
        (byProject?.length ? (
          <Records memory="tokens" rows={byProject.toSorted((a, b) => b.costUsd - a.costUsd)} columns={projectColumns} />
        ) : (
          <p className="empty">Turnstash reported no project totals for this period.</p>
        ))}
      {by === "Subscriptions" &&
        (subscriptions?.length ? (
          <Records memory="tokens" rows={subscriptions} id={(s) => s.provider} columns={subscriptionColumns} />
        ) : (
          <p className="empty">No subscription data. Set up plans in Turnstash to compare costs.</p>
        ))}
      {by === "Subscriptions" && !!subscriptions?.length && (
        <p className="explain">
          Turnstash prorates your plans over this period. The amount at API prices is what the same usage would
          have cost without a plan. Each amount keeps its original currency.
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
