import { createContext, use, useCallback, useEffect, useMemo, useState } from "react";
import type { HubData, JobDetail, Submission } from "./contract";
import { device, issues, sampleFindings, sampleMachines, type Device, type Finding } from "./fleet";
import type { Sources } from "./server/sources";
import { advance, demoJobs, sampleJob, work, type Recipe } from "./work";
import { sampleSources } from "./sample-sources";

export const live = document.getElementById("root")?.dataset.live === "true";
export const trial = document.getElementById("root")?.dataset.trial === "true";
export const pilot = document.getElementById("root")?.dataset.pilot === "true";
export type Page =
  | "Overview"
  | "Machines"
  | "Activity"
  | "Forge"
  | "Storage"
  | "Tokens"
  | "Router"
  | "Traces"
  | "Agents"
  | "Maintenance";
export type Panel = "Guide" | "Connect" | Device;
export type Open = (view: Page | Panel) => void;

export async function api<T>(path: string, value?: unknown): Promise<T> {
  if (!live) throw new Error("The sample fleet is disconnected");
  const response = await fetch(`/api/${path}`, {
    signal: AbortSignal.timeout(30_000),
    headers: { "X-Rig-Hub": "operator", "Content-Type": "application/json" },
    ...(value !== undefined && { method: "POST", body: JSON.stringify(value) }),
  });
  if (!response.ok) {
    const data: unknown = await response.json().catch(() => null);
    throw new Error(
      data && typeof data === "object" && "error" in data ? String(data.error) : `Hub returned ${response.status}`,
    );
  }
  return response.status === 204 ? (undefined as T) : response.json();
}

export function message(error: unknown) {
  return error instanceof Error ? error.message : "The request failed";
}

export function useRuntime() {
  const [time, setTime] = useState(Date.now);
  const [revision, setRevision] = useState(0);
  const [sample, setSample] = useState(() => (live ? [] : demoJobs()));
  const [devices, setDevices] = useState(() => (live ? [] : sampleMachines));
  const [error, setError] = useState("");
  const [real, setReal] = useState<HubData | null>(null);
  const [sources, setSources] = useState<Sources>(() =>
    live ? { router: null, turnstash: null, traces: null } : sampleSources(),
  );
  const [jobId, setJobId] = useState<string | null>(null);
  const [traceId, setTraceId] = useState<string | null>(null);
  const [panel, setPanel] = useState<Panel | null>(null);
  const refresh = useCallback(() => {
    if (!live) setSources(sampleSources());
    setRevision((n) => n + 1);
  }, []);
  const open: Open = (view) => {
    if (typeof view === "object" || view === "Connect" || view === "Guide") setPanel(view);
    else {
      setPanel(null);
      location.hash = view.toLowerCase();
    }
  };
  useEffect(() => {
    const timer = setInterval(() => setTime(Date.now()), 1000);
    return () => clearInterval(timer);
  }, []);
  useEffect(() => {
    if (!live) {
      const sampleTimer = setInterval(() => setSources(sampleSources()), 30000);
      return () => clearInterval(sampleTimer);
    }
    let stopped = false;
    let timer: number;
    async function read() {
      try {
        const [snapshot, services] = await Promise.all([api<HubData>("fleet"), api<Sources>("sources")]);
        if (stopped) return;
        setReal(snapshot);
        setSources(services);
        setDevices(snapshot.hosts.map((h) => device(h, snapshot.at)));
        setError("");
      } catch (error) {
        if (!stopped) setError(message(error));
      } finally {
        if (!stopped) timer = window.setTimeout(read, 5000);
      }
    }
    void read();
    return () => {
      stopped = true;
      clearTimeout(timer);
    };
  }, [revision]);

  const now = real?.at ?? time;
  const demo = useMemo(() => sample.map((job) => advance(job, time)), [sample, time]);
  const jobs = real?.jobs ?? demo;
  const findings: readonly Finding[] = live ? devices.flatMap((m) => issues(m, now)) : sampleFindings;
  const workload = useMemo(() => work(devices, jobs, live), [devices, jobs]);

  async function submit(recipe: Recipe, worker: string, pin?: string) {
    if (live) {
      const input: Submission = {
        project: recipe.project,
        task: recipe.label,
        commit: recipe.commit,
        patch: "",
        pin,
      };
      const result = await api<JobDetail>("jobs", input);
      setJobId(result.id);
      refresh();
    } else {
      const job = sampleJob(recipe, worker, Date.now(), "running");
      job.id = `handoff-${job.created}`;
      setSample((previous) => [job, ...previous]);
      setJobId(job.id);
    }
  }

  async function cancel(id: string) {
    if (live) {
      await api(`jobs/${id}/cancel`, {});
      refresh();
    } else
      setSample((list) =>
        list.map((job) => (job.id === id ? { ...job, state: "cancelled", finished: Date.now() } : job)),
      );
  }

  async function reserve(m: Device) {
    if (live) {
      await api("reserve", { id: m.name, reserved: !m.host?.reserved });
      refresh();
    } else setDevices((list) => list.map((d) => (d.name === m.name ? { ...d, reserved: !d.reserved } : d)));
  }

  return {
    time,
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
    refresh,
    panel,
    setPanel,
    open,
    jobId,
    setJobId,
    traceId,
    setTraceId,
    submit,
    cancel,
    reserve,
  };
}

export const Runtime = createContext<ReturnType<typeof useRuntime> | null>(null);
export function useHub() {
  const hub = use(Runtime);
  if (!hub) throw new Error("No hub in this view");
  return hub;
}
