import { useEffect, useMemo, useRef, useState, type ReactNode } from "react";
import { useRouterState } from "@tanstack/react-router";
import { useInfiniteQuery, useMutation, useQuery, useQueryClient, type UseMutationResult } from "@tanstack/react-query";
import { Schema } from "effect";
import { ChevronRight } from "lucide-react";
import { Clock, Warning } from "../../ui/icons";
import { jobSections, maxLog, uuid, type Job, type JobDetail, type JobPage, type JobQuery } from "../../../contract";
import { brief, firstError } from "../../../domain/brief";
import type { Device } from "../../../domain/fleet";
import { dismissedSince, failedToo, hasFailed, heldUp, holders, hung, newestRun, offersAgain, overdue, overtakenBy, passedBefore, passedSince, rerunOf, sameJob, takers, unsettled, usualRun, type Worker } from "../../../domain/work";
import { act, dismiss, message, queryClient, requests, say, useDismissed, useFilter, useForgotten, useHub, type Hub } from "../../hub";
import { Badge, Code, CopyButton, Fact, Pill, Sheet, Tabs, Twice } from "../../ui";
import { keepPlace } from "../../ui/origin";
import { Held, isText, useSort } from "../records";
import { ago, Search, turnstashLink } from "../shared";
import { blocks, jobName, jobStates, waitWord, type Word } from "../words";
import { elapsed, momentOf, span } from "../time";

// A job sends its last output for a moment only, and All has it too.
export const sections = jobSections.filter((section) => section !== "Publishing");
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
    case "Failed":
      return hasFailed(job);
    case "Queued":
      return job.state === "queued";
    case "Publishing":
      return job.state === "publishing";
  }
}

/** How long a job ran, or has run so far. */
export const ran = ({ started, finished }: Job, now: number) => elapsed(started, finished ?? now);

/** That a failed job runs again, for its entry in a list and its panel. */
export const again = (rerun: Job, now: number) =>
  rerun.started === null ? "Another run is queued." : `Another run is under way, ${ran(rerun, now)} so far.`;

// The hub stamps a snapshot with its own clock, so a row changes only with a snapshot.
function Ago({ at }: { at: number }) {
  return ago(useHub().now, at);
}

// What is under way comes first, then what went wrong.
const states = Object.keys(jobStates);
const rankOf = (job: Job) => states.indexOf(job.state) + (job.finished === null ? states.length : 0);

const none = <p className="empty">No jobs in this view.</p>;

export function Jobs({
  list,
  footer,
  empty = none,
  project,
  memory,
  limit,
  filling,
}: {
  list: ReadonlyArray<Job>;
  /** Which list this is, because each keeps its own sort order. */
  memory: string;
  /** The project every job of the list belongs to, so the rows leave it out. */
  project?: string;
  footer?: ReactNode;
  empty?: ReactNode;
  /** Shows only the first ones, in the order picked for all of them. */
  limit?: number;
  /** Whether older jobs are being read into the list. */
  filling?: boolean;
}) {
  const { setJobId, now, jobs, workload } = useHub();
  const sort = useSort(
    list,
    [
      { label: "Job", by: (j) => `${j.project} ${j.task}` },
      { label: "Commit", by: (j) => j.commit },
      { label: "Machine", by: (j) => j.worker ?? j.pin },
      { label: "State", by: rankOf },
      { label: "Duration", by: (j) => (j.started === null ? null : (j.finished ?? now) - j.started) },
      { label: "Submitted", by: (j) => j.created },
    ],
    `jobs:${memory}`,
    (j) => j.id,
    memory === "recent" ? "sort" : "jobs",
    filling,
  );
  // Older jobs that were just read come late too. New is only one sent or ended after all the others.
  const known = list.filter((j) => !sort.late.some(({ row }) => row === j));
  const [lastSent, lastEnded] = [Math.max(...known.map((j) => j.created)), Math.max(...known.map((j) => j.finished ?? 0))];
  const cut = !!limit && list.length > limit;
  const fresh = sort.late.filter(({ row, at }) => (row.created > lastSent || (row.finished ?? 0) > lastEnded) && (!cut || at < limit)).length;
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
        {sort.select && <div className="table-tools">{sort.select}</div>}
        <table className="jobs">
          <thead>
            <tr>
              {["Job", "Commit", "Machine", "State", "Duration", "Submitted"].map((label) =>
                sort.head(label, { className: label === "Duration" ? "numeric" : undefined }),
              )}
            </tr>
          </thead>
          <tbody ref={sort.body}>
            {sort.rows.slice(0, limit).map((j) => (
              <tr key={j.id} data-opens={j.id} className="row" onClick={() => setJobId(j.id)}>
                <td>
                  <button type="button">
                    {project ? j.task : jobName(j)}
                  </button>
                </td>
                <td>
                  <code>
                    {j.commit.slice(0, 8)}
                    {j.bytes ? " + patch" : ""}
                  </code>
                </td>
                <td>{j.worker ?? (j.state === "queued" ? <Waiting job={j} workers={workload.workers} /> : (j.pin ?? "Any"))}</td>
                <State job={j} />
                <td
                  className={overdue(j, jobs, now) ? "numeric amber" : "numeric"}
                  title={overdue(j, jobs, now) ? "Longer than its recent runs" : undefined}
                >
                  {ran(j, now)}
                </td>
                <td>
                  <Ago at={j.created} /> <ChevronRight size={14} />
                </td>
              </tr>
            ))}
          </tbody>
        </table>
      </div>
      {(sort.waits || fresh > 0) && (
        <p className={limit ? "held apart muted" : "held more muted"}>
          {fresh ? (
            `${fresh} new ${fresh === 1 ? "job" : "jobs"}, ${cut ? "listed once the mouse leaves" : "at the end until the mouse leaves"}`
          ) : (
            <Held panel={!limit} />
          )}
        </p>
      )}
      {footer}
    </>
  );
}

/** A job's state, and for a failure whether it still matters. */
export function stateOf(job: Job, jobs: ReadonlyArray<Job>, dismissed: ReadonlyArray<string>): Word & { why?: string } {
  const { label, tone } = jobStates[job.state];
  if (!hasFailed(job)) {
    return { label, tone };
  }
  if (passedSince(job, jobs)) {
    return { label: `${label} · passed since`, tone: "muted" };
  }
  if (dismissed.includes(job.id) || dismissedSince(job, jobs, dismissed)) {
    return { label: `${label} · dismissed`, tone: "muted" };
  }
  // Amber as under Needs attention, once another commit has passed.
  return overtakenBy(job, jobs) ? { label: `${label} · newer passed`, tone: "amber", why: "A newer commit passed" } : { label, tone };
}

function State({ job }: { job: Job }) {
  const { label, tone, why } = stateOf(job, useHub().jobs, useDismissed());
  return (
    <td className={tone} title={why}>
      <i className="dot" /> {label}
    </td>
  );
}

function Waiting({ job, workers }: { job: Job; workers: ReadonlyArray<Worker> }) {
  const { label, tone, reason } = waitWord(job, workers);
  return (
    <span className={tone} title={reason}>
      {label}
    </span>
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
  const remembered = `queue:${project ?? ""}:match`;
  const [match, setMatch] = useFilter("match", remembered, "", isText);
  // The filter ends with its list. The next one can come from a figure such as "1 failed" and must show it.
  useForgotten(remembered);
  const memory = project ? `project:${project}` : "queue";
  useForgotten(`jobs:${memory}:sort`);
  const { real } = useHub();
  const client = useQueryClient();
  const history = useInfiniteQuery({
    queryKey: jobKeys.queue(section, project),
    queryFn: ({ pageParam, signal }) => requests.jobs({ project, section, cursor: pageParam, limit: pageParam && "270" }, signal),
    initialPageParam: undefined as string | undefined,
    getNextPageParam: (last) => last.nextCursor ?? undefined,
  });
  const loaded = useMemo(() => (history.data ? merged(history.data.pages) : snapshot), [history.data, snapshot]);
  const words = match.toLowerCase().split(/\s+/);
  const list = loaded.filter((j) => {
    const all = [j.project, j.task, j.commit, j.worker ?? j.pin, jobStates[j.state].label].join(" ").toLowerCase();
    return words.every((word) => all.includes(word));
  });

  // The poll holds only the newest queued jobs, so a change to an older one shows only in the queue counts.
  const queues = real?.jobStats?.queuedByProject;
  const moved = useMemo(
    () => [...(real?.jobs ?? []).map((j) => `${j.id}:${j.state}`), ...(queues ?? []).map((q) => `${q.project}=${q.count}`)].join(),
    [real?.jobs, queues],
  );
  const failed = history.isError && !history.isFetching;
  // An order, and a filter that finds nothing, go on to older jobs than the ones loaded, up to a few hundred.
  const { hasNextPage, isFetching, isFetchingNextPage, fetchNextPage } = history;
  const sorted = useRouterState({ select: ({ location }) => !!location.search.jobs });
  const deeper = (sorted || (!!match && !list.length)) && hasNextPage && loaded.length < 300 && !failed;
  useEffect(() => {
    if (deeper && !isFetching) {
      void fetchNextPage();
    }
  }, [deeper, isFetching, fetchNextPage]);
  // One read after another. A change must not start a long list over while it is still being read.
  const settled = useRef(moved);
  useEffect(() => {
    if (settled.current === moved || isFetching || deeper) {
      return;
    }
    settled.current = moved;
    void client.invalidateQueries({ queryKey: jobKeys.queues });
  }, [moved, isFetching, deeper, client]);

  const noMatch = `No job${section === "All" ? "" : ` under ${section}`} matches “${match}”${hasNextPage ? ` among the newest ${loaded.length}` : ""}.`;
  const empty = match ? <p className="empty">{deeper ? "Looking through older jobs…" : noMatch}</p> : undefined;
  const footer = () => {
    if (history.isPending) {
      return (
        <p className="more tw:text-muted" role="status">
          Loading the job history…
        </p>
      );
    }
    if (failed) {
      return null;
    }
    if (hasNextPage) {
      return (
        <button type="button" className="more blue tw:w-full" disabled={isFetchingNextPage} onClick={() => void fetchNextPage()}>
          {isFetchingNextPage ? "Loading more jobs…" : `Show more jobs · filter and order cover the ${loaded.length} loaded`}
        </button>
      );
    }
    return (
      list.length > 0 && (
        <p className="more muted">
          {match ? `${list.length} of ${loaded.length} jobs` : `That is all, ${loaded.length} ${loaded.length === 1 ? "job" : "jobs"}`}
        </p>
      )
    );
  };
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
      <div className="forge-find">
        <Search label="Filter jobs" placeholder="Filter by job, commit, machine or state" value={match} onChange={setMatch} />
        {(sorted || match) && hasNextPage && <small role="status">{deeper ? "Reading older jobs…" : `Covers the newest ${loaded.length} jobs`}</small>}
      </div>
      <Jobs
        memory={memory}
        list={list}
        project={project}
        filling={deeper || isFetchingNextPage}
        empty={history.isPending || failed ? null : empty}
        footer={footer()}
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
  const { jobs, workload, setMachineId } = useHub();
  const { recipes } = workload;
  const held = project ? holders(project, workload) : null;
  const snapshot = useMemo(
    () => jobs.filter((j) => (!project || j.project === project) && inSection(j, section)),
    [jobs, project, section],
  );
  return (
    <Sheet
      title={project ?? "All jobs"}
      about={!project ? "Of every project" : held ? (
        <>
          Runs only on{" "}
          {[...held].map(([name, block]) => (
            <button type="button" key={name} className="holder amber" onClick={() => setMachineId(name)}>
              {name} ({blocks[block].toLowerCase()})
              <ChevronRight size={12} />
            </button>
          ))}
        </>
      ) : "Jobs of this project"}
      close={close}
      wide
      footer={
        <button
          type="button"
          className="action primary"
          disabled={!recipes.some((r) => !project || project === r.project)}
          onClick={send}
        >
          Send job
        </button>
      }
    >
      <Tabs choices={sections} value={section} label="Job state" onChange={setSection} />
      <div className="forge-queue">
        <Queue key={project} section={section} project={project} snapshot={snapshot} />
      </div>
    </Sheet>
  );
}

const advice = new Map<Job["state"], string>([
  ["failed", "Fix it and send the new commit, or give it to an agent with Copy for agent. If it looks random, run this one again."],
  ["timed-out", "Read where the output stops. If it only needs longer, raise that limit."],
  ["lost", "Its worker went away while it ran. Check the machine, then run it again."],
]);

/** What to do about a failed job that has not passed and does not run again: `pass` is of a newer commit, `before` of its own. */
function nextStep(job: Job, jobs: ReadonlyArray<Job>, devices: ReadonlyArray<Device>, { pass, before, outdated, isStuck }: { pass?: Job; before?: Job; outdated: boolean; isStuck: boolean }) {
  if (pass) {
    return `A newer commit passed, so this is probably fixed.${outdated ? " If it is, dismiss it." : ""} If that was another branch, fix this one too.`;
  }
  if (before && job.state === "failed") {
    return !failedToo(job, jobs) && offersAgain(job, devices)
      ? "Run it again first, because this commit passed before. If it fails again, give it to an agent with Copy for agent."
      : "Compare its output with the run that passed. Copy for agent tells an agent about both.";
  }
  return isStuck ? "It probably hung. Read where the output stops, then run it again." : advice.get(job.state);
}

type Output = JobDetail & { trimmed: boolean; parts: ReadonlyArray<{ at: number; text: string }> };

// Each poll asks only for the output after the last one. A reply that starts past it follows a trim on the hub. The
// output stays in the parts it arrived in, so new output leaves text the reader selected in an earlier part alone.
function append(shown: Output | undefined, next: JobDetail): Output {
  const at = next.logStart ?? 0;
  const arrived = next.log ? [{ at, text: next.log }] : [];
  if (!shown || at > (shown.logEnd ?? 0)) {
    return { ...next, parts: arrived, trimmed: at > 0 };
  }
  const log = shown.log + next.log;
  if (log.length <= maxLog) {
    return { ...next, log, parts: [...shown.parts, ...arrived], trimmed: shown.trimmed };
  }
  const kept = log.slice(-maxLog);
  return { ...next, log: kept, parts: [{ at: at + next.log.length - kept.length, text: kept }], trimmed: true };
}

const isSession = Schema.is(uuid);

function SessionEditor({
  id,
  current,
  close,
  saved,
}: {
  id: string;
  current: string | null;
  close: () => void;
  saved: (conversationId: string | null) => Promise<void>;
}) {
  const [value, setValue] = useState(current ?? "");
  const next = value.trim();
  const save = useMutation({
    // Reopening this job can start a second edit before the first reply arrives.
    scope: { id: `jobTrace:${id}` },
    mutationFn: (conversationId: string | null) => requests.linkJob(id, { conversationId }),
    onSuccess: (_, conversationId) => saved(conversationId),
  });
  const wrong = !!next && !isSession(next);
  const busy = save.isPending;
  const ready = !!next && !wrong && next !== current && !busy;
  return (
    <form
      className="job-session tw:w-full"
      onSubmit={(event) => {
        event.preventDefault();
        if (ready) {
          save.mutate(next);
        }
      }}
      onKeyDown={(event) => {
        if (event.key === "Escape" && !event.nativeEvent.isComposing) {
          event.preventDefault();
          if (!busy) {
            close();
          }
        }
      }}
    >
      <label className="field">
        Turnstash session ID
        <input
          autoFocus
          autoComplete="off"
          autoCapitalize="none"
          spellCheck={false}
          value={value}
          readOnly={busy}
          aria-invalid={wrong}
          placeholder="Paste the UUID from Models › Traces"
          onFocus={(event) => event.target.select()}
          onChange={(event) => {
            save.reset();
            setValue(event.target.value);
          }}
        />
      </label>
      {wrong && <p role="alert">Paste the session UUID without the rest of the address.</p>}
      {save.isError && <p role="alert">{message(save.error)}</p>}
      <div className="actions">
        {current && (
          <button type="button" className="quiet tw:mr-auto" disabled={busy} onClick={() => save.mutate(null)}>
            Remove link
          </button>
        )}
        <button type="button" className="action" disabled={busy} onClick={close}>
          Cancel
        </button>
        <button type="submit" className="action primary" disabled={!ready}>
          {busy ? "Saving…" : "Save link"}
        </button>
      </div>
    </form>
  );
}

export function JobDialog({ id }: { id: string }) {
  const { setJobId, cancel, submit, refresh, devices, jobs, now, real } = useHub();
  const moved = useRef(-Infinity);
  const [editing, setEditing] = useState(false);
  const edit = useRef<HTMLButtonElement>(null);
  const stopEditing = () => {
    moved.current = performance.now();
    setEditing(false);
    requestAnimationFrame(() => edit.current?.focus());
  };
  const traceKey = ["jobTrace", id];
  const trace = useQuery({
    queryKey: traceKey,
    queryFn: ({ signal }) => requests.jobTrace(id, signal),
    enabled: !!real?.turnstash,
    gcTime: 0,
  });
  const session = real?.turnstash && trace.data;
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
  // The link editor takes the button's place while a submission can still be in flight.
  const sending = useMutation({
    mutationFn: (job: Job) => submit(job, job.pin),
    onSuccess: (id, job) => saySent(jobName(job), id, cancel),
  });
  const log = useRef<HTMLPreElement>(null);
  const follow = useRef(true);
  const job = detail.data;
  const close = () => setJobId(null);
  // Another run of the same job keeps the place in the list, so J goes on from it.
  const goTo = (button: Element, run: string) => {
    keepPlace(button);
    setJobId(run);
  };
  const openRun = ({ id: run }: Job) => (
    <button type="button" className="action" onClick={(event) => goTo(event.currentTarget, run)}>
      Open that run
    </button>
  );

  const state = job?.state;
  const shown = useRef(state);
  useEffect(() => {
    const previous = shown.current;
    shown.current = state;
    if (previous && state && previous !== state) {
      moved.current = performance.now();
      refresh();
    }
  }, [state, refresh]);
  const failed = !!job && hasFailed(job);
  const rerun = failed ? rerunOf(job, jobs) : undefined;
  const passed = failed ? passedSince(job, jobs) : undefined;
  const newest = failed ? newestRun(job, jobs) : undefined;
  const pass = failed && !passed ? overtakenBy(job, jobs) : undefined;
  const before = failed && !passed ? passedBefore(job, jobs) : undefined;
  // R opens the new run while there is one and sends another right after it ended.
  const reruns = !!rerun;
  useEffect(() => {
    if (reruns) {
      return () => void (moved.current = performance.now());
    }
  }, [reruns]);
  const usual = job?.state === "timed-out" ? hung(job, jobs) : null;
  const passes = job?.state === "timed-out" ? usualRun(job, jobs, 1) : null;
  const limit =
    job?.state === "timed-out" &&
    ` ${passes ? `Runs that passed took about ${span(passes.median)}.` : "No recent run passed that shows how long it takes."}${job.worker ? ` The limit is in the worker config on ${job.worker}, usually ~/.config/argus/rig-worker.json.` : ""}`;
  const culprit = job?.state === "failed" ? firstError(job.log) : undefined;
  const dismissed = useDismissed();
  const off = dismissed.includes(id);
  // Whether it is under Needs attention, or would be had nobody dismissed it.
  const asking = unsettled(jobs, dismissed.filter((other) => other !== id), now);
  const asks = asking.some((other) => other.id === id);
  // A newer commit passed, and the failure is still listed.
  const outdated = !!pass && asks && !off;
  const next = job && !rerun && !passed && nextStep(job, jobs, devices, { pass, before, outdated, isStuck: !!usual });
  const stood = failed && !asks && !passed ? dismissedSince(job, jobs, dismissed) : undefined;
  const others = job && asks ? asking.filter((other) => other.id !== id && sameJob(other, job)) : [];
  useEffect(() => {
    if (log.current && follow.current) {
      log.current.scrollTop = log.current.scrollHeight;
    }
    // The lines about what became of the job take height from its output.
  }, [job?.log, asks, rerun?.id, passed?.id, pass?.id, before?.id, stood?.id, others.length]);

  const problem = stopping.isError ? stopping.error : detail.isError ? detail.error : null;
  const alert = problem && (
    <p role="alert">
      {message(problem)}{" "}
      {!job && (
        <button type="button" className="tw:text-blue tw:underline" onClick={() => void detail.refetch()}>
          Try again
        </button>
      )}
    </p>
  );
  if (!job) {
    return (
      <Sheet shows={id} title="Job details" close={close}>
        {alert || <p role="status">Loading output…</p>}
      </Sheet>
    );
  }
  const stands = stateOf(job, jobs, dismissed);
  // An error that still matters stands first. Else what became of the job since does.
  const fate = failed && (rerun || passed || before || pass || asks || stood) && (
    <ul key="fate" className="stands">
      {rerun && <li>{again(rerun, now)}</li>}
      {passed && (
        <li>
          This commit passed {ago(now, passed.finished)}.
          {passed !== newest && openRun(passed)}
        </li>
      )}
      {before && (
        <li>
          This commit passed before, {ago(now, before.finished)} on {before.worker}. The cause may be random{before.worker !== job.worker && `, or ${job.worker}`}.
          {openRun(before)}
        </li>
      )}
      {pass && (
        <li>
          Commit {pass.commit.slice(0, 8)} passed {ago(now, pass.finished)}.
          {openRun(pass)}
        </li>
      )}
      {asks && (
        <li>
          {off ? "Dismissed on this device." : `${outdated ? "Still listed" : "Listed"} under Needs attention for a day${job.bytes ? "" : `, or until this commit passes${before ? " again" : ""}`}.`}
          <button type="button" className={outdated && !newest ? "action primary" : "action"} data-key="e" onClick={() => dismiss(id, !off)}>
            {off ? "Undo" : "Dismiss"}
          </button>
        </li>
      )}
      {stood && (
        <li>
          You dismissed a later failure of this job.
          {openRun(stood)}
        </li>
      )}
      {others.length > 0 && (
        <li>
          Also failed
          <span>
            {others.slice(0, 3).map((other) => (
              <button type="button" className="blue" key={other.id} onClick={(event) => goTo(event.currentTarget, other.id)}>
                {other.commit.slice(0, 8)}, {ago(now, other.finished)}
              </button>
            ))}
          </span>
        </li>
      )}
    </ul>
  );
  const fault = (failed || job.error) && (
    <div key="fault" className={`callout ${failed ? stands.tone : "amber"}`}>
      <Warning size={18} />
      <div>
        <p>
          {job.error?.replace(/\.?$/, ".") ?? `It ended with exit code ${job.exitCode ?? "unknown"}.`}
          {limit}
          {culprit && " The first line that reads like an error:"}
        </p>
        {culprit && <Code>{culprit}</Code>}
        {next && (
          <p className="next">
            <b>Next</b> {next}
          </p>
        )}
      </div>
    </div>
  );
  return (
    <Sheet
      shows={id}
      title={jobName(job)}
      status={<Pill tone={stands.tone}>{stands.label}</Pill>}
      about={<JobTimes job={job} />}
      close={close}
      footer={editing && session ? (
        <SessionEditor
          id={id}
          current={session.conversationId}
          close={stopEditing}
          saved={async (conversationId) => {
            await client.cancelQueries({ queryKey: traceKey });
            client.setQueryData(traceKey, { ...session, conversationId });
            stopEditing();
            say(conversationId ? "Linked Turnstash session" : "Removed Turnstash link");
          }}
        />
      ) : (
        <>
          <span className="job-id">
            Job&nbsp;
            <code title={job.id}>{job.id.slice(0, 8)}</code>
            <CopyButton text={job.id} label="Copy job ID" />
          </span>
          {session ? (
            <>
              {turnstashLink(session.url, session.conversationId)}
              <button type="button" ref={edit} className="action job-session" onClick={() => setEditing(true)}>
                {session.conversationId ? "Edit link" : "Link Turnstash session"}
              </button>
            </>
          ) : real?.turnstash && trace.isError && (
            <button type="button" className="action" onClick={() => void trace.refetch()}>
              Retry session link
            </button>
          )}
          {job.finished === null && (
            <Twice
              className="action"
              label="Cancel job"
              ask={job.worker ? `Stop it on ${job.worker}` : "Take it out of the queue"}
              busy={stopping.isPending || stopping.isSuccess || job.state === "cancelling"}
              act={() => stopping.mutate()}
            >
              {job.state === "cancelling" ? "Cancelling…" : "Cancel job"}
            </Twice>
          )}
          {!rerun && (
            // A second press on Cancel job or Save link must not send the job again.
            <RunAgain job={job} sending={sending} quiet={!failed || !!newest || outdated} meant={() => performance.now() - moved.current > 1500} />
          )}
          {/* It keeps its place and its meaning when that run ends. */}
          {newest && (
            <button type="button" className="action primary" data-key={rerun ? "r" : undefined} aria-label="Open the newest run" onClick={(event) => goTo(event.currentTarget, newest.id)}>
              Newest run
            </button>
          )}
        </>
      )}
    >
      {alert}
      <JobFacts job={job} />
      {stands.tone === "red" ? [fault, fate] : [fate, fault]}
      {job.state === "queued" ? (
        <Wait job={job} />
      ) : (
        <div className={failed && stands.tone === "red" ? "log failed" : "log"}>
          <div>
            <span>Output</span>
            {job.trimmed && <small>Earlier output was trimmed</small>}
            {failed && (
              <CopyButton
                shown
                className="action tw:ml-auto"
                shortcut="c"
                label="Copy for agent"
                text={brief(job, { state: jobStates[job.state].label, system: devices.find((m) => m.name === job.worker)?.system, passed: !!passed,
                  notes: [
                    before ? `The same commit passed before on ${before.worker}, so the cause may be random, such as a race${before.worker === job.worker ? "" : `, or ${job.worker}`}.` : "",
                    pass ? `A newer commit of the same job, ${pass.commit}, passed, so check first whether the cause is already fixed there.` : "",
                    usual ? `Runs that passed took about ${span(usual.median)}, so this one probably hung.` : "",
                  ].filter(Boolean),
                })}
              />
            )}
            <CopyButton text={job.log} label="Copy log" />
          </div>
          <pre
            ref={log}
            tabIndex={0}
            aria-label="Job output"
            onScroll={(e) => {
              const el = e.currentTarget;
              follow.current = el.scrollHeight - el.scrollTop - el.clientHeight < 12;
            }}
          >
            {job.parts.length ? (
              job.parts.map(({ at, text }) => <span key={at}>{text}</span>)
            ) : (
              <span className="muted">{job.finished === null ? "No output yet." : job.started === null ? "It never started." : "It ended without output."}</span>
            )}
          </pre>
        </div>
      )}
    </Sheet>
  );
}

/** When the job was sent and when it ended. */
function JobTimes({ job }: { job: Job }) {
  return (
    <>
      Sent {momentOf(job.created)}
      {job.finished !== null ? `, ended ${momentOf(job.finished)}` : <>, <Ago at={job.created} /></>}
    </>
  );
}

/** Which machines could take a queued job, and what keeps each of them from it now. */
function Wait({ job }: { job: Job }) {
  const { workload, setMachineId, devices, submit } = useHub();
  // The dashboard cannot send a patch again.
  const movable = !!job.pin && !job.bytes && offersAgain({ ...job, pin: null }, devices.filter(({ name }) => name !== job.pin));
  const moving = useMutation({
    mutationFn: async () => {
      const sentTo = await submit(job, null, job.id);
      const undo = async () => {
        await submit(job, job.pin, sentTo);
        return `It waits for ${job.pin} again`;
      };
      say(`Sent to any machine instead of ${job.pin}`, false, offersAgain(job, devices) ? () => act(undo) : undefined, sentTo);
    },
  });
  const offers = takers(job, workload.workers);
  const move = movable && heldUp(job, workload.workers) && (
    <>
      <p className="next">
        <b>Next</b> Other machines offer it. This sends the job again without a
        chosen machine and cancels this one.
      </p>
      <button type="button" className="action" aria-disabled={moving.isPending} onClick={() => !moving.isPending && moving.mutate()}>
        Send to any machine
      </button>
      {moving.isError && <p role="alert">{message(moving.error)}</p>}
    </>
  );
  return (
    <section>
      <h3>{offers.some(({ block }) => block === null) ? "Machines that can take it" : "Why it waits"}</h3>
      {!offers.length && (
        <div className="callout amber">
          <Clock size={18} />
          <div>
            <p>
              {job.pin
                ? `The sender chose ${job.pin}, which does not offer this job.`
                : "No connected machine that is approved for this project offers this job."}{" "}
              It is cancelled after a day.
            </p>
            {move}
          </div>
        </div>
      )}
      {offers.map(({ worker: { machine }, block }) => (
        <button type="button" key={machine.name} className="run" onClick={() => setMachineId(machine.name)}>
          <span className="inline">
            <Badge machine={machine} small />
            <strong>{machine.name}</strong>
          </span>
          <span className={block === null ? "green" : block === "full" ? "" : "amber"}>
            {block === null ? "Free, takes it within seconds" : blocks[block]}
          </span>
          <ChevronRight size={14} />
        </button>
      ))}
      {offers.length > 0 && heldUp(job, workload.workers) && (
        <div className="callout amber tw:mt-3">
          <Clock size={18} />
          <div>
            <p>It starts once {offers.map(({ worker }) => worker.machine.name).join(" or ")} takes jobs again. After a day it is cancelled.</p>
            {move || (
              <p className="next">
                <b>Next</b> Open the machine above to see what holds it, or cancel this job.
              </p>
            )}
          </div>
        </div>
      )}
    </section>
  );
}

/** Where the job ran, how long it waited and ran, and what it ran. */
function JobFacts({ job }: { job: Job }) {
  const { devices, jobs, now, setMachineId } = useHub();
  const usual = usualRun(job, jobs);
  const name = job.worker ?? job.pin;
  const machine = devices.find((m) => m.name === name);
  const offer = machine?.host.info?.offers.find((offer) => sameJob(offer, job));
  const runs = job.finished === null && job.started !== null;
  const late = overdue(job, jobs, now);
  const pace = [usual && `usually ${span(usual.median)}`, runs && offer && `limit ${span(offer.timeout * 1000)}`];
  return (
    <div className="facts job-facts">
      <Fact name="Machine" note={job.pin ? "chosen by the sender" : job.worker ? "picked by Forge" : job.finished === null ? "Forge picks one" : "never started"}>
        {machine ? (
          <button type="button" className="inline" onClick={() => setMachineId(machine.name)}>
            <Badge machine={machine} small />
            {machine.name}
          </button>
        ) : (
          (name ?? "Any")
        )}
      </Fact>
      <Fact name="Waited">{elapsed(job.created, job.started ?? job.finished ?? now)}</Fact>
      <Fact
        name={runs ? "Running for" : "Duration"}
        tone={late ? "amber" : ""}
        note={
          job.exitCode ? (
            <span className={hasFailed(job) ? "red" : undefined}>exit code {job.exitCode}</span>
          ) : (
            pace.filter(Boolean).join(", ")
          )
        }
      >
        {ran(job, now)}
      </Fact>
      <Fact name="Commit" note={job.bytes > 0 && `with a ${(job.bytes / 1024).toFixed(1)} KiB patch`}>
        <code>{job.commit.slice(0, 8)}</code>
        <CopyButton text={job.commit} label="Copy commit" />
      </Fact>
    </div>
  );
}

/** Cancels a job and says it twice: when it was asked to stop, and what became of it. */
export async function stop(id: string, name: string, cancel: Hub["cancel"]) {
  try {
    await cancel(id);
  } catch (error) {
    say(message(error), true);
    return;
  }
  // A worker hears of it with its next output. The hub gives up on one that went away after 90 seconds.
  for (let tries = 0; tries < 100; tries++) {
    const job = await requests.job(id).catch(() => null);
    if (job && job.finished !== null) {
      // The lists say so by then too.
      await queryClient.invalidateQueries();
      const { state } = job;
      say(state === "cancelled" ? `Cancelled ${name}` : state === "lost" ? `Lost ${name}: its worker went away` : `${name} ended before that: ${jobStates[state].label}`);
      return;
    }
    if (!tries) {
      say(`Cancelling ${name}…`);
    }
    await new Promise((resolve) => setTimeout(resolve, 1000));
  }
  say(`${name} was asked to stop and has not answered yet`, true);
}

/** Says that a job was sent. Its Undo cancels it. */
export const saySent = (name: string, id: string, cancel: Hub["cancel"]) => say(`Sent ${name}`, false, () => void stop(id, name, cancel), id);

/** The same for a job sent from where nothing else says why it failed. */
export const sent = (name: string, submitted: Promise<string>, cancel: Hub["cancel"]) =>
  submitted.then(
    (id) => saySent(name, id, cancel),
    (error: unknown) => say(message(error), true),
  );

/** Sends the same job again. The dashboard cannot resend a patch, so a patched job runs again from its CLI. */
function RunAgain({ job, sending, meant, quiet }: {
  job: Job;
  sending: UseMutationResult<string, Error, Job>;
  meant: () => boolean;
  /** Another button is the main one. */
  quiet: boolean;
}) {
  const { devices } = useHub();
  if (job.finished === null) {
    return <button type="button" hidden data-key="r" onClick={() => say("It has not ended yet")} />;
  }
  const offered = offersAgain(job, devices);
  if (job.bytes) {
    return (
      <>
        <small>This job included local changes. Run it again from your checkout.</small>
        <CopyButton
          shown
          className="action"
          label="Copy command"
          text={`node rig-hub.cjs run ${job.project} ${job.task} --repo <checkout>${job.pin ? ` --pin ${job.pin}` : ""} --wait`}
        />
      </>
    );
  }
  const reason = offered ? null : job.pin ? `${job.pin} does not offer this job now.` : "No machine offers this job now.";
  return (
    <>
      {sending.isError && <small role="alert">{message(sending.error)}</small>}
      {reason && <small>{reason}</small>}
      <button
        type="button"
        className={quiet ? "action" : "action primary"}
        data-key="r"
        disabled={reason !== null || sending.isPending}
        onClick={(event) => {
          if (meant()) {
            keepPlace(event.currentTarget);
            sending.mutate(job);
          }
        }}
      >
        Run again
      </button>
    </>
  );
}
