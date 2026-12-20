import { useEffect, useMemo, useRef, type ReactNode } from "react";
import { useInfiniteQuery, useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { ChevronRight } from "lucide-react";
import { jobSections, maxLog, type Job, type JobDetail, type JobPage, type JobQuery } from "../../../contract";
import { age } from "../../../domain/fleet";
import { message, requests, useHub } from "../../hub";
import { CopyButton, Detail, Modal, Tabs } from "../../ui";
import { jobStates } from "../words";
import { elapsed, minuteOf } from "../time";

export const sections = jobSections;
export type Section = JobQuery["section"];

const queues = ["forge", "jobs"] as const;
export const jobKeys = {
  queues,
  queue: (section: Section, project?: string) => [...queues, section, project ?? null] as const,
  job: (id: string) => ["forge", "job", id] as const,
};

function inSection(job: Job, section: Section) {
  switch (section) {
    case "All":
      return true;
    case "Finished":
      return job.finished !== null;
    case "Running":
      return job.state === "running" || job.state === "cancelling";
    case "Queued":
      return job.state === "queued";
    case "Publishing":
      return job.state === "publishing";
  }
}

const since = (at: number, now: number) => age(Math.max(0, now - at) / 1000);
const ran = ({ started, finished }: Job, now: number) => elapsed(started, finished ?? now);

// The hub stamps a snapshot with its own clock, so a row changes only with a snapshot.
function Ago({ at }: { at: number }) {
  return since(at, useHub().now);
}

const none = <p className="empty">No jobs in this view.</p>;

export function Jobs({
  list,
  footer,
  empty = none,
}: {
  list: ReadonlyArray<Job>;
  footer?: ReactNode;
  empty?: ReactNode;
}) {
  const { setJobId, now } = useHub();
  if (!list.length) {
    return (
      <>
        {empty}
        {footer}
      </>
    );
  }
  return (
    <>
      <div className="grid-scroll">
        <table className="jobs">
          <thead>
            <tr>
              <th>Job</th>
              <th>Commit</th>
              <th>Worker</th>
              <th>State</th>
              <th className="numeric">Duration</th>
              <th>Submitted</th>
            </tr>
          </thead>
          <tbody>
            {list.map((j) => (
              <tr key={j.id} className="row" onClick={() => setJobId(j.id)}>
                <td>
                  <button type="button">
                    {j.project} · {j.task}
                  </button>
                </td>
                <td>
                  <code>
                    {j.commit.slice(0, 8)}
                    {j.bytes ? " + patch" : ""}
                  </code>
                </td>
                <td>{j.worker || j.pin || "Automatic"}</td>
                <td className={jobStates[j.state].tone}>{jobStates[j.state].label}</td>
                <td className="numeric">{ran(j, now)}</td>
                <td>
                  <Ago at={j.created} /> <ChevronRight size={14} />
                </td>
              </tr>
            ))}
          </tbody>
        </table>
      </div>
      {footer}
    </>
  );
}

function merged(pages: ReadonlyArray<JobPage>) {
  const seen = new Set<string>();
  return pages.flatMap((page) => page.jobs).filter((job) => !seen.has(job.id) && seen.add(job.id));
}

function Queue({
  section,
  project,
  snapshot,
}: {
  section: Section;
  project?: string;
  snapshot: ReadonlyArray<Job>;
}) {
  const { jobs, real } = useHub();
  const client = useQueryClient();
  const history = useInfiniteQuery({
    queryKey: jobKeys.queue(section, project),
    queryFn: ({ pageParam, signal }) => requests.jobs({ project, section, cursor: pageParam }, signal),
    initialPageParam: undefined as string | undefined,
    getNextPageParam: (last) => last.nextCursor ?? undefined,
  });
  const list = useMemo(() => (history.data ? merged(history.data.pages) : snapshot), [history.data, snapshot]);

  // The poll holds only the newest queued jobs, so a change to an older one shows only in the queue counts.
  const queues = real?.jobStats?.queuedByProject;
  const moved = useMemo(
    () => [...jobs.map((j) => `${j.id}:${j.state}`), ...(queues ?? []).map((q) => `${q.project}=${q.count}`)].join(),
    [jobs, queues],
  );
  const settled = useRef(moved);
  useEffect(() => {
    if (settled.current === moved) {
      return;
    }
    settled.current = moved;
    void client.invalidateQueries({ queryKey: jobKeys.queues });
  }, [moved, client]);

  const failed = history.isError && !history.isFetching;
  return (
    <div aria-busy={history.isPending}>
      {failed && (
        <p role="alert">
          {history.isFetchNextPageError ? "Could not load more jobs" : "Could not load the job history"}: {message(history.error)}{" "}
          <button
            type="button"
            className="tw:text-blue tw:underline"
            onClick={() => void (history.isFetchNextPageError ? history.fetchNextPage() : history.refetch())}
          >
            Try again
          </button>
        </p>
      )}
      <Jobs
        list={list}
        empty={history.isPending || failed ? null : undefined}
        footer={
          history.isPending ? (
            <p className="more tw:text-muted" role="status">
              Loading the job history…
            </p>
          ) : (
            history.hasNextPage &&
            !failed && (
              <button
                type="button"
                className="more blue tw:w-full"
                disabled={history.isFetchingNextPage}
                onClick={() => void history.fetchNextPage()}
              >
                {history.isFetchingNextPage ? "Loading more jobs…" : "Show more jobs"}
              </button>
            )
          )
        }
      />
    </div>
  );
}

export function QueueDialog({
  project,
  section,
  setSection,
  send,
  close,
}: {
  project?: string;
  section: Section;
  setSection: (section: Section) => void;
  send: () => void;
  close: () => void;
}) {
  const {
    jobs,
    workload: { recipes },
  } = useHub();
  const snapshot = useMemo(
    () => jobs.filter((j) => (!project || j.project === project) && inSection(j, section)),
    [jobs, project, section],
  );
  return (
    <Modal title={project ?? "Job queue"} close={close} wide>
      <Tabs choices={sections} value={section} label="Job state" onChange={setSection} />
      <div className="forge-queue">
        <Queue section={section} project={project} snapshot={snapshot} />
      </div>
      <div className="actions">
        <button
          type="button"
          className="action primary"
          disabled={!recipes.some((r) => !project || project === r.project)}
          onClick={send}
        >
          Send job
        </button>
      </div>
    </Modal>
  );
}

type Output = JobDetail & { trimmed: boolean };

// Each poll asks only for the output after the last one. A reply that starts past it follows a trim on the hub.
function append(shown: Output | undefined, next: JobDetail): Output {
  if (!shown || (next.logStart ?? 0) > (shown.logEnd ?? 0)) {
    return { ...next, trimmed: (next.logStart ?? 0) > 0 };
  }
  const log = shown.log + next.log;
  return { ...next, log: log.slice(-maxLog), trimmed: shown.trimmed || log.length > maxLog };
}

export function JobDialog({ id }: { id: string }) {
  const { setJobId, cancel, refresh } = useHub();
  const client = useQueryClient();
  const detail = useQuery({
    queryKey: jobKeys.job(id),
    queryFn: async ({ signal }) => {
      const shown = client.getQueryData<Output>(jobKeys.job(id));
      return append(shown, await requests.job(id, shown?.logEnd, signal));
    },
    // Output only moves while the job does. A job that cannot be read at all stops until someone asks again.
    refetchInterval: ({ state }) =>
      state.data ? (state.data.finished === null ? 1000 : false) : state.status === "error" ? false : 1000,
  });
  const stopping = useMutation({ mutationFn: () => cancel(id) });
  const log = useRef<HTMLPreElement>(null);
  const follow = useRef(true);
  const job = detail.data;
  const close = () => setJobId(null);

  const state = job?.state;
  const shown = useRef(state);
  useEffect(() => {
    const previous = shown.current;
    shown.current = state;
    if (previous && state && previous !== state) {
      refresh();
    }
  }, [state, refresh]);
  useEffect(() => {
    if (log.current && follow.current) {
      log.current.scrollTop = log.current.scrollHeight;
    }
  }, [job?.log]);

  const problem = stopping.isError ? stopping.error : detail.isError ? detail.error : null;
  return (
    <Modal
      title={job ? `${job.project} · ${job.task} · ${jobStates[job.state].label}` : "Job details"}
      close={close}
      wide
    >
      {problem && (
        <p role="alert">
          {message(problem)}{" "}
          {!job && (
            <button type="button" className="tw:text-blue tw:underline" onClick={() => void detail.refetch()}>
              Try again
            </button>
          )}
        </p>
      )}
      {!job && !problem && <p role="status">Loading output…</p>}
      {job && (
        <>
          <JobSummary job={job} />
          {job.error && <p role="alert">{job.error}</p>}
          {job.trimmed && <p className="tw:text-muted">Earlier output was trimmed.</p>}
          <pre
            ref={log}
            className="forge-log"
            tabIndex={0}
            aria-label="Job output"
            onScroll={(e) => {
              const el = e.currentTarget;
              follow.current = el.scrollHeight - el.scrollTop - el.clientHeight < 12;
            }}
          >
            {job.log || (job.state === "queued" ? "Waiting for an eligible worker." : "No output yet.")}
          </pre>
          <div className="actions">
            <CopyButton text={job.log} label="Copy log" shown className="action" />
            {job.finished === null && (
              <button
                type="button"
                className="action amber"
                disabled={stopping.isPending || stopping.isSuccess || job.state === "cancelling"}
                onClick={() => stopping.mutate()}
              >
                Cancel job
              </button>
            )}
            <RunAgain job={job} />
            <button type="button" className="action" onClick={close}>
              Close
            </button>
          </div>
        </>
      )}
    </Modal>
  );
}

/** Where and how long the job ran, in one sentence, then what it ran. */
function JobSummary({ job }: { job: Job }) {
  const { devices, now, setMachineId } = useHub();
  const worker = job.worker ?? job.pin;
  const machine = worker && devices.some((m) => m.name === worker) && (
    <button type="button" className="blue" onClick={() => setMachineId(worker)}>
      {worker}
    </button>
  );
  const at = machine || worker;
  let sentence;
  if (job.started === null) {
    sentence =
      job.finished === null ? (
        <>
          Queued <Ago at={job.created} />, waiting for {at || "a worker that offers it"}
        </>
      ) : (
        <>Ended at {minuteOf(job.finished)} before a worker took it</>
      );
  } else if (job.finished === null) {
    sentence = (
      <>
        {jobStates[job.state].label} on {at} for {ran(job, now)}
      </>
    );
  } else {
    sentence = (
      <>
        Ran {ran(job, now)} on {at}, finished {minuteOf(job.finished)}
        {job.exitCode !== null && ` · exit ${job.exitCode}`}
      </>
    );
  }
  return (
    <>
      <p className="job-summary">{sentence}</p>
      <Detail name="Source">
        <code>{job.commit.slice(0, 8)}</code> <CopyButton text={job.commit} label="Copy commit" />
        {job.bytes > 0 && ` + ${job.bytes.toLocaleString()} byte patch`}
      </Detail>
      <Detail name="Job ID">
        <code>{job.id}</code> <CopyButton text={job.id} label="Copy job ID" />
      </Detail>
    </>
  );
}

/** Sends the same job again. The dashboard cannot resend a patch, so a patched job runs again from its CLI. */
function RunAgain({ job }: { job: Job }) {
  const {
    devices,
    submit,
    workload: { recipes },
  } = useHub();
  const again = useMutation({
    mutationFn: () => submit({ project: job.project, label: job.task, commit: job.commit }, job.pin ?? undefined),
  });
  if (job.finished === null) {
    return null;
  }
  const pinned = devices.find((m) => m.name === job.pin)?.host;
  const offered = job.pin
    ? !!pinned?.approved?.includes(job.project) &&
      !!pinned.info?.offers.some((o) => o.project === job.project && o.task === job.task)
    : recipes.some((r) => r.project === job.project && r.label === job.task);
  const reason = job.bytes
    ? "This job carried a patch. Send it again from the CLI."
    : offered
      ? null
      : job.pin
        ? `${job.pin} does not offer this job now.`
        : "No worker offers this job now.";
  return (
    <>
      {again.isError && <small role="alert">{message(again.error)}</small>}
      {reason && <small>{reason}</small>}
      <button
        type="button"
        className="action primary"
        disabled={reason !== null || again.isPending}
        onClick={() => again.mutate()}
      >
        Run again
      </button>
    </>
  );
}
