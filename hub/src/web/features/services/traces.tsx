import { ArrowUpRight, ChevronRight } from "lucide-react";
import { Branch, Clock, Messages, Monitor } from "../../ui/icons";
import { absent, count, total } from "../../../domain/fleet";
import { useFilter, useForgotten, useHub } from "../../hub";
import { CopyButton, Detail, Metric, Sheet } from "../../ui";
import { isText, narrowHidden, Records } from "../records";
import { ago, Search } from "../shared";
import { momentOf, stamp } from "../time";
import { duration, usd, type Session } from "./format";
import { MatchedCalls, Timeline } from "./timeline";
import { Unavailable } from "./unavailable";


/** Marks a cell whose text is cut, so that it shows the whole of it while the mouse or the focus is on its row. */
const markCut = (cell: HTMLElement | null) =>
  void cell?.toggleAttribute("data-cut", [...cell.querySelectorAll("button, small span")].some((part) => part.scrollWidth > part.clientWidth));

export function Traces() {
  const {
    sources: { turnstash, traces, traffic },
    now,
    traceId,
    setTraceId,
  } = useHub();
  const [query, setQuery] = useFilter("find", "traces.search", "", isText);
  useForgotten("traces.search");
  const data = traces?.data;
  if (!data) {
    return <Unavailable name="Turnstash" error={traces?.error} />;
  }
  const selected = data.sessions.find((s) => s.id === traceId);
  const calls = new Map(traffic?.sessions.map((s) => [s.name, s]));
  const names = new Map(turnstash?.data?.byMachine.map((m) => [m.id, m.name]));
  const machines = (s: Session) => s.machineIds.map((id) => names.get(id) ?? id).join(", ") || absent;
  const needle = query.trim().toLowerCase();
  const words = needle.split(/\s+/);
  const sessions = data.sessions.filter((s) => {
    const all = [s.provider, s.projectKey, s.id, s.gitBranch, machines(s)].join(" ").toLowerCase();
    return words.every((word) => all.includes(word));
  });
  return (
    <>
      <div className="metrics compact">
        <Metric
          icon={Messages}
          label="Sessions"
          value={sessions.length}
          sub={needle ? `Of the ${data.sessions.length} newest` : "The newest that Turnstash has"}
        />
        <Metric
          icon={Branch}
          label="Projects"
          value={new Set(sessions.map((s) => s.projectKey).filter(Boolean)).size}
          sub="Across these sessions"
        />
        <Metric
          icon={Monitor}
          label="Machines"
          value={new Set(sessions.flatMap((s) => s.machineIds)).size}
          sub="These ran on"
        />
        <Metric
          icon={Clock}
          label="Requests"
          value={count(total(sessions, (s) => s.requestCount))}
          sub={`${usd(total(sessions, (s) => s.costUsd))} at API prices`}
        />
      </div>
      <div className="section-title searchable separated">
        <h2>Session traces</h2>
        <Search label="Filter traces" placeholder="Project, machine or agent" value={query} onChange={setQuery} />
      </div>
      <Records
        memory="traces"
        steady
        rows={sessions}
        id={(s) => s.id}
        open={(s) => setTraceId(s.id)}
        columns={[
          {
            label: "Project",
            by: (s) => s.projectKey,
            cell: (s) => (
              <div data-whole={[s.projectKey, s.gitBranch, momentOf(Date.parse(s.startedAt))].filter(Boolean).join(" · ")} ref={(cell) => markCut(cell)}>
                <button type="button" aria-haspopup="dialog">
                  {s.projectKey || "No project"}
                </button>
                <small>
                  <span>{s.gitBranch || s.id.slice(0, 10)}</span>
                  <time dateTime={s.startedAt}>{momentOf(Date.parse(s.startedAt))}</time>
                </small>
              </div>
            ),
          },
          { label: "Agent", by: (s) => s.provider, cell: (s) => s.provider },
          {
            label: "Machine",
            by: machines,
            cell: (s) => <span className="tw:block tw:truncate" title={machines(s)}>{machines(s)}</span>,
          },
          { label: "Duration", numeric: true, by: (s) => Date.parse(s.endedAt) - Date.parse(s.startedAt), className: narrowHidden, cell: duration },
          { label: "Requests", numeric: true, by: (s) => s.requestCount, className: narrowHidden, cell: (s) => s.requestCount },
          ...(traffic
            ? [
                {
                  label: "Proxy calls · 1h",
                  numeric: true,
                  className: narrowHidden,
                  by: (s: Session) => calls.get(s.id)?.count ?? null,
                  cell: (s: Session) => calls.get(s.id)?.count ?? absent,
                },
              ]
            : []),
          { label: "At API prices", numeric: true, by: (s) => s.costUsd, cell: (s) => usd(s.costUsd) },
          {
            label: "Last activity",
            by: (s) => Date.parse(s.endedAt),
            className: "aside",
            cell: (s) => (
              <>
                {ago(now, Date.parse(s.endedAt))} <ChevronRight size={14} />
              </>
            ),
          },
        ]}
      />
      {sessions.length ? (
        <p className="more muted">
          {needle ? `${sessions.length} of ${data.sessions.length} sessions` : `${data.sessions.length} sessions`}
          {/* The hub asks Turnstash for the newest 50. */}
          {data.sessions.length >= 50 && ". Older ones are in Turnstash"}. Argus discards titles and never requests messages. Open a session in Turnstash for its text.
        </p>
      ) : (
        <p className="empty">No matching sessions.</p>
      )}
      {selected && (
        <Sheet key={selected.id} shows={selected.id} wide title={selected.projectKey || "Session trace"} about="A session of a coding agent, recorded by Turnstash" close={() => setTraceId(null)}>
          <div className="session-columns tw:grid tw:grid-cols-[minmax(0,.92fr)_minmax(0,1.08fr)] tw:gap-8 tw:max-md:grid-cols-1 tw:max-md:gap-4.5">
            <section>
              <h3>Session</h3>
              <Detail name="Agent">{selected.provider}</Detail>
              <Detail name="Machines">{machines(selected)}</Detail>
              <Detail name="Branch">{selected.gitBranch ?? absent}</Detail>
              <Detail name="Start">{stamp(Date.parse(selected.startedAt))}</Detail>
              <Detail name="Last activity">{stamp(Date.parse(selected.endedAt))}</Detail>
              <Detail name="Duration">{duration(selected)}</Detail>
              <Detail name="Messages">{selected.messageCount}</Detail>
              <Detail name="Requests">{selected.requestCount}</Detail>
              <Detail name="At API prices">{usd(selected.costUsd)}</Detail>
              <Detail name="Session ID">
                <code className="tw:[overflow-wrap:anywhere]">{selected.id}</code> <CopyButton text={selected.id} label="Copy session ID" />
              </Detail>
              <MatchedCalls calls={calls.get(selected.id)} />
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
            </section>
            <section>
              <Timeline key={selected.id} session={selected} />
            </section>
          </div>
        </Sheet>
      )}
    </>
  );
}
