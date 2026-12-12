import { useEffect, useState } from "react";
import { Activity, Wrench } from "lucide-react";
import { api, live, message } from "./hub";
import type { SessionList, Timeline as Page } from "./server/sources";
import type { Traffic } from "./traffic";
import { Detail } from "./ui";

type Session = SessionList["sessions"][number];
type Cursor = { cursor: string; expectedVersion: string };

function example(session: Session): Page {
  const start = Date.parse(session.startedAt);
  const end = Date.parse(session.endedAt);
  const modelId =
    { codex: "gpt-6-codex", claude: "opus", opencode: "gemini-pro", pi: "qwen" }[session.provider] ?? "Local";
  const tools = ["read", "search", "edit", "test", "build"];
  const items = Array.from({ length: session.requestCount * 2 - 1 }, (_, i): Page["items"][number] => {
    const tool = i % 2 === 1;
    return {
      kind: tool ? "tool" : "request",
      timestamp: new Date(start + ((end - start) * i) / (session.requestCount * 2 - 2)).toISOString(),
      modelId: tool ? null : modelId,
      previousModelId: null,
      toolName: tool ? tools[((i - 1) / 2) % tools.length] : null,
      toolStatus: tool ? (i === 7 ? "error" : "ok") : null,
      costUsd: tool ? null : session.costUsd / session.requestCount,
      cumulativeCostUsd: (session.costUsd * (Math.floor(i / 2) + 1)) / session.requestCount,
    };
  });
  return { version: "sample", nextCursor: null, totalEvents: items.length, items };
}

export function MatchedCalls({ calls }: { calls?: Traffic["sessions"][number] }) {
  if (!calls) return null;
  return (
    <>
      <h3>CLIProxyAPI · Last hour</h3>
      <Detail name="Matched calls">
        {calls.count} · {calls.failed} failed
      </Detail>
      <Detail name="P95 latency">{calls.p95 === null ? "N/A" : `${calls.p95} ms`}</Detail>
      <Detail name="First token">{calls.first === null ? "N/A" : `${calls.first} ms median`}</Detail>
      <p>These calls share the agent session ID. Retries count separately. Usage totals come from Turnstash.</p>
    </>
  );
}

export function Timeline({ session }: { session: Session }) {
  const [history, seek] = useState<Cursor[]>([]);
  const [page, setPage] = useState<Page>();
  const [error, setError] = useState("");
  useEffect(() => {
    let current = true;
    setError("");
    setPage(undefined);
    if (!live) setPage(example(session));
    else {
      const cursor = history.at(-1);
      const query = cursor ? `?${new URLSearchParams(cursor)}` : "";
      api<Page>(`traces/${encodeURIComponent(session.id)}/timeline${query}`)
        .then((p) => {
          if (current) setPage(p);
        })
        .catch((e) => {
          if (current) setError(message(e));
        });
    }
    return () => {
      current = false;
    };
  }, [history, session.id, session.endedAt]);

  return (
    <>
      <div className="section-title">
        <h3>Session timeline</h3>
        <small>{page ? `${page.totalEvents} ${page.totalEvents === 1 ? "event" : "events"}` : ""}</small>
      </div>
      {error ? (
        <>
          <p role="alert">{error}</p>
          <button className="action" onClick={() => seek([])}>
            Reload timeline
          </button>
        </>
      ) : !page ? (
        <p role="status">Loading events…</p>
      ) : (
        <>
          {!page.items.length && <p>No events in this session.</p>}
          <ol className="timeline" key={history.length} tabIndex={0} aria-label="Session events">
            {page.items.map((item, i) => (
              <li key={i}>
                <time>{item.timestamp ? new Date(item.timestamp).toLocaleTimeString("en-GB") : "Unknown"}</time>
                {item.kind === "tool" ? (
                  <Wrench size={14} className={item.toolStatus === "error" ? "amber" : "muted"} />
                ) : (
                  <Activity size={14} className="blue" />
                )}
                <span>
                  {item.kind === "tool" ? (item.toolName ?? "Tool") : (item.modelId ?? "Model request")}
                  {item.previousModelId && item.previousModelId !== item.modelId && (
                    <small>From {item.previousModelId}</small>
                  )}
                </span>
                {item.kind === "tool" ? (
                  <span
                    className={
                      item.toolStatus === "error" ? "amber" : item.toolStatus === "ok" ? "green" : "muted"
                    }
                  >
                    {item.toolStatus ?? "Unknown"}
                  </span>
                ) : (
                  <span title={`Running estimate · $${item.cumulativeCostUsd.toFixed(4)}`}>
                    {item.costUsd === null ? "N/A" : `$${item.costUsd.toFixed(4)}`}
                  </span>
                )}
              </li>
            ))}
          </ol>
          {(history.length > 0 || page.nextCursor) && (
            <div className="section-title timeline-nav">
              <button className="action" disabled={!history.length} onClick={() => seek(history.slice(0, -1))}>
                Previous
              </button>
              <small>Page {history.length + 1}</small>
              <button
                className="action"
                disabled={!page.nextCursor}
                onClick={() => {
                  if (page.nextCursor)
                    seek([...history, { cursor: page.nextCursor, expectedVersion: page.version }]);
                }}
              >
                Next
              </button>
            </div>
          )}
        </>
      )}
    </>
  );
}
