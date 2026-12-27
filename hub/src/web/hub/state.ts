import { QueryClient, queryOptions, useQuery } from "@tanstack/react-query";
import { create } from "zustand";
import type { BadgeChoice } from "../../contract";
import { device } from "../../domain/fleet";
import { message, requests } from "./client";
import { pilot, trial } from "./mode";

/** What opens over any page without changing the address. */
export type Panel = "Connect" | "New CLI token" | "Send job" | "Search";
export type Connection = "pilot" | "trial" | "connecting" | "live" | "reconnecting" | "offline";

type Session = {
  panel: Panel | null;
  revision: number;
  /** A badge the operator chose that the hub has not confirmed yet, by machine. It shows at once, in every view. */
  badges: Record<string, { choice: BadgeChoice | null }>;
};

// What this tab holds besides the hub's answers.
export const useSession = create<Session>(() => ({
  panel: null,
  revision: 0,
  badges: {},
}));

// Connect may hold a token the hub cannot show again, so it stays through Back, Forward and any other move until it
// is closed in the dialog itself.
const setPanel = (panel: Panel | null) => useSession.setState({ panel });

/** Opens the search over any view or panel, or closes it. A window with a form keeps the page, because a jump would discard it. */
export function toggleSearch() {
  if (!document.querySelector("dialog[open]:not(.sheet, .palette)")) {
    setPanel(useSession.getState().panel === "Search" ? null : "Search");
  }
}

export const usePanel = () => [useSession((state) => state.panel), setPanel] as const;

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

export const sourcesQuery = queryOptions({
  queryKey: ["sources"],
  queryFn: ({ signal }) => requests.sources(signal),
  refetchInterval: poll,
});

/** Whether the hub answers, and why not. Only the frame shows it, so the views do not render again when it changes. */
/** The hub answered before but not the latest poll, so every view shows the last snapshot. */
export const isBehind = (fleet: { data?: unknown; isError: boolean; failureCount: number }) =>
  fleet.data !== undefined && (fleet.isError || fleet.failureCount > 0);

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
