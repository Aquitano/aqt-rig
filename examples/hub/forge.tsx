import { useEffect, useRef, useState } from "react";
import { ArrowLeft, ArrowRight, ArrowUpRight, ChevronRight, CircleDashed, Send } from "lucide-react";
import { age, osName, percent } from "./fleet";
import type { Job, JobDetail } from "./contract";
import { api, live, message, useHub } from "./hub";
import { Flow } from "./flow";
import { Badge, Detail, Metric, Modal, Tabs } from "./ui";
import { blocked, choose } from "./work";

const filters = ["All", "Busy", "Ready", "Reserved", "Offline"] as const;
const order = ["Fleet", "Name", "Busy first"] as const;
const sections = ["All", "Running", "Queued", "Publishing", "Finished"] as const;
type Section = (typeof sections)[number];

function SendTask({ project, close }: { project?: string; close: () => void }) {
  const {
    workload: { workers, recipes },
    submit,
  } = useHub();
  const [picked, setPicked] = useState(() => recipes.find((r) => r.project === project) ?? recipes[0]);
  const [target, setTarget] = useState("");
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);
  const task = recipes.find(
    (r) => r.project === picked?.project && r.label === picked.label && r.commit === picked.commit,
  );
  const auto = task && choose(workers, task);
  const destination = target || auto?.name;
  return (
    <Modal title={live ? "Send a job" : "Send a sample job"} close={close}>
      <p>
        {live
          ? "This submits an advertised Git commit. Use the CLI to include changes from a local checkout."
          : "Simulate an agent offloading a job. No command will run on your machines."}
      </p>
      <label className="field">
        Named job
        <select
          value={task ? recipes.indexOf(task) : ""}
          onChange={(event) => {
            setPicked(recipes[Number(event.target.value)]);
            setTarget("");
            setError("");
          }}
        >
          {!task && (
            <option value="" disabled>
              Choose an available job
            </option>
          )}
          {recipes.map((r, i) => (
            <option value={i} key={i}>
              {r.project} · {r.label} · {r.commit.slice(0, 8)}
            </option>
          ))}
        </select>
      </label>
      {task && (
        <>
          <pre className="command">{task.command ?? `Commit ${task.commit}`}</pre>
          <fieldset className="targets">
            <legend>Worker</legend>
            <label>
              <input type="radio" name="worker" checked={!target} onChange={() => setTarget("")} />
              Automatic
              <small>
                {live
                  ? "Matching revision, spare slots and CPU load"
                  : auto
                    ? `${auto.name} · Most free slots`
                    : "No available workers"}
              </small>
            </label>
            {workers.map((w) => {
              const reason = blocked(w, task);
              const m = w.machine;
              const offered = m.host?.info?.offers.some(
                (o) => o.project === task.project && o.task === task.label && o.head === task.commit,
              );
              return (
                <label key={m.name}>
                  <input
                    type="radio"
                    name="worker"
                    disabled={live ? !offered : !!reason}
                    checked={target === m.name}
                    onChange={() => setTarget(m.name)}
                  />
                  <Badge small machine={m} />
                  {m.name}
                  <small>
                    {live && !offered
                      ? "Commit or job unavailable"
                      : (reason ?? `${osName[m.os]} · ${w.free} free · ${percent(m.cpu)} CPU`)}
                  </small>
                </label>
              );
            })}
          </fieldset>
        </>
      )}
      {error && <p role="alert">{error}</p>}
      <div className="actions">
        <button className="action" disabled={busy} onClick={close}>
          Cancel
        </button>
        <button
          className="action primary"
          disabled={!task || busy || (!live && !destination)}
          onClick={async () => {
            if (!task) return;
            setBusy(true);
            try {
              await submit(task, destination ?? "", target || undefined);
              close();
            } catch (e) {
              setError(message(e));
            } finally {
              setBusy(false);
            }
          }}
        >
          <Send size={15} />
          {busy
            ? "Submitting…"
            : live
              ? target
                ? `Queue on ${target}`
                : "Queue job"
              : destination
                ? `Send to ${destination}`
                : "No capacity"}
        </button>
      </div>
    </Modal>
  );
}

function color(job: Job) {
  switch (job.state) {
    case "succeeded":
      return "green";
    case "running":
    case "publishing":
      return "blue";
    case "cancelling":
      return "amber";
    case "queued":
    case "cancelled":
      return "muted";
    default:
      return "red";
  }
}

export function JobDialog({ id }: { id: string }) {
  const { demo, now, setJobId, cancel, refresh } = useHub();
  const [detail, setDetail] = useState<JobDetail>();
  const [error, setError] = useState("");
  const [cancelling, setCancelling] = useState(false);
  const log = useRef<HTMLPreElement>(null);
  const follow = useRef(true);
  const job = live ? detail : demo.find((d) => d.id === id);
  const close = () => setJobId(null);
  useEffect(() => {
    if (!live) return;
    let stopped = false;
    let timer: number;
    let previous: Job["state"] | undefined;
    async function read() {
      try {
        const data = await api<JobDetail>(`jobs/${id}`);
        if (stopped) return;
        setDetail(data);
        setError("");
        if (previous !== data.state) refresh();
        previous = data.state;
        if (data.finished !== null) return;
      } catch (e) {
        if (!stopped) setError(message(e));
      }
      if (!stopped) timer = window.setTimeout(read, 1000);
    }
    void read();
    return () => {
      stopped = true;
      clearTimeout(timer);
    };
  }, [id, refresh]);
  useEffect(() => {
    if (log.current && follow.current) log.current.scrollTop = log.current.scrollHeight;
  }, [job?.log]);
  return (
    <Modal title={job ? job.project + " · " + job.task : "Job details"} close={close} wide>
      {error && <p role="alert">{error}</p>}
      {!job && !error && <p>Loading output…</p>}
      {job && (
        <>
          <p>
            {live ? job.id : "Simulated job"} · Submitted {age((now - job.created) / 1000)}
          </p>
          <Detail name="Worker">{job.worker ?? (job.pin ? "Waiting for " + job.pin : "Automatic")}</Detail>
          <Detail name="Source">
            <code>{job.commit}</code> · {job.bytes ? `${job.bytes.toLocaleString()} byte patch` : "clean commit"}
          </Detail>
          <Detail name="State">
            <span className={color(job)}>{job.state}</span>
            {job.exitCode !== null && ` · Exit ${job.exitCode}`}
          </Detail>
          {job.error && <p role="alert">{job.error}</p>}
          <pre
            ref={log}
            className="log"
            tabIndex={0}
            onScroll={(e) => {
              const el = e.currentTarget;
              follow.current = el.scrollHeight - el.scrollTop - el.clientHeight < 12;
            }}
          >
            {job.log || (job.state === "queued" ? "Waiting for an eligible worker." : "No output yet.")}
          </pre>
          <div className="actions">
            {job.finished === null && (
              <button
                className="action amber"
                disabled={cancelling || job.state === "cancelling"}
                onClick={async () => {
                  setCancelling(true);
                  try {
                    await cancel(id);
                  } catch (e) {
                    setError(message(e));
                    setCancelling(false);
                  }
                }}
              >
                Cancel job
              </button>
            )}
            <button className="action primary" onClick={close}>
              {job.finished !== null ? "Done" : "View on map"}
            </button>
          </div>
        </>
      )}
    </Modal>
  );
}

function filterJobs(job: Job, section: Section) {
  switch (section) {
    case "All":
      return true;
    case "Finished":
      return job.finished !== null;
    case "Running":
      return job.state === "running" || job.state === "cancelling";
    default:
      return job.state === section.toLowerCase();
  }
}

function Jobs({ list, limit }: { list: Job[]; limit?: number }) {
  const { setJobId, now } = useHub();
  const [size, setSize] = useState(30);
  if (!list.length) return <p className="empty">No jobs in this view.</p>;
  return (
    <>
      <div className="grid-scroll">
        <table className="jobs">
          <thead>
            <tr>
              <th>Job</th>
              <th>Commit</th>
              <th>Worker</th>
              <th>State</th>
              <th>Submitted</th>
            </tr>
          </thead>
          <tbody>
            {list.slice(0, limit ?? size).map((j) => (
              <tr key={j.id} className="row" onClick={() => setJobId(j.id)}>
                <td>
                  <button>
                    {j.project} · {j.task}
                  </button>
                </td>
                <td>
                  <code>
                    {j.commit.slice(0, 8)}
                    {j.bytes ? " + patch" : ""}
                  </code>
                </td>
                <td>{j.worker || j.pin || "Automatic"}</td>
                <td className={color(j)}>{j.state}</td>
                <td>
                  {age((now - j.created) / 1000)} <ChevronRight size={14} />
                </td>
              </tr>
            ))}
          </tbody>
        </table>
      </div>
      {!limit && list.length > size && (
        <button className="more blue" onClick={() => setSize((n) => n + 30)}>
          Show more jobs
        </button>
      )}
    </>
  );
}

type Dialog = { kind: "send"; project?: string } | { kind: "queue"; project?: string } | null;

export function Forge() {
  const { open, devices, workload, jobs } = useHub();
  const { workers, projects, running, publishing, queued, slots, used, recipes } = workload;
  const [filter, setFilter] = useState<(typeof filters)[number]>("All");
  const [sort, setSort] = useState<(typeof order)[number]>("Fleet");
  const [section, setSection] = useState<Section>("All");
  const [panel, setPanel] = useState<Dialog>(() => {
    const project = new URLSearchParams(location.hash.split("?")[1]).get("project");
    return project && projects.some((p) => p.name === project) ? { kind: "queue", project } : null;
  });
  const visible = workers.filter((w) => filter === "All" || w.state === filter);
  if (sort === "Name") visible.sort((a, b) => a.machine.name.localeCompare(b.machine.name));
  if (sort === "Busy first") visible.sort((a, b) => b.assigned.length - a.assigned.length);
  const low = devices.filter((m) => m.slots && m.free < m.reserve);
  const accepting = workers.filter(
    (w) => w.state !== "Offline" && w.free && !w.machine.reserved && w.machine.free >= w.machine.reserve,
  );
  const queue = (filter: Section, project?: string) => {
    setSection(filter);
    setPanel({ kind: "queue", project });
  };
  const send = (project?: string) => setPanel({ kind: "send", project });
  const close = () => {
    setPanel(null);
    if (location.hash.startsWith("#forge?")) history.replaceState(null, "", "#forge");
  };
  return (
    <>
      <div className="forge-top">
        <Metric label="Running jobs" value={running} onClick={() => queue("Running")} />
        <Metric label="Queued jobs" value={queued} onClick={() => queue("Queued")} />
        <Metric label="Publishing" value={publishing} onClick={() => queue("Publishing")} />
        <Metric label="Slots in use" value={used} unit={`/ ${slots}`} onClick={() => open("Activity")} />
        <button className="send" onClick={() => send()} disabled={!recipes.length}>
          Send job <ArrowUpRight size={16} />
          <small>{live ? `${recipes.length} ${recipes.length === 1 ? "offer" : "offers"}` : "Simulation"}</small>
        </button>
      </div>
      <div className="filters">
        <div role="group" aria-label="Worker state">
          {filters.map((f) => (
            <button key={f} aria-pressed={filter === f} onClick={() => setFilter(f)}>
              {f} <small>{f === "All" ? workers.length : workers.filter((w) => w.state === f).length}</small>
            </button>
          ))}
        </div>
        <Tabs label="Worker order" choices={order} value={sort} onChange={setSort} />
      </div>
      <div className="flow-guide">
        <span>
          <i />
          Running <ArrowRight size={13} />
        </span>
        <span>
          <i className="dash" />
          <ArrowLeft size={13} /> Publishing
        </span>
        <span>
          <i className="dots" />
          Pinned wait
        </span>
        {live && (
          <span>
            <i className="available" />
            Available
          </span>
        )}
        {low.length > 0 && (
          <button onClick={() => open(low[0])}>
            {low.length} below disk reserve <ChevronRight size={14} />
          </button>
        )}
      </div>
      {visible.length > 0 ? (
        <Flow workers={visible} inspect={(w) => open(w.machine)} project={(name) => queue("All", name)} />
      ) : (
        <div className="empty-workers">
          <CircleDashed />
          <h2>{workers.length ? `No ${filter.toLowerCase()} workers` : "No jobs advertised"}</h2>
          {workers.length ? (
            <button className="action" onClick={() => setFilter("All")}>
              Show all workers
            </button>
          ) : (
            <>
              <p>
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
      <div className="forge-foot">
        <span>
          <i className={accepting.length ? "dot green" : "dot amber"} /> {accepting.length}{" "}
          {accepting.length === 1 ? "worker" : "workers"} accepting jobs
        </span>
        <button onClick={() => queue("All")}>
          View job queue <ChevronRight size={15} />
        </button>
      </div>
      <section className="recent">
        <h2>Recent jobs</h2>
        <Jobs list={jobs} limit={8} />
      </section>
      {panel?.kind === "send" && <SendTask project={panel.project} close={close} />}
      {panel?.kind === "queue" && (
        <Modal title={panel.project ?? "Job queue"} close={close} wide>
          <Tabs choices={sections} value={section} label="Job state" onChange={setSection} />
          <Jobs list={jobs.filter((j) => (!panel.project || j.project === panel.project) && filterJobs(j, section))} />
          <div className="actions">
            <button
              className="action primary"
              disabled={!recipes.some((r) => !panel.project || panel.project === r.project)}
              onClick={() => send(panel.project)}
            >
              Send job
            </button>
          </div>
        </Modal>
      )}
    </>
  );
}
