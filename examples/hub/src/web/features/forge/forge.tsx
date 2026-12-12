import { useMemo, useState } from "react";
import { ArrowUpRight, ChevronRight, CircleDashed } from "lucide-react";
import { live, useHub, usePreference } from "../../hub";
import { Metric } from "../../ui";
import { arrange, Filters, filters, Legend, oneOf, orders, type Filter, type Order } from "./filters";
import { Flow } from "./flow";
import { Jobs, QueueDialog, sections, type Section } from "./jobs";
import { SendTask } from "./send";

export { JobDialog } from "./jobs";

const recent = 8;

export function Forge() {
  const { open, devices, workload, jobs, project, setProject } = useHub();
  const { workers, projects, running, publishing, queued, slots, used, recipes } = workload;
  const [filter, setFilter] = usePreference<Filter>("forge.filter", "All", oneOf(filters));
  const [order, setOrder] = usePreference<Order>("forge.order", "Fleet", oneOf(orders));
  const [section, setSection] = usePreference<Section>("forge.section", "All", oneOf(sections));
  const [listing, setListing] = useState(false);
  const [sending, setSending] = useState<{ project?: string } | null>(null);

  const visible = useMemo(() => arrange(workers, filter, order), [workers, filter, order]);
  const latest = useMemo(() => jobs.slice(0, recent), [jobs]);
  const low = devices.filter((m) => m.slots && m.free < m.reserve);
  const accepting = workers.filter(
    (w) => w.state !== "Offline" && w.free && !w.machine.reserved && w.machine.free >= w.machine.reserve,
  );
  // The address names the project, so a link from another view and the Back button both land here.
  const linked = project !== null && (live || projects.some((p) => p.name === project)) ? project : undefined;

  const queue = (next: Section, name?: string) => {
    setSection(next);
    if (name) setProject(name);
    else setListing(true);
  };
  const closeQueue = () => {
    setListing(false);
    if (project !== null) setProject(null);
  };
  return (
    <>
      <div className="forge-totals tw:grid tw:min-h-[108px] tw:grid-cols-[repeat(4,minmax(0,1fr))_auto] tw:items-center tw:gap-5 tw:border-y tw:border-line tw:py-[18px] tw:max-[760px]:grid-cols-4 tw:max-[760px]:gap-x-2.5 tw:max-[760px]:gap-y-3.5 tw:max-[760px]:py-[15px] tw:max-[365px]:grid-cols-2">
        <Metric label="Running jobs" value={running} onClick={() => queue("Running")} />
        <Metric label="Queued jobs" value={queued} onClick={() => queue("Queued")} />
        <Metric label="Publishing" value={publishing} onClick={() => queue("Publishing")} />
        <Metric label="Slots in use" value={used} unit={`/ ${slots}`} onClick={() => open("Activity")} />
        <button
          className="tw:text-right tw:text-sm tw:font-medium tw:text-blue tw:max-[760px]:col-span-full tw:max-[760px]:flex tw:max-[760px]:items-center tw:max-[760px]:gap-[5px] tw:max-[760px]:py-1"
          onClick={() => setSending({})}
          disabled={!recipes.length}
        >
          Send job <ArrowUpRight size={16} />
          <small className="tw:mt-1.5 tw:block tw:text-xs tw:max-[760px]:mt-0 tw:max-[760px]:ml-auto">
            {live ? `${recipes.length} ${recipes.length === 1 ? "offer" : "offers"}` : "Simulation"}
          </small>
        </button>
      </div>
      <Filters workers={workers} filter={filter} setFilter={setFilter} order={order} setOrder={setOrder} />
      <Legend low={low.length} inspectLow={() => open(low[0])} />
      {visible.length > 0 ? (
        <Flow workers={visible} inspect={(w) => open(w.machine)} project={(name) => queue("All", name)} />
      ) : (
        <div className="tw:grid tw:justify-items-center tw:gap-3.5 tw:py-[52px] tw:text-center tw:text-muted">
          <CircleDashed />
          <h2>{workers.length ? `No ${filter.toLowerCase()} workers` : "No jobs advertised"}</h2>
          {workers.length ? (
            <button className="action" onClick={() => setFilter("All")}>
              Show all workers
            </button>
          ) : (
            <>
              <p className="tw:max-w-[430px]">
                Add a project checkout and a named job to a worker configuration. The worker advertises its Git commit
                when it connects.
              </p>
              <button className="action" onClick={() => open("Connect")}>
                Connect worker
              </button>
            </>
          )}
        </div>
      )}
      <div className="tw:flex tw:items-center tw:justify-between tw:gap-5 tw:border-y tw:border-line tw:py-4 tw:text-[13px] tw:text-muted tw:max-[760px]:text-xs">
        <span>
          <i className={accepting.length ? "dot green tw:mr-[5px]" : "dot amber tw:mr-[5px]"} /> {accepting.length}{" "}
          {accepting.length === 1 ? "worker" : "workers"} accepting jobs
        </span>
        <button className="tw:text-blue tw:hover:underline" onClick={() => queue("All")}>
          View job queue <ChevronRight size={15} />
        </button>
      </div>
      <section className="tw:my-[30px]">
        <h2>Recent jobs</h2>
        <Jobs list={latest} />
      </section>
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
