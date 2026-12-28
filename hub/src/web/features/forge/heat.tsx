import { useMemo } from "react";
import { minutes } from "../../../domain/fleet";
import { occupancy } from "../../../domain/job-history";
import type { Worker } from "../../../domain/work";
import { useHub } from "../../hub";
import { Badge } from "../../ui";
import { holdOf, workerWord } from "../words";

export function Sparkline({ values, gold = false }: { values: ReadonlyArray<number>; gold?: boolean }) {
  const max = Math.max(...values, 1);
  return (
    <span>
      <svg className={gold ? "spark amber" : "spark blue"} viewBox="0 0 120 32" preserveAspectRatio="none" aria-hidden="true">
        <polyline
          stroke="currentColor"
          strokeWidth="1.8"
          vectorEffect="non-scaling-stroke"
          points={values.map((n, i) => `${2 * i + 1},${29 - (26 * n) / max}`).join(" ")}
          fill="none"
        />
      </svg>
      <span className="tw:sr-only">At most {Math.max(...values, 0)} in the last hour</span>
    </span>
  );
}

function busySummary(data: ReadonlyArray<number | undefined>) {
  const reported = data.filter((n) => n !== undefined);
  if (!reported.length) {
    return "No reading in the last hour";
  }
  const average = reported.reduce((sum, n) => sum + n, 0) / reported.length;
  return `${Math.round(average * 100)}% busy on average, ${data.length - reported.length} of ${data.length} minutes without a reading`;
}

/** The jobs that ran or published and those that waited in each minute of the last hour. */
export function useJobHistory() {
  const { now, jobs, real } = useHub();
  const stats = real?.jobStats;
  return useMemo(
    () => (stats?.running.length === 60 && stats.queued.length === 60 ? stats : occupancy(jobs, now)),
    [stats, jobs, now],
  );
}

/** How many jobs ran and waited, and how busy each worker's slots were, in each minute of the last hour. */
export function LastHour({ workers }: { workers: ReadonlyArray<Worker> }) {
  const history = useJobHistory();
  return (
    <div className="last-hour">
      <div className="heat">
        <span>Active jobs</span>
        <Sparkline values={history.running} />
        <span className="blue">{history.running.at(-1)}</span>
      </div>
      <div className="heat">
        <span>Queued jobs</span>
        <Sparkline gold values={history.queued} />
        <span className="amber">{history.queued.at(-1)}</span>
      </div>
      <WorkerLoad workers={workers} />
    </div>
  );
}

/** One row per worker with how busy its slots were in each minute of the last hour. */
export function WorkerLoad({ workers }: { workers: ReadonlyArray<Worker> }) {
  const { now, open } = useHub();
  return (
    <>
      <div className="heat heat-index">
        <span>{workers.length > 0 && "Machine"}</span>
        <span className="section-title">
          <span>−60m</span>
          <span>−30m</span>
          <span>Now</span>
        </span>
        <span>{workers.length > 0 && "Slots"}</span>
      </div>
      {workers.map((w) => {
        const { machine: m, assigned, state } = w;
        const note = state === "Busy" ? holdOf(m) : state === "Ready" ? null : workerWord(w);
        const data = minutes(m.host, now).map((reading) => reading?.busy);
        return (
          <button type="button" key={m.name} className="heat" onClick={() => open(m)}>
            <span className="inline">
              <Badge small machine={m} />
              <span className="tw:min-w-0">
                <span className="tw:line-clamp-2" title={m.name}>
                  {m.name}
                </span>
                {note && <small className={`tw:block tw:text-(length:--fs-s) ${note.tone}`}>{note.label}</small>}
              </span>
            </span>
            <span className="ticks">
              <span className="tw:sr-only">{busySummary(data)}</span>
              {data.map((n, i) => (
                <i
                  key={i}
                  title={`${59 - i}m ago · ${n === undefined ? "No reading" : Math.round(n * 100) + "% busy"}`}
                  style={{
                    opacity: n === undefined ? 0 : n === 0 ? 1 : 0.24 + n * 0.76,
                    background: n === 0 ? "var(--track)" : undefined,
                  }}
                />
              ))}
            </span>
            <span className="blue">
              {assigned.length} / {m.slots}
            </span>
          </button>
        );
      })}
      {workers.length > 0 && (
        <small className="key">
          Idle <i />
          <i />
          <i />
          <i /> Busy
        </small>
      )}
    </>
  );
}
