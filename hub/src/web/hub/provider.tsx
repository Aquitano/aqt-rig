import { useQuery } from "@tanstack/react-query";
import { createContext, use, useMemo, type ReactNode } from "react";
import { useShallow } from "zustand/shallow";
import type { BadgeChoice, Finding, HubData, Job, JobQuery, Sources } from "../../contract";
import { rebadge, type Device } from "../../domain/fleet";
import { pauseOf, work, type Recipe } from "../../domain/work";
import { requests } from "./client";
import { useNow } from "./clock";
import type { Page } from "./mode";
import { useNavigation } from "./navigation";
import { offerOf, useDismissed } from "./preferences";
import { fleetQuery, hideNotice, inTurn, isBehind, queryClient, sourcesQuery, isPanel, pastQuery, setPanel, useSession, type Panel } from "./state";

type Section = JobQuery["section"];
export type Open = (view: Page | Panel | Device) => void;
/** A finding with the machine it belongs to. */
export type MachineFinding = Finding & { id: string };

// Written out, not inferred: the views read this type, and the router's type is built from the views.
export type Hub = {
  /**
   * The hub's time of the readings on screen. It moves with each answer from the hub, and with the wall clock while
   * the hub does not answer, so the ages on screen keep counting.
   */
  now: number;
  revision: number;
  devices: Array<Device>;
  /** Every machine's findings, the failing ones first. */
  findings: ReadonlyArray<MachineFinding>;
  sources: Sources;
  /** Every open job the hub sent, and the newest finished ones. */
  jobs: Array<Job>;
  workload: ReturnType<typeof work>;
  real: HubData | null;
  traceId: string | null;
  project: string | null;
  /** The part of the job queue that is open over Forge. */
  queue: string | null;
  refresh: () => void;
  open: Open;
  /** Goes to a view and closes what is open over it. */
  visit: (page: Page, queue?: Section) => void;
  setJobId: (id: string | null) => void;
  setMachineId: (id: string | null) => void;
  setTraceId: (id: string | null) => void;
  setProject: (name: string | null) => void;
  setQueue: (section: Section | null) => void;
  /** Opens the new job and gives its ID. */
  submit: (recipe: Recipe, pin?: string | null, /** An unfinished job it takes the place of. */ replaces?: string) => Promise<string>;
  cancel: (id: string) => Promise<void>;
  /** Pauses a machine or lifts the pause, and tells what holds from then on. */
  reserve: (machine: Device) => Promise<string>;
  /** Shows the choice at once and saves it. Null returns the machine to its automatic badge. */
  setBadge: (machine: Device, choice: BadgeChoice | null) => Promise<void>;
};

const noSources: Sources = { router: null, turnstash: null, traces: null };
const started = Date.now();

function useHubValue(): Hub {
  const { revision, badges } = useSession(useShallow((state) => ({ revision: state.revision, badges: state.badges })));
  const { traceId, project, queue, move } = useNavigation();
  const dismissed = useDismissed();
  const fleet = useQuery(fleetQuery);
  const feeds = useQuery(sourcesQuery);
  const past = useQuery({ ...pastQuery, enabled: !!fleet.data }).data?.jobs;

  const real = fleet.data?.real ?? null;
  const devices = useMemo(
    () =>
      (fleet.data?.devices ?? noDevices).map((device) => {
        const d = asking(device, dismissed);
        if (!Object.hasOwn(badges, d.name)) {
          return d;
        }
        const pending = badges[d.name];
        const { badge: _, ...host } = d.host;
        return { ...rebadge(d, pending.choice), host: pending.choice ? { ...host, badge: pending.choice } : host };
      }),
    [fleet.data, badges, dismissed],
  );
  const sources = feeds.data ?? noSources;
  const behind = !!real && isBehind(fleet);
  const wall = useNow(behind);
  const now = real ? real.at + (behind ? Math.max(0, wall - fleet.dataUpdatedAt) : 0) : started;
  const jobs = useMemo(() => {
    const newest = real?.jobs ?? noJobs;
    const known = new Set(newest.map(({ id }) => id));
    const older = past?.filter(({ id }) => !known.has(id)) ?? noJobs;
    return older.length ? [...newest, ...older].sort((a, b) => b.created - a.created) : newest;
  }, [real?.jobs, past]);
  const findings = useMemo(() => {
    const all = devices.flatMap((machine) => machine.host.findings.map((f) => ({ ...f, id: machine.name })));
    return [...all.filter((f) => f.severity === "failing"), ...all.filter((f) => f.severity !== "failing")];
  }, [devices]);
  const workload = useMemo(() => work(devices, jobs, real?.jobStats), [devices, jobs, real?.jobStats]);

  const actions = useMemo(() => {
    const refresh = () => {
      useSession.setState((state) => ({ revision: state.revision + 1 }));
      void queryClient.invalidateQueries();
    };
    const setJobId = (id: string | null) => move({ job: id });
    const setMachineId = (id: string | null) => {
      useSession.setState({ lead: null });
      move({ machine: id });
    };
    const open: Open = (view) => {
      if (typeof view === "object") {
        setMachineId(view.name);
      } else if (isPanel(view)) {
        setPanel(view);
      } else {
        move({ page: view });
      }
    };
    return {
      refresh,
      open,
      setJobId,
      setMachineId,
      setTraceId: (id: string | null) => move({ session: id }),
      setProject: (name: string | null) => move({ project: name }),
      setQueue: (section: Section | null) => move({ queue: section }),
      visit: (page: Page, section?: Section) =>
        move({ page, job: null, machine: null, session: null, project: null, queue: section ?? null }),
      async submit({ project, task, commit }: Recipe, pin?: string | null, replaces?: string) {
        const result = await requests.submit({ project, task, commit, patch: "", pin: pin ?? undefined, replaces });
        if (replaces) {
          hideNotice(replaces);
        }
        setJobId(result.id);
        refresh();
        return result.id;
      },
      async cancel(id: string) {
        await requests.cancel(id);
        hideNotice(id);
        refresh();
      },
      async reserve(machine: Device) {
        await requests.reserve({ id: machine.name, reserved: !machine.host.reserved });
        // Done only once the page knows, so a second press means the opposite.
        const isFresh = await queryClient.invalidateQueries({ queryKey: fleetQuery.queryKey }, { throwOnError: true }).then(
          () => true,
          () => false,
        );
        const { name } = machine;
        const after = queryClient.getQueryData(fleetQuery.queryKey)?.devices.find((d) => d.name === name);
        if (!machine.host.reserved) {
          return `${name} is paused and takes no new jobs`;
        }
        // The page could not read the fleet again, so it does not know what else pauses the machine.
        if (!isFresh || !after) {
          return `${name} is no longer paused by you`;
        }
        // On battery or with a full disk a machine pauses itself, and lifting the operator's pause does not end that.
        const pause = pauseOf(after);
        return pause
          ? `${name} resumes once ${pause === "battery" ? "it is plugged in" : "its disk has room"}`
          : `${name} takes new jobs again`;
      },
      async setBadge(machine: Device, choice: BadgeChoice | null) {
        const name = machine.name;
        const pending = { choice };
        const latest = () => useSession.getState().badges[name] === pending;
        useSession.setState((state) => ({ badges: { ...state.badges, [name]: pending } }));
        try {
          // A choice replaced while it waited its turn is never sent, and its failure no longer matters.
          await inTurn(`badge:${name}`, async () => {
            if (latest()) {
              await requests.badge(name, choice);
            }
          });
          if (latest()) {
            await queryClient.invalidateQueries({ queryKey: fleetQuery.queryKey });
          }
        } catch (error) {
          if (latest()) {
            throw error;
          }
        } finally {
          if (latest()) {
            useSession.setState(({ badges: { [name]: _, ...badges } }) => ({ badges }));
          }
        }
      },
    };
  }, [move]);

  return useMemo(
    () => ({ ...actions, now, revision, devices, findings, sources, jobs, workload, real, traceId, project, queue }),
    [actions, now, revision, devices, findings, sources, jobs, workload, real, traceId, project, queue],
  );
}

/** The machine as it is once its pause is set or lifted, so that reserving it takes that back. */
export const flipped = (machine: Device): Device => ({ ...machine, host: { ...machine.host, reserved: !machine.host.reserved } });

/** A machine whose offers wait for an approval, without the projects the operator chose to ignore here. */
function asking(device: Device, dismissed: ReadonlyArray<string>): Device {
  const isIgnored = ({ project }: { project: string }) => dismissed.includes(offerOf(device.name, project));
  const { awaiting = [] } = device.host;
  const ignored = awaiting.filter(isIgnored);
  return ignored.length ? { ...device, ignored, host: { ...device.host, awaiting: awaiting.filter((offer) => !isIgnored(offer)) } } : device;
}

const noDevices: Array<Device> = [];
const noJobs: Array<Job> = [];
const Context = createContext<Hub | null>(null);

export function HubProvider({ children }: { children: ReactNode }) {
  return <Context value={useHubValue()}>{children}</Context>;
}

export function useHub(): Hub {
  const hub = use(Context);
  if (!hub) {
    throw new Error("No hub in this view");
  }
  return hub;
}
