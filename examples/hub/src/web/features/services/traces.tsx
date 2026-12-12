import { ArrowUpRight, ChevronRight, Clock3, GitBranch, MessagesSquare, Monitor, Search } from "lucide-react";
import { age, count, total } from "../../../domain/fleet";
import { useHub, usePreference } from "../../hub";
import { Detail, Metric, Modal } from "../../ui";
import { duration, usd, type Session } from "./format";
import { MatchedCalls, Timeline } from "./timeline";
import { Unavailable } from "./unavailable";

export function Traces() {
  const {
    sources: { turnstash, traces, traffic },
    now,
    traceId,
    setTraceId,
  } = useHub();
  const [query, setQuery] = usePreference("traces.search", "");
  const data = traces?.data;
  if (!data) return <Unavailable name="Turnstash" error={traces?.error} />;
  const selected = data.sessions.find((s) => s.id === traceId);
  const calls = new Map(traffic?.sessions.map((s) => [s.name, s]));
  const names = new Map(turnstash?.data?.byMachine.map((m) => [m.id, m.name]));
  const machines = (s: Session) => s.machineIds.map((id) => names.get(id) ?? id).join(", ") || "Unknown";
  const needle = query.trim().toLowerCase();
  const sessions = data.sessions.filter((s) =>
    [s.provider, s.projectKey, s.id, s.gitBranch, machines(s)].join(" ").toLowerCase().includes(needle),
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
      <div className="tw:overflow-x-auto">
        <table className="records">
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
                  <button type="button" aria-haspopup="dialog">
                    {s.projectKey || s.id.slice(0, 10)}
                  </button>
                  <small>{s.gitBranch || s.id.slice(0, 10)}</small>
                </td>
                <td data-label="Agent">{s.provider}</td>
                <td data-label="Machine">{machines(s)}</td>
                <td data-label="Duration" className="tw:max-[760px]:hidden">
                  {duration(s)}
                </td>
                <td data-label="Requests" className="tw:max-[760px]:hidden">
                  {s.requestCount}
                </td>
                {traffic && (
                  <td data-label="Proxy calls · 1h" className="tw:max-[760px]:hidden">
                    {calls.get(s.id)?.count ?? "N/A"}
                  </td>
                )}
                <td data-label="API estimate">{usd(s.costUsd)}</td>
                <td data-label="Last activity" className="aside">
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
          <div className="session-columns tw:grid tw:grid-cols-[minmax(0,.92fr)_minmax(0,1.08fr)] tw:gap-8 tw:max-[760px]:grid-cols-1 tw:max-[760px]:gap-4.5">
            <section>
              <h3>Turnstash</h3>
              <Detail name="Provider">{selected.provider}</Detail>
              <Detail name="Machines">{machines(selected)}</Detail>
              <Detail name="Branch">{selected.gitBranch ?? "Not recorded"}</Detail>
              <Detail name="Start">{new Date(selected.startedAt).toLocaleString()}</Detail>
              <Detail name="Last activity">{new Date(selected.endedAt).toLocaleString()}</Detail>
              <Detail name="Duration">{duration(selected)}</Detail>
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
