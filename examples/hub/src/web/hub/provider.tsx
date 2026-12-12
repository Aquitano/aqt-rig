import { useQuery } from "@tanstack/react-query";
import { createContext, use, useEffect, useMemo, type ReactNode } from "react";
import type { BadgeChoice, HubData, Job, JobDetail, Sources, Submission } from "../../contract";
import { issues, rebadge, sampleFindings, type Device, type Finding } from "../../domain/fleet";
import { advance, nextAdvance, sampleJob, work, type Recipe } from "../../domain/work";
import { message, requests } from "./client";
import { live, pilot, trial, type Page } from "./mode";
import { useNavigation } from "./navigation";
import { fleetQuery, inTurn, queryClient, sourcesQuery, useSession, type Panel } from "./state";

export type Open = (view: Page | Panel) => void;
export type Connection = "sample" | "pilot" | "trial" | "connecting" | "live" | "reconnecting" | "offline";

// Written out, not inferred: the views read this type, and the router's type is built from the views.
export type Hub = {
  page: Page;
  /** When the readings on screen were taken. It moves with each answer from the hub, not with the clock. */
  now: number;
  revision: number;
  devices: Device[];
  findings: readonly Finding[];
  sources: Sources;
  jobs: Job[];
  demo: JobDetail[];
  workload: ReturnType<typeof work>;
  real: HubData | null;
  /** Why machines and jobs did not update. Empty while they do. */
  error: string;
  /** Why the service readings did not update. Empty while they do. */
  sourcesError: string;
  connection: Connection;
  panel: Panel | null;
  jobId: string | null;
  traceId: string | null;
  project: string | null;
  refresh: () => void;
  setPanel: (panel: Panel | null) => void;
  open: Open;
  setJobId: (id: string | null) => void;
  setTraceId: (id: string | null) => void;
  setProject: (name: string | null) => void;
  submit: (recipe: Recipe, worker: string, pin?: string) => Promise<void>;
  cancel: (id: string) => Promise<void>;
  reserve: (machine: Device) => Promise<void>;
  /** Shows the choice at once and saves it. Null returns the machine to its automatic badge. */
  setBadge: (machine: Device, choice: BadgeChoice | null) => Promise<void>;
};

const noSources: Sources = { router: null, turnstash: null, traces: null };
const started = Date.now();
const setPanel = (panel: Panel | null) => useSession.setState({ panel });
// A panel describes the view under it and closes with it. Connect may hold a token the hub cannot show again, so
// it stays through Back, Forward and any other move until it is closed in the dialog itself.
const leaveView = () => useSession.setState((state) => (state.panel === "Connect" ? state : { panel: null }));

function useHubValue(): Hub {
  const { panel, revision, sample, sampleDevices, demoAt, badges } = useSession();
  const { page, jobId, traceId, project, move } = useNavigation(leaveView);
  const fleet = useQuery(fleetQuery);
  const feeds = useQuery(sourcesQuery);

  useEffect(() => {
    if (live) return;
    const changes = sample.flatMap((job) => nextAdvance(job, demoAt) ?? []);
    if (!changes.length) return;
    const next = Math.min(...changes);
    const timer = window.setTimeout(() => useSession.setState({ demoAt: Date.now() }), Math.max(0, next - Date.now()));
    return () => window.clearTimeout(timer);
  }, [sample, demoAt]);

  const real = fleet.data?.real ?? null;
  const devices = useMemo(() => {
    if (!live) return sampleDevices;
    return (fleet.data?.devices ?? noDevices).map((d) => {
      if (!d.host || !Object.hasOwn(badges, d.name)) return d;
      const pending = badges[d.name];
      const { badge: _, ...host } = d.host;
      return { ...rebadge(d, pending.choice), host: pending.choice ? { ...host, badge: pending.choice } : host };
    });
  }, [fleet.data, sampleDevices, badges]);
  const sources = feeds.data ?? noSources;
  const now = real?.at ?? (live ? started : Math.max(feeds.dataUpdatedAt, demoAt));
  const demo = useMemo(() => sample.map((job) => advance(job, demoAt)), [sample, demoAt]);
  const jobs = real?.jobs ?? demo;
  const findings: readonly Finding[] = useMemo(
    () => (live ? devices.flatMap((machine) => issues(machine, now)) : sampleFindings),
    [devices, now],
  );
  const workload = useMemo(() => work(devices, jobs, live, real?.jobStats), [devices, jobs, real?.jobStats]);

  const error = fleet.isError ? message(fleet.error) : "";
  const sourcesError = feeds.isError ? message(feeds.error) : "";
  const connection: Connection = !live
    ? "sample"
    : fleet.isError
      ? "offline"
      : !real
        ? "connecting"
        : fleet.failureCount > 0
          ? "reconnecting"
          : pilot
            ? "pilot"
            : trial
              ? "trial"
              : "live";

  const actions = useMemo(() => {
    const refresh = () => {
      useSession.setState((state) => ({ revision: state.revision + 1 }));
      void queryClient.invalidateQueries();
    };
    const setJobId = (id: string | null) => move({ job: id });
    const open: Open = (view) => {
      if (typeof view === "object" || view === "Connect" || view === "Guide") setPanel(view);
      else move({ page: view });
    };
    return {
      refresh,
      setPanel,
      open,
      setJobId,
      setTraceId: (id: string | null) => move({ session: id }),
      setProject: (name: string | null) => move({ project: name }),
      async submit(recipe: Recipe, worker: string, pin?: string) {
        if (live) {
          const input: Submission = {
            project: recipe.project,
            task: recipe.label,
            commit: recipe.commit,
            patch: "",
            pin,
          };
          const result = await requests.submit(input);
          setJobId(result.id);
          refresh();
        } else {
          const job = sampleJob(recipe, worker, Date.now(), "running");
          job.id = `handoff-${job.created}`;
          useSession.setState((state) => ({ sample: [job, ...state.sample], demoAt: job.created }));
          setJobId(job.id);
        }
      },
      async cancel(id: string) {
        if (live) {
          await requests.cancel(id);
          refresh();
        } else
          useSession.setState((state) => ({
            demoAt: Date.now(),
            sample: state.sample.map((job) =>
              job.id === id ? { ...job, state: "cancelled", finished: Date.now() } : job,
            ),
          }));
      },
      async reserve(machine: Device) {
        if (live) {
          await requests.reserve({ id: machine.name, reserved: !machine.host?.reserved });
          refresh();
        } else
          useSession.setState((state) => ({
            sampleDevices: state.sampleDevices.map((d) =>
              d.name === machine.name ? { ...d, reserved: !d.reserved } : d,
            ),
          }));
      },
      async setBadge(machine: Device, choice: BadgeChoice | null) {
        const name = machine.name;
        if (!live) {
          useSession.setState((state) => ({
            sampleDevices: state.sampleDevices.map((d) => (d.name === name ? rebadge(d, choice) : d)),
          }));
          return;
        }
        const pending = { choice };
        const latest = () => useSession.getState().badges[name] === pending;
        useSession.setState((state) => ({ badges: { ...state.badges, [name]: pending } }));
        try {
          // A choice replaced while it waited its turn is never sent, and its failure no longer matters.
          await inTurn(`badge:${name}`, async () => {
            if (latest()) await requests.badge(name, choice);
          });
          if (latest()) await queryClient.invalidateQueries({ queryKey: fleetQuery.queryKey });
        } catch (error) {
          if (latest()) throw error;
        } finally {
          if (latest()) useSession.setState(({ badges: { [name]: _, ...badges } }) => ({ badges }));
        }
      },
    };
  }, [move]);

  return useMemo(
    () => ({
      ...actions,
      page,
      now,
      revision,
      devices,
      findings,
      sources,
      jobs,
      demo,
      workload,
      real,
      error,
      sourcesError,
      connection,
      panel,
      jobId,
      traceId,
      project,
    }),
    [
      actions,
      page,
      now,
      revision,
      devices,
      findings,
      sources,
      jobs,
      demo,
      workload,
      real,
      error,
      sourcesError,
      connection,
      panel,
      jobId,
      traceId,
      project,
    ],
  );
}

const noDevices: Device[] = [];
const Context = createContext<Hub | null>(null);

export function HubProvider({ children }: { children: ReactNode }) {
  return <Context value={useHubValue()}>{children}</Context>;
}

export function useHub(): Hub {
  const hub = use(Context);
  if (!hub) throw new Error("No hub in this view");
  return hub;
}
