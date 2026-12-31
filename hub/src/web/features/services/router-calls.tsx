import { useState } from "react";
import { ChevronRight } from "lucide-react";
import type { Call, Traffic } from "../../../contract";
import { count } from "../../../domain/fleet";
import { useHub } from "../../hub";
import { Detail, Sheet, Tabs } from "../../ui";
import { narrowHidden, Records } from "../records";
import { ago, useChoice } from "../shared";
import { stamp } from "../time";
import { ms, success, successTone } from "./format";

const filters = ["Recent", "Failed"] as const;
const result = (call: Call) => (call.failed ? (call.code ? `HTTP ${call.code}` : "Failed") : "Success");

function CallDetail({ call, close }: { call: Call; close: () => void }) {
  const { sources, open, setTraceId } = useHub();
  const session = call.sessionId ? sources.traces?.data?.sessions.find((s) => s.id === call.sessionId) : null;
  return (
    <Sheet title={call.model} close={close}>
      <Detail name="Received">{stamp(call.at)}</Detail>
      <Detail name="Requested as">{call.alias ?? call.model}</Detail>
      <Detail name="Provider">{call.provider}</Detail>
      <Detail name="Result">{result(call)}</Detail>
      <Detail name="Latency">{ms(call.ms)}</Detail>
      <Detail name="First token">{ms(call.first ?? null)}</Detail>
      <Detail name="Input / output">
        {call.input.toLocaleString()} / {call.output.toLocaleString()}
      </Detail>
      <Detail name="Cached tokens">{call.cached.toLocaleString()}</Detail>
      {session ? (
        <button
          type="button"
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
    </Sheet>
  );
}

/** The hub sends no ID. A call is told apart by what stays the same once its session is known, and equal ones by their order. */
function identified(calls: ReadonlyArray<Call>) {
  const times = new Map<string, number>();
  return calls.map((call) => {
    const { sessionId: _, ...lasting } = call;
    const name = JSON.stringify(lasting);
    const time = times.get(name) ?? 0;
    times.set(name, time + 1);
    return { ...call, id: `${name} ${time}` };
  });
}

export function RouterCalls({ data }: { data: Traffic }) {
  const { now } = useHub();
  const [filter, choose] = useChoice("calls", "router.calls", filters);
  const [expanded, expand] = useState(false);
  const [active, select] = useState<(Call & { id: string }) | null>(null);
  const rows = identified(filter === "Recent" ? data.recent : data.failures);
  if (!data.count) {
    return (
      <p className="empty">
        No model requests observed in the last hour. The hub never sends a paid model request to check
        availability.
      </p>
    );
  }
  return (
    <section className="request-table">
      <div className="section-title">
        <h2>Request performance</h2>
        <small>
          Last hour · {count(data.input)} input · {count(data.output)} output
        </small>
      </div>
      <Records
        memory="router.providers"
        rows={data.providers}
        id={(item) => item.name}
        columns={[
          { label: "Provider", by: (item) => item.name, cell: (item) => <b>{item.name}</b> },
          { label: "Calls", numeric: true, by: (item) => item.count, cell: (item) => item.count },
          { label: "Success", numeric: true, by: (item) => (item.count ? 1 - item.failed / item.count : null), className: (item) => successTone(item), cell: success },
          { label: "Median", numeric: true, by: (item) => item.p50, cell: (item) => ms(item.p50) },
          { label: "P95", numeric: true, by: (item) => item.p95, cell: (item) => ms(item.p95) },
          { label: "First token", numeric: true, by: (item) => item.first, cell: (item) => ms(item.first) },
          { label: "Cache reads", numeric: true, by: (item) => item.cached, cell: (item) => count(item.cached) },
        ]}
      />
      <div className="section-title separated">
        <h2>Model calls</h2>
        <Tabs label="Call status" choices={filters} value={filter} onChange={choose} />
      </div>
      <Records
        memory="router.calls"
        param="order"
        rows={expanded ? rows : rows.slice(0, 6)}
        id={(call) => call.id}
        open={select}
        columns={[
          {
            label: "Model",
            by: (call) => call.model,
            cell: (call) => (
              <>
                <button type="button" aria-haspopup="dialog">
                  {call.model}
                </button>
                {call.alias && <small>Alias · {call.alias}</small>}
              </>
            ),
          },
          { label: "Provider", by: (call) => call.provider, cell: (call) => call.provider },
          { label: "Result", by: result, className: (call) => (call.failed ? "amber" : "green"), cell: result },
          { label: "Latency", numeric: true, by: (call) => call.ms, cell: (call) => ms(call.ms) },
          { label: "First token", numeric: true, by: (call) => call.first ?? null, className: narrowHidden, cell: (call) => ms(call.first ?? null) },
          {
            label: "Received",
            by: (call) => call.at,
            className: "aside",
            cell: (call) => (
              <>
                {ago(now, call.at)} <ChevronRight size={14} />
              </>
            ),
          },
        ]}
      />
      {!rows.length && <p className="empty">No failures this hour.</p>}
      {rows.length > 6 && (
        <button type="button" className="more blue" aria-expanded={expanded} onClick={() => expand(!expanded)}>
          {expanded
            ? "Show fewer calls"
            : `Show latest ${rows.length} ${filter === "Failed" ? "failures" : "calls"}`}
        </button>
      )}
      {active && <CallDetail key={active.id} call={rows.find(({ id }) => id === active.id) ?? active} close={() => select(null)} />}
    </section>
  );
}
