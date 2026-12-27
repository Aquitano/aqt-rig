import { useMemo, useState } from "react";
import { ChevronRight, CircleDashed } from "lucide-react";
import { Anvil, Clock, Plus, Pulse, Warning } from "../../ui/icons";
import { setPreference, useHub, usePreference } from "../../hub";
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

const listingKey = "forge.listing";

/** Chooses which jobs the job queue lists, and opens it on the next visit to Forge unless a project's own queue is meant. */
export function showJobs(section: Section, listing = true) {
  setPreference("forge.section", section);
  setPreference(listingKey, listing);
}

/** Keeps the job queue closed on the next visit to Forge. */
export const closeListing = () => setPreference(listingKey, false);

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
  const { workers, running, publishing, queued, failed, slots, used, recipes } = workload;
  const [filter, setFilter] = useChoice("forge.filter", filters);
  const [order, setOrder] = useChoice("forge.order", orders);
  const [section, setSection] = useChoice("forge.section", sections);
  const [map, setMap] = useChoice(mapKey, maps);
  const [listing, setListing] = usePreference(listingKey, false);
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
  const flowing = map !== "Last hour" && workers.length > 0;
  const toolbar = (
    <div className="forge-toolbar">
      {flowing && <Filters workers={workers} filter={filter} setFilter={setFilter} />}
      <div>
        {flowing && <Tabs label="Worker order" choices={orders} value={order} onChange={setOrder} />}
        <Tabs label="Worker map" choices={maps} value={map} onChange={setMap} />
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
      <Legend low={low.length} inspectLow={() => open(low[0])} />
    </>
  );
  const takerLine = `${takers} of ${workers.length} ${workers.length === 1 ? "worker" : "workers"} accepting jobs`;
  return (
    <>
      <div className="forge-totals tw:grid tw:grid-cols-[repeat(4,minmax(0,1fr))_auto] tw:items-center tw:gap-5 tw:border-b tw:border-line tw:pb-5 tw:max-[760px]:grid-cols-4 tw:max-[760px]:gap-x-2.5 tw:max-[760px]:gap-y-3.5 tw:max-[560px]:grid-cols-2">
        <Metric icon={Anvil} label="Jobs" value={running + publishing} unit="running" onClick={() => queue("Running")} />
        <Metric icon={Clock} label="Queue" value={queued} unit="waiting" onClick={() => queue("Queued")} />
        <Metric
          icon={Warning}
          color={failed ? "var(--red)" : undefined}
          label="Last hour"
          value={failed}
          unit="failed"
          tone={failed ? "red" : undefined}
          onClick={() => queue("Failed")}
        />
        <Metric icon={Pulse} label="Slots" value={used} unit={`/ ${slots} busy`} />
        <div className="tw:grid tw:justify-items-end tw:gap-1.5 tw:max-[760px]:col-span-full tw:max-[760px]:flex tw:max-[760px]:flex-row-reverse tw:max-[760px]:items-center tw:max-[760px]:justify-between">
          <button type="button" className="action primary" onClick={() => open("Send job")} disabled={!recipes.length}>
            <Plus size={16} /> Send job
          </button>
          <small className="tw:text-(length:--fs-s) tw:text-muted">
            {recipes.length} {recipes.length === 1 ? "job" : "jobs"} offered
          </small>
        </div>
      </div>
      <section className="tw:my-[26px]">
        <div className="section-title">
          <h2>Recent jobs</h2>
          <button type="button" className="tw:text-blue tw:text-(length:--fs) tw:hover:underline" onClick={() => queue("All")}>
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
          {toolbar}
          {workerMap}
        </details>
      ) : (
        <section className="forge-map">
          <div className="section-title">
            <h2>Workers and projects</h2>
            <small className="tw:mr-auto">
              <i className={`dot tw:mr-[5px] ${takers ? "green" : "amber"}`} /> {takerLine}
            </small>
          </div>
          {toolbar}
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
