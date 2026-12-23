import { useMemo, useState } from "react";
import { ChevronRight, CircleDashed, Plus } from "lucide-react";
import { setPreference, useHub } from "../../hub";
import { Metric, Tabs } from "../../ui";
import { accepting, useChoice } from "../shared";
import { arrange, Filters, filters, Legend, orders } from "./filters";
import { Flow } from "./flow";
import { LastHour } from "./heat";
import { Jobs, QueueDialog, sections, type Section } from "./jobs";
import { SendTask } from "./send";
import { Onboarding } from "../overview/overview";

export { JobDialog } from "./jobs";

const recent = 8;
const maps = ["Now", "Last hour"] as const;
const mapKey = "forge.map";

/** Opens Forge's worker map on its last hour, the view that took over from Activity. */
export const openLastHour = () => setPreference(mapKey, "Last hour" satisfies (typeof maps)[number]);

/** What Forge needs before it can take a job, when no connected machine offers one. */
function NoOffers() {
  const { open, devices } = useHub();
  const waiting = devices.find((m) => m.host.awaiting?.length);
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
  const { open, devices, workload, jobs, project, setProject } = useHub();
  const { workers, running, publishing, queued, slots, used, recipes } = workload;
  const [filter, setFilter] = useChoice("forge.filter", filters);
  const [order, setOrder] = useChoice("forge.order", orders);
  const [section, setSection] = useChoice("forge.section", sections);
  const [map, setMap] = useChoice(mapKey, maps);
  const [listing, setListing] = useState(false);
  const [mapShown, showMap] = useState(false);
  const [sending, setSending] = useState<{ project?: string } | null>(null);

  const visible = useMemo(() => arrange(workers, filter, order), [workers, filter, order]);
  const latest = useMemo(() => jobs.slice(0, recent), [jobs]);
  const low = devices.filter((m) => m.slots && m.free < m.reserve);
  const takers = workers.filter(accepting).length;
  // The address names the project, so a link from another view and the Back button both land here.
  const linked = project ?? undefined;

  const queue = (next: Section, name?: string) => {
    setSection(next);
    if (name) {
      setProject(name);
    } else {
      setListing(true);
    }
  };
  const closeQueue = () => {
    setListing(false);
    if (project !== null) {
      setProject(null);
    }
  };
  if (!devices.length && !jobs.length) {
    return <Onboarding />;
  }
  if (!workers.length && !jobs.length && !linked) {
    return <NoOffers />;
  }
  const mapChoice = <Tabs label="Worker map" choices={maps} value={map} onChange={setMap} />;
  const workerMap = map === "Last hour" ? (
    <LastHour workers={workers} />
  ) : !workers.length ? (
    <NoOffers />
  ) : (
    <>
      <Filters workers={workers} filter={filter} setFilter={setFilter} order={order} setOrder={setOrder} />
      <Legend low={low.length} inspectLow={() => open(low[0])} />
      {visible.length > 0 ? (
        <Flow workers={visible} inspect={(w) => open(w.machine)} project={(name) => queue("All", name)} />
      ) : (
        <div className="tw:grid tw:justify-items-center tw:gap-3.5 tw:py-[52px] tw:text-center tw:text-muted">
          <CircleDashed />
          <h2>No {filter.toLowerCase()} workers</h2>
          <button type="button" className="action" onClick={() => setFilter("All")}>
            Show all workers
          </button>
        </div>
      )}
    </>
  );
  const takerLine = `${takers} of ${workers.length} ${workers.length === 1 ? "worker" : "workers"} accepting jobs`;
  return (
    <>
      <div className="forge-totals tw:grid tw:min-h-[108px] tw:grid-cols-[repeat(4,minmax(0,1fr))_auto] tw:items-center tw:gap-5 tw:border-y tw:border-line tw:py-[18px] tw:max-[760px]:grid-cols-4 tw:max-[760px]:gap-x-2.5 tw:max-[760px]:gap-y-3.5 tw:max-[760px]:py-[15px] tw:max-[365px]:grid-cols-2">
        <Metric label="Running jobs" value={running} onClick={() => queue("Running")} />
        <Metric label="Queued jobs" value={queued} onClick={() => queue("Queued")} />
        <Metric label="Publishing" value={publishing} onClick={() => queue("Publishing")} />
        <Metric label="Slots in use" value={used} unit={`/ ${slots}`} />
        <div className="tw:grid tw:justify-items-end tw:gap-1.5 tw:max-[760px]:col-span-full tw:max-[760px]:flex tw:max-[760px]:flex-row-reverse tw:max-[760px]:items-center tw:max-[760px]:justify-between">
          <button type="button" className="action primary" onClick={() => setSending({})} disabled={!recipes.length}>
            <Plus size={16} /> Send job
          </button>
          <small className="tw:text-xs tw:text-muted">
            {recipes.length} {recipes.length === 1 ? "job" : "jobs"} offered
          </small>
        </div>
      </div>
      <section className="tw:my-[30px]">
        <div className="section-title">
          <h2>Recent jobs</h2>
          <button type="button" className="tw:text-blue tw:text-sm tw:hover:underline" onClick={() => queue("All")}>
            View job queue <ChevronRight size={15} />
          </button>
        </div>
        <Jobs list={latest} />
      </section>
      {!devices.length ? (
        <Onboarding />
      ) : workers.length > 0 && !running && !publishing ? (
        <details
          className="forge-map"
          open={mapShown || map === "Last hour"}
          onToggle={(e) => showMap(e.currentTarget.open)}
        >
          <summary>
            Workers and projects · {takerLine}. Nothing runs now.
          </summary>
          <div className="tw:mt-3">{mapChoice}</div>
          {workerMap}
        </details>
      ) : (
        <section className="forge-map">
          <div className="section-title">
            <h2>Workers and projects</h2>
            <small className="tw:mr-auto">
              <i className={`dot tw:mr-[5px] ${takers ? "green" : "amber"}`} /> {takerLine}
            </small>
            {mapChoice}
          </div>
          {workerMap}
        </section>
      )}
      {(listing || linked) && (
        <QueueDialog
          project={linked}
          section={section}
          setSection={setSection}
          send={() => setSending({ project: linked })}
          close={closeQueue}
        />
      )}
      {sending && <SendTask project={sending.project} close={() => setSending(null)} />}
    </>
  );
}
