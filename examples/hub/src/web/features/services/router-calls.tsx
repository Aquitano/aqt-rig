import { useState } from "react";
import { ChevronRight } from "lucide-react";
import type { Call, Traffic } from "../../../contract";
import { age, count } from "../../../domain/fleet";
import { useHub, usePreference } from "../../hub";
import { Detail, Modal, Tabs } from "../../ui";
import { ms, oneOf, success } from "./format";

const filters = ["Recent", "Failed"] as const;
const breakdown = ["Providers", "Models"] as const;
const result = (call: Call) => (call.failed ? (call.code ? `HTTP ${call.code}` : "Failed") : "Success");

function CallDetail({ call, close }: { call: Call; close: () => void }) {
  const { sources, open, setTraceId } = useHub();
  const session = call.sessionId ? sources.traces?.data?.sessions.find((s) => s.id === call.sessionId) : null;
  return (
    <Modal title={call.model} close={close}>
      <Detail name="Received">{new Date(call.at).toLocaleString()}</Detail>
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
  const [filter, choose] = usePreference("router.calls", filters[0], oneOf(filters));
  const [by, setBy] = usePreference("router.breakdown", breakdown[0], oneOf(breakdown));
  const [expanded, expand] = useState(false);
  const [active, select] = useState<Call | null>(null);
  const rows = filter === "Recent" ? data.recent : data.failures;
  const groups = by === "Providers" ? data.providers : data.models;
  const group = by === "Providers" ? "Provider" : "Model · Top 50";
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
      <div className="tw:overflow-x-auto">
        <table className="records">
          <thead>
            <tr>
              <th>{group}</th>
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
                <td data-label="Calls">{item.count}</td>
                <td data-label="Success" className={item.failed ? "amber" : "green"}>
                  {success(item)}
                </td>
                <td data-label="Median">{ms(item.p50)}</td>
                <td data-label="P95">{ms(item.p95)}</td>
                <td data-label="First token">{ms(item.first)}</td>
                <td data-label="Cache reads">{count(item.cached)}</td>
              </tr>
            ))}
          </tbody>
        </table>
      </div>
      <div className="section-title separated">
        <h2>Model calls</h2>
        <Tabs label="Call status" choices={filters} value={filter} onChange={choose} />
      </div>
      <div className="tw:overflow-x-auto">
        <table className="records">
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
                  <button type="button" aria-haspopup="dialog">
                    {call.model}
                  </button>
                  {call.alias && <small>Alias · {call.alias}</small>}
                </td>
                <td data-label="Provider">{call.provider}</td>
                <td data-label="Result" className={call.failed ? "amber" : "green"}>
                  {result(call)}
                </td>
                <td data-label="Latency">{ms(call.ms)}</td>
                <td data-label="First token" className="tw:max-[760px]:hidden">
                  {ms(call.first ?? null)}
                </td>
                <td data-label="Received" className="aside">
                  {age((now - call.at) / 1000)} <ChevronRight size={14} />
                </td>
              </tr>
            ))}
          </tbody>
        </table>
      </div>
      {!rows.length && <p className="empty">No failures this hour.</p>}
      {rows.length > 6 && (
        <button className="more blue" aria-expanded={expanded} onClick={() => expand(!expanded)}>
          {expanded
            ? "Show fewer calls"
            : `Show latest ${rows.length} ${filter === "Failed" ? "failures" : "calls"}`}
        </button>
      )}
      {active && <CallDetail call={active} close={() => select(null)} />}
    </section>
  );
}
