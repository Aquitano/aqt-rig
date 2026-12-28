import { useState } from "react";
import { keepPreviousData, useQuery, useQueryClient } from "@tanstack/react-query";
import type { Timeline as Page, Traffic } from "../../../contract";
import { message, requests } from "../../hub";
import { Detail } from "../../ui";
import { Pulse, Wrench } from "../../ui/icons";
import { absent } from "../../../domain/fleet";
import { clock } from "../time";
import { toolStates } from "../words";
import { ms, type Session } from "./format";

type Step = { cursor: string; expectedVersion: string };

/** The status of a request the hub refused for good. Asking again gets the same answer, so nothing retries it. */
function refusal(error: unknown) {
  if (!(error instanceof Error) || !("status" in error) || typeof error.status !== "number") {
    return null;
  }
  return error.status >= 400 && error.status < 500 ? error.status : null;
}
const versionChanged = (error: unknown) => refusal(error) === 409;

export function MatchedCalls({ calls }: { calls?: Traffic["sessions"][number] }) {
  if (!calls) {
    return null;
  }
  return (
    <>
      <h3>CLIProxyAPI · Last hour</h3>
      <Detail name="Matched calls">
        {calls.count} · {calls.failed} failed
      </Detail>
      <Detail name="P95 latency">{ms(calls.p95)}</Detail>
      <Detail name="First token">{calls.first === null ? absent : `${ms(calls.first)} median`}</Detail>
      <p>These calls share the agent session ID. Retries count separately. Usage totals come from Turnstash.</p>
    </>
  );
}

function Event({ item }: { item: Page["items"][number] }) {
  const tool = item.kind === "tool";
  return (
    <li className="tw:grid tw:grid-cols-[auto_16px_minmax(0,1fr)_auto] tw:items-center tw:gap-2.5 tw:border-b tw:border-line tw:py-2.5 tw:text-(length:--fs) tw:max-[470px]:gap-1.5 tw:max-[470px]:text-[13px]">
      <time>{item.timestamp ? clock(Date.parse(item.timestamp)) : absent}</time>
      {tool ? (
        <Wrench size={14} className={item.toolStatus === "error" ? "amber" : "muted"} />
      ) : (
        <Pulse size={14} className="blue" />
      )}
      <span>
        {tool ? (item.toolName ?? "Tool") : (item.modelId ?? "Model request")}
        {item.previousModelId && item.previousModelId !== item.modelId && (
          <small>From {item.previousModelId}</small>
        )}
      </span>
      {tool ? (
        <span className={toolStates[item.toolStatus ?? "unknown"].tone}>
          {toolStates[item.toolStatus ?? "unknown"].label}
        </span>
      ) : (
        <span title={`Running estimate · $${item.cumulativeCostUsd.toFixed(4)}`}>
          {item.costUsd === null ? absent : `$${item.costUsd.toFixed(4)}`}
          <span className="tw:sr-only">, running estimate ${item.cumulativeCostUsd.toFixed(4)}</span>
        </span>
      )}
    </li>
  );
}

export function Timeline({ session }: { session: Session }) {
  const client = useQueryClient();
  const [history, seek] = useState<Array<Step>>([]);
  const [restarted, setRestarted] = useState(false);
  const step = history.at(-1);
  const scope = ["timeline", session.id];
  const restart = () => {
    client.removeQueries({ queryKey: scope });
    seek([]);
  };
  const { data, error, isPlaceholderData, isFetching, refetch } = useQuery({
    // A cursor only works with the version that issued it, so a later page never changes and the first one does.
    queryKey: step ? [...scope, step.expectedVersion, step.cursor] : [...scope, "first", session.endedAt],
    queryFn: async ({ signal }) => {
      try {
        return await requests.timeline(session.id, step ?? {}, signal);
      } catch (error_) {
        // The session grew while a later page was open, so its cursor is void. Page 1 is read again.
        if (step && versionChanged(error_)) {
          restart();
          setRestarted(true);
        }
        throw error_;
      }
    },
    staleTime: step ? Infinity : 30_000,
    placeholderData: keepPreviousData,
    retry: (failures, failure) => failures < 1 && refusal(failure) === null,
    // A failed page is asked for again only by the buttons below, never by a focus, a reconnect or a reopened dialog.
    retryOnMount: false,
    refetchOnWindowFocus: (query) => query.state.status !== "error",
    refetchOnReconnect: (query) => query.state.status !== "error",
  });
  const again = () => {
    // A later page the hub refuses will be refused again, so the way out is page 1.
    if (step && refusal(error) !== null) {
      restart();
    } else {
      void refetch();
    }
  };
  const outdated = !!step && versionChanged(error);
  const absent = refusal(error) === 404;

  return (
    <>
      <div className="section-title">
        <h3>Session timeline</h3>
        <small>
          {absent ? "Summary only" : data ? (data.items.length < data.totalEvents ? `${data.items.length} of ${data.totalEvents} events, page ${history.length + 1}` : `${data.totalEvents} ${data.totalEvents === 1 ? "event" : "events"}`) : ""}
        </small>
      </div>
      {restarted && <p role="status">The session recorded new events. The timeline starts again at page 1.</p>}
      {absent ? (
        <p role="status">
          {message(error)}{" "}
          <button type="button" className="tw:text-blue tw:underline" disabled={isFetching} onClick={() => void refetch()}>
            Check again
          </button>
        </p>
      ) : error && !outdated ? (
        <>
          <p role="alert">{message(error)}</p>
          <button type="button" className="action" disabled={isFetching} onClick={again}>
            Reload timeline
          </button>
        </>
      ) : !data ? (
        <p role="status">Loading events…</p>
      ) : (
        <>
          {!data.items.length && <p>No events in this session.</p>}
          <ol
            className={`timeline tw:transition-opacity tw:duration-150 tw:motion-reduce:transition-none ${isPlaceholderData ? "tw:opacity-50" : ""}`}
            key={history.length}
            tabIndex={0}
            aria-label="Session events"
            aria-busy={isPlaceholderData}
          >
            {data.items.map((item, i) => (
              <Event key={i} item={item} />
            ))}
          </ol>
          {(history.length > 0 || data.nextCursor) && (
            <div className="section-title tw:py-3">
              <button
                type="button"
                className="action"
                disabled={!history.length}
                onClick={() => {
                  setRestarted(false);
                  seek(history.slice(0, -1));
                }}
              >
                Previous
              </button>
              <small>Page {history.length + 1}</small>
              <button
                type="button"
                className="action"
                disabled={!data.nextCursor || isPlaceholderData}
                onClick={() => {
                  setRestarted(false);
                  if (data.nextCursor) {
                    seek([...history, { cursor: data.nextCursor, expectedVersion: data.version }]);
                  }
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
