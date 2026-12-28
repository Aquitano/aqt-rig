import { useId, useState, type ReactNode } from "react";
import { flushSync } from "react-dom";
import { useMutation, useQuery } from "@tanstack/react-query";
import { ChevronRight } from "lucide-react";
import type { BadgeChoice, Host, Job, ReportEvent } from "../../../contract";
import {
  absent,
  capacity,
  chosenBadge,
  eventful,
  offline,
  osName,
  percent,
  rate,
  reported,
  reportState,
  rigStatus,
  usage,
  type Device,
} from "../../../domain/fleet";
import { machineBrief } from "../../../domain/brief";
import { autoBadge } from "../../../domain/identity";
import { groupBy, overdue } from "../../../domain/work";
import { act, dismiss, flipped, message, offerOf, requests, say, useDismissed, useHub, useSession, topDialog } from "../../hub";
import { aliveSince, cause, memoryWarning, presentation, remedy } from "../findings";
import { ran, stateOf } from "../forge/jobs";
import { DiskUse } from "../machines/disk";
import { ago, GuideLink, reportLine, reportQuery, seen, Since, standing } from "../shared";
import { span, stamp } from "../time";
import {
  applyStates,
  holdOf,
  jobName,
  managerOutcomes,
  named,
  pinVerdicts,
  reportEvents,
  reportSources,
  reportStates,
  severities,
  spoken,
  syncStates,
  timerStates,
  upgradeStates,
  verdicts,
  workerWord,
} from "../words";
import { Traffic } from "../../ui/chart";
import { minuteLabel, usePointedMinute, Usage } from "../../ui/usage";
import { Anvil, Palette } from "../../ui/icons";
import { BadgeChooser, Code, CopyButton, Detail, Fact, Glyph, Pill, Sheet, Twice } from "../../ui";

function Findings({ m }: { m: Device }) {
  const { now } = useHub();
  const aliveAt = aliveSince(m.host);
  const problems = [
    ...m.host.findings.map((finding) => ({ ...finding, ...remedy(finding, m), ...presentation(finding), message: cause(finding), age: <Since m={m} of={finding} /> })),
    ...(m.memoryFull ? [memoryWarning(m, now)].map((full) => ({ ...full, guide: undefined, age: full.since === undefined ? full.age : ago(now, full.since) })) : []),
  ];
  return (
    <>
      {problems.map(({ icon: Icon, label, severity, age, message: text, code, guide, next, run }, i) => (
        <div key={i} className={`callout ${severities[severity].tone}`}>
          <Icon size={18} />
          <div>
            <strong>{label}</strong>
            <small>{age}</small>
            <p>
              {text}
              {code === "offline" && aliveAt !== null && ` The machine still sent a Rig report ${ago(now, aliveAt)}, so only the worker is down.`}
            </p>
            {guide && <GuideLink href={guide} />}
            {next && (
              <p className="next">
                <b>Next{run && ` on ${m.name}`}</b> {next}
              </p>
            )}
            {run && <Code>{run}</Code>}
          </div>
        </div>
      ))}
      {problems.length > 0 && (
        <CopyButton shown className="action for-agent" shortcut="c" label="Copy for agent" text={machineBrief(m.name, m.system, problems)} />
      )}
    </>
  );
}

function summary(name: string, values: ReadonlyArray<number | null>) {
  const read = values.filter((value) => value !== null);
  return read.length ? `${name} over the last hour, at most ${percent(Math.max(...read))}` : `No ${name} readings in the last hour`;
}

function Vitals({ m }: { m: Device }) {
  const { now } = useHub();
  const series = { cpu: usage(m.host, "cpu", now), ram: usage(m.host, "ram", now) };
  const minutes = series.cpu.length;
  const [at, pointed] = usePointedMinute(minutes);
  const graphs = [
    { of: "cpu", name: "CPU", note: `${m.cores} cores` },
    { of: "ram", name: "Memory", note: capacity(m.memory) },
  ] as const;
  const sensors = [
    m.cpuTemp !== null && ["CPU temperature", `${Math.round(m.cpuTemp)} °C`],
    m.gpuTemp !== null && ["GPU temperature", `${Math.round(m.gpuTemp)} °C`],
    m.fan !== null && ["GPU fan", percent(m.fan)],
    m.received !== null && ["Received", rate(m.received)],
    m.sent !== null && ["Sent", rate(m.sent)],
    m.power !== absent && ["Power", m.power],
  ].filter((sensor) => sensor !== false);
  return (
    <section>
      <div className={m.gpu === null ? "vitals" : "vitals three"} {...pointed}>
        {graphs.map(({ of, name, note }) => (
          <div key={of}>
            <span>
              {name} <small>{at === null ? note : minuteLabel(at, minutes)}</small>
            </span>
            <b className={of === "ram" && m.memoryFull && at === null ? "amber" : ""}>{percent(at === null ? m[of] : series[of][at])}</b>
            <Usage values={series[of]} at={at} label={summary(name, series[of])} />
          </div>
        ))}
        {m.gpu !== null && (
          <div>
            <span>GPU</span>
            <b>{percent(m.gpu)}</b>
            <progress value={m.gpu} max={100} aria-label="GPU use" />
          </div>
        )}
        <div className="vital-disk">
          <span>
            Disk{" "}
            <small>
              {capacity(m.free)} free of {capacity(m.total)}
              {m.reserve > 0 && ` · jobs stop below ${capacity(m.reserve)}`}
            </small>
          </span>
          <DiskUse machine={m} />
        </div>
      </div>
      {sensors.length > 0 && (
        <dl className="sensors">
          {sensors.map(([name, value]) => (
            <div key={name}>
              <dt>{name}</dt>
              <dd>{value}</dd>
            </div>
          ))}
        </dl>
      )}
    </section>
  );
}

function Run({ job, children }: { job: Job; children: ReactNode }) {
  const { setJobId, jobs } = useHub();
  const { label, tone } = stateOf(job, jobs, useDismissed());
  return (
    <button type="button" className="run" data-opens={job.id} onClick={() => setJobId(job.id)}>
      <strong>{jobName(job)}</strong>
      <span className={tone}>{label}</span>
      {children}
      <ChevronRight size={14} />
    </button>
  );
}

function Forge({ m }: { m: Device }) {
  const { workload, reserve, now, jobs } = useHub();
  const reserving = useMutation({
    // P works from anywhere in the panel, also where this section is out of sight.
    mutationFn: async () => say(await reserve(m), false, () => act(() => reserve(flipped(m)), undefined, m.name), m.name),
  });
  const worker = workload.workers.find((w) => w.machine.name === m.name);
  const past = jobs.filter((job) => job.worker === m.name && job.finished !== null);
  const manual = m.host.reserved;
  const hold = worker && holdOf(m);
  if (!worker && !m.host.approved?.length && !m.host.awaiting?.length && !m.ignored.length) {
    return (
      <section>
        <h3>Forge</h3>
        <p>Takes no jobs. Add a project and named jobs to its worker config to use it for Forge.</p>
        <button type="button" hidden data-key="p" onClick={() => say(`${m.name} takes no jobs, so there is nothing to pause`)} />
      </section>
    );
  }
  return (
    <section>
      <div className="section-title">
        <h3>Forge</h3>
        {worker && (
          <>
            <Pill tone={workerWord(worker).tone}>{workerWord(worker).label}</Pill>
            <small>
              {worker.state === "Busy" && hold && <span className={hold.tone}>{hold.label} · </span>}
              {worker.assigned.length} of {m.slots} slots busy
            </small>
            <button
              type="button"
              className="action"
              data-key="p"
              title={manual ? "It takes new jobs again" : "Jobs that already run finish first"}
              aria-disabled={reserving.isPending}
              onClick={() => !reserving.isPending && reserving.mutate()}
            >
              {manual ? "Resume jobs" : hold ? "Pause until I resume" : "Pause new jobs"}
            </button>
          </>
        )}
      </div>
      {reserving.isError && <p role="alert">{message(reserving.error)}</p>}
      <h4>Projects it takes jobs from</h4>
      <Projects m={m} />
      {!!worker?.assigned.length && <h4>Runs now</h4>}
      {worker?.assigned.map((job) => (
        <Run key={job.id} job={job}>
          <span className={overdue(job, jobs, now) ? "amber" : ""}>{ran(job, now)}</span>
        </Run>
      ))}
      <h4>Last jobs</h4>
      {past.slice(0, 5).map((job) => (
        <Run key={job.id} job={job}>
          <span>{ago(now, job.finished)}</span>
        </Run>
      ))}
      {!past.length && <p>None of Forge’s newest finished jobs ran here. Older ones are under All jobs in Forge.</p>}
    </section>
  );
}

/**
 * Lets a machine take a project's jobs, or no more of them, and says so with an Undo. The hub keeps the approval. That
 * nobody wants to be asked again is known only here, and Undo gives that back to a project that was `ignored`.
 */
export async function decide({ id, project, approved, ignored = false }: { id: string; project: string; approved: boolean; ignored?: boolean }, refresh: () => void) {
  const offer = offerOf(id, project);
  const set = async (wanted: boolean, quiet: boolean) => {
    await requests.approve({ id, project, approved: wanted });
    dismiss(offer, quiet);
    refresh();
  };
  // A project just withdrawn is a decision made, not one that waits.
  await set(approved, !approved);
  const undo = async () => {
    await set(!approved, ignored);
    if (!approved) {
      return `${id} takes jobs of ${project} again. Cancelled ones stay cancelled`;
    }
    return ignored ? `${project} is not approved on ${id}` : `${project} waits for approval on ${id} again`;
  };
  const done = approved ? `Approved ${project} on ${id}` : `${id} takes no more jobs of ${project}. Other devices list it as waiting for approval`;
  say(done, false, () => act(undo, undefined, offer), offer);
}

function useApproval(id: string) {
  const { refresh } = useHub();
  return useMutation({ mutationFn: (input: { project: string; approved: boolean }) => decide({ id, ...input }, refresh) });
}

const Tasks = ({ offers }: { offers: NonNullable<Host["info"]>["offers"] }) => (
  <span>
    {offers.map((o) => (
      <code key={o.task} title={`Commit ${o.head.slice(0, 8)}, ${span(o.timeout * 1000)} limit`}>
        {o.task}
      </code>
    ))}
  </span>
);

/** Before the button with the focus goes, the focus moves to the title of its panel, as when that opens. */
const focusTitle = () => topDialog()?.querySelector("h2")?.focus({ preventScroll: true });

/** The projects that wait for the operator, among the machine's problems, because nothing of theirs runs until then. */
function Awaiting({ host }: { host: Host }) {
  const { now } = useHub();
  const change = useApproval(host.id);
  const waiting = [...groupBy(host.awaiting ?? [], (o) => o.project)];
  return waiting.map(([project, offers]) => (
    <div key={project} className="callout amber">
      <Anvil size={18} />
      <div>
        <strong>{project} waits for approval</strong>
        <small>{seen(now, host.seen)}</small>
        <p>
          {host.id} offers its {offers.length === 1 ? "job" : "jobs"} {offers.map((o) => o.task).join(", ")}. Approving lets the
          project run commands there.
        </p>
        <p className="next">
          <b>Next</b> Argus cannot see the commands. Read them in the worker config on {host.id}, then approve. Ignore removes it from
          Needs attention on this device.
        </p>
        <span className="choices">
        <Twice
          className="action primary"
          label={`Approve ${project}`}
          ask={`Let it run on ${host.id}`}
          busy={change.isPending}
          act={() => {
            focusTitle();
            change.mutate({ project, approved: true });
          }}
        >
          Approve
        </Twice>
        <button
          type="button"
          className="action"
          onClick={() => {
            focusTitle();
            dismiss(offerOf(host.id, project));
            say(`Ignored ${project} on ${host.id}`, false, () => dismiss(offerOf(host.id, project), false), offerOf(host.id, project));
          }}
        >
          Ignore
        </button>
        </span>
        {change.isError && change.variables.project === project && <p role="alert">{message(change.error)}</p>}
      </div>
    </div>
  ));
}

/** A worker gets jobs only for the projects the operator approved for it. */
function Projects({ m: { host, ignored } }: { m: Device }) {
  const { workload } = useHub();
  const change = useApproval(host.id);
  const offered = groupBy(host.info?.offers ?? [], (o) => o.project);
  return (
    <>
      {!host.approved?.length && <p>None yet.</p>}
      {host.approved?.map((project) => (
        <div key={project} className="offer">
          <strong>{project}</strong>
          <Tasks offers={offered.get(project) ?? []} />
          <Twice
            className="quiet"
            label={`Withdraw ${project}`}
            ask={workload.projects.find(({ name }) => name === project)?.pins.includes(host.id) ? "Take no more and cancel those waiting" : "Take no more of its jobs"}
            busy={change.isPending}
            act={() => change.mutate({ project, approved: false })}
          >
            Withdraw
          </Twice>
        </div>
      ))}
      {[...groupBy(ignored, (o) => o.project)].map(([project, offers]) => (
        <div key={project} className="offer muted">
          <strong>{project}</strong>
          <Tasks offers={offers} />
          <small>Not approved</small>
          <button
            type="button"
            className="quiet"
            onClick={(event) => {
              const panel = event.currentTarget.closest("dialog");
              flushSync(() => dismiss(offerOf(host.id, project), false));
              panel?.querySelector<HTMLElement>(`[aria-label="${CSS.escape(`Approve ${project}`)}"]`)?.focus();
            }}
          >
            Review
          </button>
        </div>
      ))}
      {change.isError && <p role="alert">{message(change.error)}</p>}
    </>
  );
}

/** How the machine's config checkout stands against its remote. */
function distance({ unpushed, behind }: { unpushed: number; behind: number }) {
  const parts = [unpushed && `${unpushed} to push`, behind && `${behind} to pull`].filter(Boolean);
  return parts.length ? { label: parts.join(", "), tone: "amber" } : { label: "None waiting", tone: "" };
}

function Rig({ m }: { m: Device }) {
  const { now } = useHub();
  // The whole report is fetched when the machine opens, and again only after a new one arrived.
  const detail = useQuery(reportQuery(m));
  const report = detail.data?.report ?? null;
  const s = report && "health" in report ? report : null;
  const rig = rigStatus(m.host);
  const standsAt = reportState(m.host, now);
  const sync = named(syncStates, m.sync);
  const apply = rig && named(applyStates, rig.apply);
  const timer = rig && named(timerStates, rig.timer);
  const upgrade = rig && named(upgradeStates, rig.upgrade);
  const pin = s && named(pinVerdicts, s.machine.aqt_rig_pin_verdict);
  const config = s && distance(s.repo);
  const worked = s?.sync.state !== "ok" && s?.sync.last_ok_at ? Date.parse(s.sync.last_ok_at) : null;
  const notes: Array<readonly [string, string, string]> = s
    ? [
        ...(s.files.differ?.map((f) => [spoken(f.difference), f.path, "amber"] as const) ?? []),
        ...(s.waiting.files?.map((f) => [spoken(f.why), f.path, ""] as const) ?? []),
        ...(s.extensions.failed?.map((f) => [f.name, f.error, "red"] as const) ?? []),
        ...(s.upgrade.managers?.map((g) => {
          const outcome = named(managerOutcomes, g.outcome);
          return [g.manager, g.message || outcome.label, outcome.tone] as const;
        }) ?? []),
      ]
    : [];
  return (
    <section>
      <div className="section-title">
        <h3>Rig</h3>
        <small className={reportStates[standsAt.kind].tone}>
          {standsAt.kind === "accepted" ? `Reported ${ago(now, standsAt.accepted)}` : reportLine(standsAt, now)}
          {standsAt.kind === "rejected" &&
            ` · last accepted ${standsAt.accepted === null ? "never" : ago(now, standsAt.accepted)}`}
        </small>
      </div>
      {standsAt.kind === "none" && (
        <p>
          Rig reports after each normal sync or apply once it has the report URL and the worker token. If you expect one,
          check the output of the last sync on {m.name}.
        </p>
      )}
      {apply && timer && upgrade && (
        <div className="facts">
          <Fact name="Sync" tone={sync.tone} note={worked === null ? ago(now, m.syncAt) : `last worked ${ago(now, worked)}`}>
            {sync.label}
          </Fact>
          <Fact name="Apply" tone={apply.tone} note={<code>{m.revision}</code>}>
            {apply.label}
          </Fact>
          <Fact name="Timer" tone={timer.tone} note={rig?.timer === "on" && `every ${span(m.host.interval * 1000)}`}>
            {timer.label}
          </Fact>
          <Fact name="Commits" tone={config?.tone} note={s?.repo.branch || "Detached"}>
            {config?.label ?? absent}
          </Fact>
        </div>
      )}
      {m.host.rig && (
        <Detail name="Version">
          <span title={m.version}>{m.version.split(" ", 1)[0]}</span>
          {s?.machine.aqt_rig_pin && pin && (
            <span className={pin.tone || "muted"}>
              {" "}
              · the repo asks for {s.machine.aqt_rig_pin}
              {pin.tone && ` · ${pin.label}`}
            </span>
          )}
        </Detail>
      )}
      {reported(m) && (
        <Detail name="Profile">
          {m.profile} · {osName[m.os]} {m.arch}
        </Detail>
      )}
      {upgrade && rig?.upgrade !== "never" && (
        <Detail name="Last upgrade">
          <span className={upgrade.tone}>{upgrade.label}</span>
        </Detail>
      )}
      {notes.map(([name, note, tone], i) => (
        <Detail key={i} name={name}>
          {tone && <i className={`dot ${tone}`} />} {note}
        </Detail>
      ))}
      {detail.isError && <p role="alert">{message(detail.error)}</p>}
      {detail.data && report && (
        <>
          <History log={detail.data.history} id={m.name} />
          <details>
            <summary>{m.host.reportRejection ? "Last accepted report as JSON" : "Latest report as JSON"}</summary>
            <Code>{JSON.stringify(report, null, 2)}</Code>
          </details>
        </>
      )}
    </section>
  );
}

const historyRow = (entry: ReportEvent, i: number) => (
  <li key={i}>
    <i className={`dot ${verdicts[entry.verdict].tone}`} />
    <strong>{reportEvents[entry.event].label}</strong>
    <small>{reportSources[entry.source].label}</small>
    <time>{stamp(entry.at)}</time>
    <p>{entry.summary || verdicts[entry.verdict].label}</p>
  </li>
);

/** The machine's reports, with each ok sync or apply that has the same result as the report before it folded away. */
function History({ log, id }: { log: ReadonlyArray<ReportEvent>; id: string }) {
  const { shown, quiet } = eventful(log.map((entry) => ({ ...entry, id })));
  return (
    <details>
      <summary>
        History · {log.length} {log.length === 1 ? "report" : "reports"}
      </summary>
      <ol className="history">{shown.map(historyRow)}</ol>
      {quiet.length > 0 && (
        <details>
          <summary>
            {quiet.length === 1
              ? "1 report repeats the previous result"
              : `${quiet.length} reports repeat the previous result`}
          </summary>
          <ol className="history">{quiet.map(historyRow)}</ol>
        </details>
      )}
    </details>
  );
}

function heard(m: Device, now: number): ReactNode {
  if (!m.host.seen) {
    return null;
  }
  return offline(m) ? `Last heard ${ago(now, m.host.seen)}` : `Heard ${ago(now, m.host.seen)}`;
}

/** The machine the address names, over the view and any job it was opened from. */
export function MachineDialog({ id }: { id: string }) {
  const { devices, real, setMachineId, setBadge, now } = useHub();
  const asks = useSession((state) => state.lead === id);
  const [choosing, setChoosing] = useState(false);
  const chooser = useId();
  const m = devices.find((d) => d.name === id);
  const badge = useMutation({ mutationFn: (choice: BadgeChoice | null) => setBadge(m!, choice) });
  const close = () => setMachineId(null);
  if (!real) {
    return null;
  }
  if (!m) {
    return (
      <Sheet title={id} close={close}>
        <p>No machine with this ID reports to the hub. It may have been revoked.</p>
      </Sheet>
    );
  }
  const chosen = chosenBadge(m);
  const { label, tone } = standing(m);
  const about = m.host.info
    ? [m.system, m.chip, heard(m, now), m.host.info.workerVersion && `worker ${m.host.info.workerVersion}`]
    : [reported(m) && osName[m.os], "Sends Rig reports, no live readings"];
  return (
    <Sheet
      title={id}
      shows={id}
      close={close}
      lead={<Glyph choice={chosen ?? autoBadge(id)} />}
      status={<Pill tone={tone}>{label}</Pill>}
      about={about.filter(Boolean).join(" · ")}
      tools={
        <button
          type="button"
          className="icon-btn"
          aria-label="Change icon and color"
          title="Change icon and color"
          aria-expanded={choosing}
          aria-controls={chooser}
          onClick={(event) => {
            setChoosing(!choosing);
            // It opens at the top of the panel, which may be scrolled away.
            event.currentTarget.closest("dialog")?.querySelector(".sheet-body")?.scrollTo({ top: 0 });
          }}
        >
          <Palette size={17} />
        </button>
      }
    >
      {choosing && (
        <div id={chooser}>
          <BadgeChooser auto={autoBadge(id)} value={chosen} onChange={badge.mutate} />
          {badge.isError && <p role="alert">{message(badge.error)}</p>}
        </div>
      )}
      {/* What was opened stands first. */}
      {asks && <Awaiting host={m.host} />}
      <Findings m={m} />
      {!asks && <Awaiting host={m.host} />}
      {m.host.info && (
        <>
          <Vitals m={m} />
          <Forge m={m} />
        </>
      )}
      <Rig m={m} />
      {m.total > 0 && <Traffic memory="machine" choices={[m]} />}
    </Sheet>
  );
}
