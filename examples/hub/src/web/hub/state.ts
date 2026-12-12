import { QueryClient, queryOptions } from "@tanstack/react-query";
import { create } from "zustand";
import type { BadgeChoice, JobDetail } from "../../contract";
import { device, sampleMachines, type Device } from "../../domain/fleet";
import { demoJobs } from "../../domain/work";
import { requests } from "./client";
import { live } from "./mode";
import { sampleSources } from "./sample-sources";

export type Panel = "Guide" | "Connect" | Device;

type Session = {
  panel: Panel | null;
  revision: number;
  sample: JobDetail[];
  sampleDevices: Device[];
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
