import { ChevronRight } from "lucide-react";
import type { Turnstash } from "../../../contract";
import { absent, count, total } from "../../../domain/fleet";
import { groupBy } from "../../../domain/work";
import { useHub } from "../../hub";
import { Metric, Tabs } from "../../ui";
import { Bars, Coin, Down } from "../../ui/icons";
import { Chart } from "../../ui/chart";
import { narrowHidden, Records, type Column } from "../records";
import { ago, turnstashId, useChoice } from "../shared";
import { day } from "../time";
import { usd } from "./format";
import { Unavailable } from "./unavailable";

type Cost = NonNullable<Turnstash["subscriptions"]>[number]["planCosts"][number];

/** Costs added up per currency, such as "€6.10 + $6.60". */
function money(costs: ReadonlyArray<Cost>, digits = 2) {
  return Array.from(groupBy(costs, (cost) => cost.currency), ([currency, list]) =>
    total(list, (cost) => cost.amount).toLocaleString("en-US", { style: "currency", currency, currencyDisplay: "symbol", minimumFractionDigits: digits, maximumFractionDigits: digits }),
  ).join(" + ");
}

const charted = ["Tokens", "At API prices"] as const;
const usageBy = ["Models", "Machines", "Projects", "Plans"] as const;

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
              <small className="machine-id">{m.id === m.name || workers.has(m.id) ? "" : m.id}</small>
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
  { label: "Proxy", className: narrowHidden, by: (m) => m.route, cell: (m) => (m.route === "cliproxy" ? "CLIProxyAPI" : (m.route ?? absent)) },
  { label: "Requests", numeric: true, by: (m) => m.requests, cell: (m) => number(m.requests) },
  { label: "Input", numeric: true, by: (m) => m.inputTokens, cell: (m) => number(m.inputTokens) },
  { label: "Output", numeric: true, by: (m) => m.outputTokens, cell: (m) => number(m.outputTokens) },
  { label: "Cache read", numeric: true, className: narrowHidden, by: (m) => m.cacheReadTokens, cell: (m) => number(m.cacheReadTokens) },
  { label: "Cache write", numeric: true, className: narrowHidden, by: (m) => m.cacheWriteTokens, cell: (m) => number(m.cacheWriteTokens) },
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
    label: "Your plans cost",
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
  const monthly = money(subscriptions?.flatMap((s) => s.planCosts.map((cost) => ({ ...cost, amount: (cost.amount * 365) / 12 }))) ?? [], 0);
  const priced = chart === "At API prices";
  const peak = Math.max(...recent.map((d) => d.inputTokens + d.outputTokens), 0);
  const ranked = byModel.toSorted((a, b) => b.costUsd - a.costUsd);
  return (
    <>
      <div className="metrics compact costs">
        <Metric
          icon={Down}
          label="Tokens · 24h"
          value={count(overall.inputTokens + overall.outputTokens)}
          sub={`${count(overall.inputTokens)} in, ${count(overall.outputTokens)} out, ${count(overall.cacheReadTokens)} from cache`}
        />
        <Metric
          icon={Bars}
          label="Requests · 24h"
          value={count(overall.requests)}
          sub={`${count(overall.conversations)} sessions`}
        />
        <Metric
          icon={Coin}
          label="Your plans · 24h"
          value={plans || absent}
          sub={plans ? `Estimated month: ${monthly}` : "Add your plans in Turnstash"}
        />
        <Metric
          icon={Coin}
          label="At API prices · 24h"
          value={usd(overall.costUsd)}
          sub="What it would cost without plans"
        />
      </div>
      <p className="explain">
        The value at API prices is what this usage would have cost without your plans. Turnstash records your coding
        agents’ sessions. It reports the last 24 hours in detail and daily totals for 14 days.
      </p>
      <div className="overview-columns">
        <Chart
          title={priced ? "Daily value at API prices" : "Daily tokens"}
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
          caption="Last 14 days"
          detail={usage.dailyError ?? `Daily totals · ${usage.timeZone ?? "UTC"}`}
        />
        <section>
          <div className="section-title">
            <h2>Value by model</h2>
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
      {by === "Models" && <Records memory="tokens" rows={ranked} id={(m) => `${m.modelId} ${m.route}`} columns={modelColumns} />}
      {by === "Machines" && (
        <>
          <Machines machines={byMachine} />
          <p className="explain">
            To link a machine, set <code>turnstashId</code> in its worker config to the ID under its name here. Last seen is when
            Turnstash last heard from it. A session used on two machines counts on both.
          </p>
        </>
      )}
      {by === "Projects" &&
        (byProject?.length ? (
          <Records memory="tokens" rows={byProject.toSorted((a, b) => b.costUsd - a.costUsd)} id={(p) => p.projectKey} columns={projectColumns} />
        ) : (
          <p className="empty">Turnstash reported no project totals for this period.</p>
        ))}
      {by === "Plans" &&
        (subscriptions?.length ? (
          <>
            <Records memory="tokens" rows={subscriptions} id={(s) => s.provider} columns={subscriptionColumns} />
            <p className="explain">
              Plan costs are for this period only. Each amount keeps its original currency.
            </p>
          </>
        ) : (
          <p className="empty">No subscription data. Set up plans in Turnstash to compare costs.</p>
        ))}
    </>
  );
}
