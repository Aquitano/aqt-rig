import { QueryClient, queryOptions, useQuery } from "@tanstack/react-query";
import { useEffect } from "react";
import { create } from "zustand";
import type { BadgeChoice, Job, Sources } from "../../contract";
import { device } from "../../domain/fleet";
import { message, requests, type Tagged } from "./client";
import { pilot, trial } from "./mode";
import { offerOf } from "./preferences";

/** What opens over any page without changing the address. */
const panels = ["Connect", "New CLI token", "Send job", "Search", "Shortcuts"] as const;
export type Panel = (typeof panels)[number];
export const isPanel = (view: string): view is Panel => panels.some((panel) => panel === view);
export type Connection = "pilot" | "trial" | "connecting" | "live" | "reconnecting" | "offline";

type Notice = { text: string; bad: boolean; undo?: () => void; /** What it is about. A later message about the same takes its place. */ about: string; until: number };

type Session = {
  panel: Panel | null;
  /** What the last action did, or why it failed, after the earlier ones that can still be undone. */
  notices: ReadonlyArray<Notice>;
  /** The machine whose panel starts with the projects that wait for approval, because that was opened. */
  lead: string | null;
  revision: number;
  /** A badge the operator chose that the hub has not confirmed yet, by machine. It shows at once, in every view. */
  badges: Record<string, { choice: BadgeChoice | null }>;
};

// What this tab holds besides the hub's answers.
export const useSession = create<Session>(() => ({
  panel: null,
  notices: [],
  lead: null,
  revision: 0,
  badges: {},
}));

// What was asked for while the browser goes back. That takes it a moment, and the step would take a window or an
// address from in between back too.
let waiting: Array<() => void> | null = null;
let limit: ReturnType<typeof setTimeout>;

/** Goes back in the history, and lets what is asked for meanwhile wait until the page shows the result. */
export function goBack(history: { go: (steps: number) => void }, steps = 1) {
  waiting ??= [];
  history.go(-steps);
  clearTimeout(limit);
  limit = setTimeout(arrived, 500);
}

/** The page shows where the browser went. */
export function arrived() {
  clearTimeout(limit);
  const asked = waiting;
  waiting = null;
  asked?.forEach((run) => run());
}

/** Whether `run` waits for a step back. */
export function waits(run: () => void) {
  waiting?.push(run);
  return waiting !== null;
}

/** The messages whose action can still be undone. The next message must not take that away. */
const undoable = () => useSession.getState().notices.filter(({ undo }) => undo);

// Connect may hold a token the hub cannot show again, so it asks before Back closes it, and stays through any other move.
// What an earlier action said would read as an answer to the next one.
export function setPanel(panel: Panel | null) {
  if (!panel || !waits(() => setPanel(panel))) {
    useSession.setState(panel ? { panel, notices: undoable() } : { panel });
  }
}

/** The window or panel on top of the others. The document has them in the order they were opened. */
export const topDialog = () => [...document.querySelectorAll<HTMLDialogElement>("dialog[open]")].at(-1);

/** Asks a window to close, as Escape does. One with a form can refuse. */
export const askToClose = (dialog?: Element) => dialog?.dispatchEvent(new Event("cancel", { cancelable: true }));

/** Opens the search over any view or panel, or closes it. A window with a form keeps the page, because a jump would discard it. */
export function toggleSearch() {
  if (!document.querySelector("dialog[open]:not(.sheet, .palette)")) {
    setPanel(useSession.getState().panel === "Search" ? null : "Search");
  }
}

/** Says for a moment what became of an action whose result may be out of sight. */
export const say = (text: string, bad = false, undo?: () => void, about = text) =>
  useSession.setState({
    notices: [...undoable().filter((notice) => notice.about !== about).slice(-2), { text, bad, undo, about, until: Date.now() + (undo ? 30_000 : bad ? 9000 : 4000) }],
  });

/** Shows the messages again once a panel opened or closed, because they must lie in the topmost one to be seen and pressed. */
export const carryNotice = () => useSession.setState(({ notices }) => (notices.length ? { notices: [...notices] } : {}));

/**
 * Takes away the message about something, also when that is settled, such as the Undo of a job that was cancelled. With a
 * revoked machine go those about its projects, or their Undo would approve one on the next machine of that name.
 */
export const hideNotice = (about: string) =>
  useSession.setState(({ notices }) => ({ notices: notices.filter((notice) => notice.about !== about && !notice.about.startsWith(offerOf(about, ""))) }));

/** Runs an action that has no view of its own to answer in, and says for a moment what became of it. */
export function act(run: () => Promise<string>, undo?: () => Promise<string>, about?: string) {
  run().then(
    (done) => say(done, false, undo && (() => act(undo, undefined, about)), about),
    (error: unknown) => say(message(error), true),
  );
}

export function useNotices() {
  const notices = useSession((state) => state.notices);
  useEffect(() => {
    if (!notices.length) {
      return;
    }
    // They leave together. One that left alone would move the Undo of another under the pointer.
    const last = Math.max(...notices.map(({ until }) => until));
    const timer = setTimeout(() => useSession.setState({ notices: [] }), last - Date.now());
    return () => clearTimeout(timer);
  }, [notices]);
  return notices;
}

export const closeSearch = () => useSession.setState(({ panel }) => ({ panel: panel === "Search" ? null : panel }));

// A hub on localhost answers while the machine is offline.
// Logs, job pages and timelines no view shows any more are dropped after five minutes.
export const queryClient = new QueryClient({
  defaultOptions: {
    queries: { networkMode: "always", retry: 2, retryDelay: 1500, staleTime: 2000, gcTime: 5 * 60_000 },
    mutations: { networkMode: "always" },
  },
});

// Requests in one scope reach the hub one after another, in the order they were made.
export const inTurn = (scope: string, send: () => Promise<void>) =>
  queryClient
    .getMutationCache()
    .build<void, Error, void, unknown>(queryClient, { scope: { id: scope }, mutationFn: send })
    .execute();

const poll = 5000;

// Until the first answer each poll starts over as pending and forgets why the one before failed.
let failure: Error | null = null;

export const fleetQuery = queryOptions({
  queryKey: ["fleet"],
  queryFn: async ({ signal }) => {
    const real = await requests.fleet(signal).catch((error: unknown) => {
      failure = error instanceof Error ? error : new Error(String(error));
      throw error;
    });
    return { real, devices: real.hosts.map((host) => device(host, real.at)) };
  },
  refetchInterval: poll,
});

const most = 300;
type Past = { jobs: ReadonlyArray<Job>; ended?: string; at: number };

/**
 * The newest finished jobs, further back than the fleet's few. What became of a failure stays known however many jobs
 * follow it. It is read again once another job ended. The hub also drops old jobs, so the count can stay the same, and the
 * fleet can miss a job that ran for long, so it is read now and then as well.
 */
export const pastQuery = queryOptions({
  queryKey: ["past"],
  queryFn: async ({ signal, client }): Promise<Past> => {
    const real = client.getQueryData(fleetQuery.queryKey)?.real;
    const count = real?.jobStats?.finishedByProject.reduce((sum, project) => sum + project.count, 0);
    const last = real?.jobs.reduce((latest, { finished }) => Math.max(latest, finished ?? 0), 0);
    const ended = count === undefined ? undefined : `${count} ${last}`;
    const known = client.getQueryData<Past>(["past"]);
    if (known && ended !== undefined && known.ended === ended && Date.now() - known.at < 10 * 60_000) {
      return known;
    }
    const jobs: Array<Job> = [];
    let cursor: string | undefined;
    // One request, unless an older hub ignores the limit and answers in pages of 30.
    do {
      const page = await requests.jobs({ section: "Finished", cursor, limit: `${most}` }, signal);
      jobs.push(...page.jobs);
      cursor = page.nextCursor ?? undefined;
    } while (cursor && jobs.length < most);
    return { jobs, ended, at: Date.now() };
  },
  refetchInterval: 60_000,
});

export const sourcesQuery = queryOptions({
  queryKey: ["sources"],
  queryFn: ({ signal, client }) => requests.sources(client.getQueryData<Tagged<Sources>>(["sources"]), signal),
  select: ({ data }) => data,
  refetchInterval: poll,
});

/** The hub answered before but not the latest poll, so every view shows the last snapshot. */
export const isBehind = (fleet: { data?: unknown; isError: boolean; failureCount: number }) =>
  fleet.data !== undefined && (fleet.isError || fleet.failureCount > 0);

/** Whether the hub answers, and why not. Only the frame shows it, so the views do not render again when it changes. */
export function useConnection() {
  const fleet = useQuery(fleetQuery);
  const feeds = useQuery(sourcesQuery);
  const stale = isBehind(fleet);
  const unanswered = !fleet.data && fleet.errorUpdateCount > 0;
  const reason = fleet.isError ? fleet.error : unanswered ? failure : stale ? fleet.failureReason : null;
  const connection: Connection = fleet.isError || unanswered
    ? "offline"
    : !fleet.data
      ? "connecting"
      : fleet.failureCount > 0
        ? "reconnecting"
        : pilot
          ? "pilot"
          : trial
            ? "trial"
            : "live";
  return {
    connection,
    stale,
    error: reason ? message(reason) : "",
    sourcesError: feeds.isError ? message(feeds.error) : "",
  };
}
