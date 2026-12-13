import { QueryClient, queryOptions, useQuery } from "@tanstack/react-query";
import { create } from "zustand";
import type { BadgeChoice, JobDetail } from "../../contract";
import { device, type Device } from "../../domain/fleet";
import { demoJobs, sampleMachines } from "../../domain/sample";
import { message, requests } from "./client";
import { live, pilot, trial } from "./mode";
import { sampleSources } from "./sample-sources";

export type Panel = "Guide" | "Connect" | Device;
export type Connection = "sample" | "pilot" | "trial" | "connecting" | "live" | "reconnecting" | "offline";

type Session = {
  panel: Panel | null;
  revision: number;
  sample: Array<JobDetail>;
  sampleDevices: Array<Device>;
  demoAt: number;
  /** A badge the operator chose that the hub has not confirmed yet, by machine. It shows at once, in every view. */
  badges: Record<string, { choice: BadgeChoice | null }>;
};

// What this tab holds besides the hub's answers: the open panel and the sample fleet's local changes.
export const useSession = create<Session>(() => ({
  panel: null,
  revision: 0,
  sample: live ? [] : demoJobs(),
  sampleDevices: live ? [] : sampleMachines,
  demoAt: Date.now(),
  badges: {},
}));

const setPanel = (panel: Panel | null) => useSession.setState({ panel });
// A panel describes the view under it and closes with it. Connect may hold a token the hub cannot show again, so
// it stays through Back, Forward and any other move until it is closed in the dialog itself.
export const leaveView = () => useSession.setState((state) => (state.panel === "Connect" ? state : { panel: null }));

export const usePanel = () => [useSession((state) => state.panel), setPanel] as const;

// A hub on localhost answers while the machine is offline, and the sample fleet needs no network at all.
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

export const fleetQuery = queryOptions({
  queryKey: ["fleet"],
  queryFn: async ({ signal }) => {
    const real = await requests.fleet(signal);
    return { real, devices: real.hosts.map((host) => device(host, real.at)) };
  },
  enabled: live,
  refetchInterval: poll,
});

export const sourcesQuery = queryOptions({
  queryKey: ["sources"],
  queryFn: ({ signal }) => (live ? requests.sources(signal) : sampleSources()),
  refetchInterval: live ? poll : 30_000,
  ...(!live && { initialData: sampleSources }),
});

/** Whether the hub answers, and why not. Only the frame shows it, so the views do not render again when it changes. */
export function useConnection() {
  const fleet = useQuery(fleetQuery);
  const feeds = useQuery(sourcesQuery);
  const connection: Connection = !live
    ? "sample"
    : fleet.isError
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
    error: fleet.isError ? message(fleet.error) : "",
    sourcesError: feeds.isError ? message(feeds.error) : "",
  };
}
