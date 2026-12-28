import { useMemo } from "react";
import { useRouterState } from "@tanstack/react-router";
import { ChevronRight, CircleDashed } from "lucide-react";
import { Anvil, Clock, Plus, Pulse, Warning } from "../../ui/icons";
import { setPreference, useHub } from "../../hub";
import { Metric, Tabs } from "../../ui";
import { accepting, useChoice } from "../shared";
import { arrange, Filters, filters, Legend, orders } from "./filters";
import { Flow } from "./flow";
import { LastHour } from "./heat";
import { Jobs, QueueDialog, sections } from "./jobs";
import { workerStates } from "../words";
import { Onboarding, useFailures } from "../overview/overview";

export { JobDialog } from "./jobs";

const recent = 8;
const maps = ["Now", "Last hour"] as const;
const mapKey = "forge.map";

/** Opens Forge's worker map on its last hour, the view that took over from Activity. */
export const openLastHour = () => setPreference(mapKey, "Last hour" satisfies (typeof maps)[number]);

/** What Forge needs before it can take a job, when no connected machine offers one. */
function NoOffers() {
  const { open, devices } = useHub();
  const waiting = devices.find((m) => m.host.awaiting?.length || m.ignored.length);
  return (
    <div className="tw:grid tw:justify-items-center tw:gap-3.5 tw:py-[52px] tw:text-center tw:text-muted">
      <CircleDashed />
      <h2>No jobs offered</h2>
      {waiting ? (
        <>
          <p className="tw:max-w-[430px]">{waiting.name} offers jobs for a project you have not approved for it.</p>
          <button type="button" className="action" onClick={() => open(waiting)}>
            Review {waiting.name}
          </button>
        </>
      ) : devices.every((m) => m.host.seen === null) ? (
        <>
          <p className="tw:max-w-[430px]">No machine runs a worker yet. A worker takes Forge jobs and sends telemetry.</p>
          <button type="button" className="action" onClick={() => open("Connect")}>
            Connect machine
          </button>
        </>
      ) : (
        <p className="tw:max-w-[430px]">
          The connected machines send telemetry and reports only. To take Forge jobs, a machine needs a project and a
          named job in its worker config.
        </p>
      )}
    </div>
  );
}

export function Forge() {
  const { open, devices, workload, jobs, project, setProject, queue: listed, setQueue } = useHub();
  const { workers, running, publishing, queued, slots, used, recipes } = workload;
  const failures = useFailures();
  const [filter, setFilter] = useChoice("workers", "forge.filter", filters);
  const [order, setOrder] = useChoice("order", "forge.order", orders);
  const [map, setMap] = useChoice("map", mapKey, maps);
  const arrangedBy = useRouterState({ select: ({ location }) => !!location.search.sort });
  const section = sections.find((name) => name === listed);

  const visible = useMemo(() => arrange(workers, filter, order), [workers, filter, order]);
  const low = devices.filter((m) => m.slots && m.free < m.reserve);
  const takers = workers.filter(accepting).length;
  // The address names the project, so a link from another view and the Back button both land here.
  const linked = project ?? undefined;

  const closeQueue = () => {
    setQueue(null);
    setProject(null);
  };
  if (!devices.length && !jobs.length) {
    return <Onboarding />;
  }
  if (!workers.length && !jobs.length && !linked) {
    return <NoOffers />;
  }
  const flowing = map !== "Last hour" && workers.length > 0;
  const toolbar = (
    <div className="forge-toolbar">
      {flowing && <Filters workers={workers} filter={filter} setFilter={setFilter} />}
      <div>
        {flowing && <Tabs label="Machine order" choices={orders} value={order} onChange={setOrder} />}
        <Tabs label="Machine map" choices={maps} value={map} onChange={setMap} />
      </div>
    </div>
  );
  const workerMap = map === "Last hour" ? (
    <LastHour workers={workers} />
  ) : !workers.length ? (
    <NoOffers />
  ) : (
    <>
      {visible.length > 0 ? (
        <Flow workers={visible} inspect={(w) => open(w.machine)} project={setProject} />
      ) : (
        <div className="tw:grid tw:justify-items-center tw:gap-3.5 tw:py-[52px] tw:text-center tw:text-muted">
          <CircleDashed />
          <h2>No machine is {filter === "All" ? "listed" : workerStates[filter].label.toLowerCase()}</h2>
          <button type="button" className="action" onClick={() => setFilter("All")}>
            Show all machines
          </button>
        </div>
      )}
      <Legend low={low.length} inspectLow={() => open(low[0])} />
    </>
  );
  const takerLine = `${takers} of ${workers.length} ${workers.length === 1 ? "machine" : "machines"} accepting jobs`;
  return (
    <>
      <div className="forge-totals tw:grid tw:grid-cols-[repeat(4,minmax(0,1fr))_auto] tw:items-center tw:gap-5 tw:border-b tw:border-line tw:pb-5 tw:max-[760px]:grid-cols-4 tw:max-[760px]:gap-x-2.5 tw:max-[760px]:gap-y-3.5 tw:max-[560px]:grid-cols-2">
        <Metric icon={Anvil} label="Jobs" value={running + publishing} unit="running" onClick={() => setQueue("Running")} />
        <Metric icon={Clock} label="Queue" value={queued} unit="waiting" onClick={() => setQueue("Queued")} />
        <Metric
          icon={Warning}
          color={failures.color}
          label="Failures"
          value={failures.open}
          unit="open"
          tone={failures.tone}
          onClick={() => setQueue("Failed")}
        />
        <Metric icon={Pulse} label="Slots" value={used} unit={`/ ${slots} busy`} />
        <div className="tw:grid tw:justify-items-center tw:gap-1.5 tw:max-[760px]:col-span-full tw:max-[760px]:flex tw:max-[760px]:flex-row-reverse tw:max-[760px]:items-center tw:max-[760px]:justify-between">
          <button type="button" className="action primary" onClick={() => open("Send job")} disabled={!recipes.length}>
            <Plus size={16} /> Send job
          </button>
          <small className="tw:text-(length:--fs-s) tw:text-muted">
            {recipes.length} {recipes.length === 1 ? "job" : "jobs"} to choose from
          </small>
        </div>
      </div>
      <section className="tw:my-[26px]">
        <div className="section-title">
          <h2>
            Recent jobs{" "}
            {jobs.length > recent && <small>{arrangedBy ? `${recent} of the newest ${jobs.length}, sorted` : `The newest ${recent}`}</small>}
          </h2>
          <button type="button" className="tw:text-blue tw:text-(length:--fs) tw:hover:underline" onClick={() => setQueue("All")}>
            View all jobs <ChevronRight size={15} />
          </button>
        </div>
        <Jobs memory="recent" list={jobs} limit={recent} />
      </section>
      {!devices.length ? (
        <Onboarding />
      ) : (
        <section className="forge-map">
          <div className="section-title">
            <h2>Machines and projects</h2>
            <small className="tw:mr-auto">
              <i className={`dot tw:mr-[5px] ${takers ? "green" : "amber"}`} /> {takerLine}
            </small>
          </div>
          {toolbar}
          {workerMap}
        </section>
      )}
      {(section || linked) && (
        <QueueDialog
          project={linked}
          section={section ?? "All"}
          setSection={setQueue}
          send={() => open("Send job")}
          close={closeQueue}
        />
      )}
    </>
  );
}
