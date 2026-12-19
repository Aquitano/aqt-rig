import { useState } from "react";
import { ChevronRight } from "lucide-react";
import type { Call, Traffic } from "../../../contract";
import { count } from "../../../domain/fleet";
import { useHub } from "../../hub";
import { Detail, Modal, Tabs } from "../../ui";
import { Records } from "../records";
import { ago, useChoice } from "../shared";
import { stamp } from "../time";
import { ms, success } from "./format";

const filters = ["Recent", "Failed"] as const;
const breakdown = ["Providers", "Models"] as const;
const result = (call: Call) => (call.failed ? (call.code ? `HTTP ${call.code}` : "Failed") : "Success");

function CallDetail({ call, close }: { call: Call; close: () => void }) {
  const { sources, open, setTraceId } = useHub();
  const session = call.sessionId ? sources.traces?.data?.sessions.find((s) => s.id === call.sessionId) : null;
  return (
    <Modal title={call.model} close={close}>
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
    </Modal>
  );
}

export function RouterCalls({ data }: { data: Traffic }) {
  const { now } = useHub();
  const [filter, choose] = useChoice("router.calls", filters);
  const [by, setBy] = useChoice("router.breakdown", breakdown);
  const [expanded, expand] = useState(false);
  const [active, select] = useState<Call | null>(null);
  const rows = filter === "Recent" ? data.recent : data.failures;
  const groups = by === "Providers" ? data.providers : data.models;
  const group = by === "Providers" ? "Provider" : "Model · Top 50";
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
        <Tabs label="Group requests" choices={breakdown} value={by} onChange={setBy} />
      </div>
      <Records
        rows={groups}
        id={(item) => item.name}
        columns={[
          { label: group, cell: (item) => <b>{item.name}</b> },
          { label: "Calls", numeric: true, cell: (item) => item.count },
          { label: "Success", numeric: true, className: (item) => (item.failed ? "amber" : "green"), cell: success },
          { label: "Median", numeric: true, cell: (item) => ms(item.p50) },
          { label: "P95", numeric: true, cell: (item) => ms(item.p95) },
          { label: "First token", numeric: true, cell: (item) => ms(item.first) },
          { label: "Cache reads", numeric: true, cell: (item) => count(item.cached) },
        ]}
      />
      <div className="section-title separated">
        <h2>Model calls</h2>
        <Tabs label="Call status" choices={filters} value={filter} onChange={choose} />
      </div>
      <Records
        rows={expanded ? rows : rows.slice(0, 6)}
        open={select}
        columns={[
          {
            label: "Model",
            cell: (call) => (
              <>
                <button type="button" aria-haspopup="dialog">
                  {call.model}
                </button>
                {call.alias && <small>Alias · {call.alias}</small>}
              </>
            ),
          },
          { label: "Provider", cell: (call) => call.provider },
          { label: "Result", className: (call) => (call.failed ? "amber" : "green"), cell: result },
          { label: "Latency", numeric: true, cell: (call) => ms(call.ms) },
          { label: "First token", numeric: true, className: "tw:max-[760px]:hidden", cell: (call) => ms(call.first ?? null) },
          {
            label: "Received",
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
      {active && <CallDetail call={active} close={() => select(null)} />}
    </section>
  );
}
