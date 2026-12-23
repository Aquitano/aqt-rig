import { useId, useState } from "react";
import { useMutation, useQuery } from "@tanstack/react-query";
import { Palette } from "lucide-react";
import type { BadgeChoice, Host, ReportEvent } from "../../../contract";
import {
  absent,
  capacity,
  chosenBadge,
  eventful,
  offline,
  osName,
  reported,
  reportsOnly,
  reportState,
  rigStatus,
  type Device,
} from "../../../domain/fleet";
import { autoBadge } from "../../../domain/identity";
import { groupBy } from "../../../domain/work";
import { message, requests, useHub } from "../../hub";
import { presentation } from "../findings";
import { ago, GuideLink, reportLine } from "../shared";
import { span, stamp } from "../time";
import {
  applyStates,
  managerOutcomes,
  named,
  pinVerdicts,
  reportEvents,
  reportSources,
  reportStates,
  severities,
  syncStates,
  timerStates,
  upgradeStates,
  verdicts,
  workerWord,
} from "../words";
import { Traffic } from "../../ui/chart";
import { BadgeChooser, Code, Detail, Glyph, Modal } from "../../ui";

/** The heartbeat and the rig reports arrive separately, so a worker can be online while its reports are refused. */
function Delivery({ host, offline, now }: { host: Host; offline: boolean; now: number }) {
  const since = (at: number) => ago(now, at);
  const report = reportState(host, now);
  return (
    <>
      <Detail name="Worker">
        {reportsOnly(host) ? (
          <span className="muted">None</span>
        ) : !host.seen ? (
          <span className="muted">No heartbeat yet</span>
        ) : offline ? (
          <span className="amber">Offline · last heartbeat {since(host.seen)}</span>
        ) : (
          `Online · heartbeat ${since(host.seen)}`
        )}
        {host.info?.workerVersion && <small> · argus-worker {host.info.workerVersion}</small>}
      </Detail>
      <Detail name="Rig report">
        <span className={reportStates[report.kind].tone}>
          {reportLine(report, now)}
          {report.kind === "rejected" && ` · last accepted ${report.accepted === null ? "never" : since(report.accepted)}`}
        </span>
      </Detail>
      {report.kind === "none" && (
        <details>
          <summary>Expecting a report?</summary>
          <p>
            The worker sends telemetry on its own. Rig reports after each normal sync or apply once it has the report
            URL and the worker token. Status and dry runs send nothing. Check the output of the last sync or apply on{" "}
            {host.id}.
          </p>
        </details>
      )}
    </>
  );
}

/** A worker gets jobs only for the projects the operator approved for it. Each row joins a project's offers with that choice. */
function Projects({ host }: { host: Host }) {
  const { refresh } = useHub();
  const change = useMutation({
    mutationFn: (input: { project: string; approved: boolean }) => requests.approve({ id: host.id, ...input }),
    onSuccess: refresh,
  });
  const offered = groupBy(host.info?.offers ?? [], (o) => o.project);
  const rows = [
    ...Array.from(groupBy(host.awaiting ?? [], (o) => o.project), ([project, offers]) => ({
      project,
      offers,
      approved: false,
    })),
    ...(host.approved ?? []).map((project) => ({ project, offers: offered.get(project) ?? [], approved: true })),
  ];
  return (
    <>
      {rows.map(({ project, offers, approved }) => (
        <div key={project} className="detail offer">
          <span>{project}</span>
          <strong>
            {offers.map((o) => (
              <span key={o.task}>
                {o.task} · <code>{o.head.slice(0, 8)}</code> · {span(o.timeout * 1000)} limit
              </span>
            ))}
            <span className="inline">
              <span className={approved ? "green" : "amber"}>{approved ? "Approved" : "Waiting for approval"}</span>
              <button
                type="button"
                className="action"
                disabled={change.isPending}
                onClick={() => change.mutate({ project, approved: !approved })}
              >
                {approved ? "Withdraw" : "Approve"}
              </button>
            </span>
          </strong>
        </div>
      ))}
      {change.isError && <p role="alert">{message(change.error)}</p>}
    </>
  );
}

function Health({ m }: { m: Device }) {
  const { now } = useHub();
  return (
    <section>
      <h3>Health</h3>
      {m.host.findings.map((f, i) => (
        <div key={i} className="finding">
          <strong className={severities[f.severity].tone}>{presentation(f).label}</strong>
          <p>
            {f.message}
            {f.since !== undefined && <small> · {ago(now, f.since)}</small>}
          </p>
          {f.guide && <GuideLink href={f.guide} />}
          {f.check && <Code>{f.check}</Code>}
        </div>
      ))}
      <Delivery host={m.host} offline={offline(m)} now={now} />
    </section>
  );
}

function Rig({ m }: { m: Device }) {
  const { now } = useHub();
  // The whole report is fetched when the machine opens, and again only after a new one arrived.
  const detail = useQuery({
    queryKey: ["host", m.name, m.host.lastReport?.at ?? null],
    queryFn: ({ signal }) => requests.host(m.name, signal),
    placeholderData: (previous) => (previous?.id === m.name ? previous : undefined),
  });
  const report = detail.data?.report ?? null;
  const s = report && "health" in report ? report : null;
  const rig = rigStatus(m.host);
  const states = rig && {
    apply: named(applyStates, rig.apply),
    timer: named(timerStates, rig.timer),
    upgrade: named(upgradeStates, rig.upgrade),
  };
  const sync = named(syncStates, m.sync);
  const pin = s && named(pinVerdicts, s.machine.aqt_rig_pin_verdict);
  const notes = s
    ? [
        ...(s.files.differ?.map((f) => [f.path, f.difference, "amber"]) ?? []),
        ...(s.waiting.files?.map((f) => [f.path, f.why, ""]) ?? []),
        ...(s.extensions.failed?.map((f) => [f.name, f.error, "red"]) ?? []),
        ...(s.upgrade.managers?.map((g) => {
          const outcome = named(managerOutcomes, g.outcome);
          return [g.manager, g.message || outcome.label, outcome.tone];
        }) ?? []),
      ]
    : [];
  return (
    <section>
      <h3>Rig</h3>
      {!m.host.rig && <p>No rig report yet.</p>}
      {reported(m) && (
        <Detail name="Profile">
          {m.profile} · {osName[m.os]} {m.arch}
        </Detail>
      )}
      {m.host.rig && (
        <Detail name="Rig version">
          {m.version}
          {s?.machine.aqt_rig_pin && pin && (
            <>
              {` · pin ${s.machine.aqt_rig_pin} · `}
              <span className={pin.tone}>{pin.label}</span>
            </>
          )}
        </Detail>
      )}
      {s && (
        <Detail name="Config">
          {s.repo.branch || "Detached"} · {s.repo.unpushed} ahead · {s.repo.behind} behind
        </Detail>
      )}
      {states && (
        <>
          <Detail name="Last sync">
            <span className={sync.tone}>{sync.label}</span> · {ago(now, m.syncAt)}
          </Detail>
          <Detail name="Apply">
            <span className={states.apply.tone}>{states.apply.label}</span> · <code>{m.revision}</code>
          </Detail>
        </>
      )}
      {m.host.info?.configHead && (
        <Detail name="Config checkout">
          <code>{m.host.info.configHead.slice(0, 10)}</code>
        </Detail>
      )}
      {states && (
        <>
          <Detail name="Timer">
            <span className={states.timer.tone}>{states.timer.label}</span>
          </Detail>
          <Detail name="Last upgrade">
            <span className={states.upgrade.tone}>{states.upgrade.label}</span>
          </Detail>
        </>
      )}
      {notes.map(([name, note, tone], i) => (
        <Detail key={i} name={name}>
          <span className={tone}>{note}</span>
        </Detail>
      ))}
      {detail.isError && <p role="alert">{message(detail.error)}</p>}
      {detail.data && report && <History log={detail.data.history} id={m.name} />}
      {detail.data && report && (
        <>
          <details>
            <summary>{m.host.reportRejection ? "Last accepted rig report" : "Latest rig report"}</summary>
            <Code>{JSON.stringify(report, null, 2)}</Code>
          </details>
        </>
      )}
    </section>
  );
}

const historyRow = (entry: ReportEvent, i: number) => (
  <Detail key={i} name={stamp(entry.at)}>
    {reportEvents[entry.event].label} · {reportSources[entry.source].label} ·{" "}
    <span className={verdicts[entry.verdict].tone}>{verdicts[entry.verdict].label}</span>
    <br />
    {entry.summary}
  </Detail>
);

/** The machine's reports, with each ok sync or apply that has the same result as the report before it folded away. */
function History({ log, id }: { log: ReadonlyArray<ReportEvent>; id: string }) {
  const { shown, quiet } = eventful(log.map((entry) => ({ ...entry, id })));
  return (
    <details>
      <summary>
        Rig history · {log.length} {log.length === 1 ? "report" : "reports"}
      </summary>
      {shown.map(historyRow)}
      {quiet.length > 0 && (
        <details>
          <summary>
            {quiet.length === 1
              ? "1 report repeats the previous result"
              : `${quiet.length} reports repeat the previous result`}
          </summary>
          {quiet.map(historyRow)}
        </details>
      )}
    </details>
  );
}

function Forge({ m }: { m: Device }) {
  const { workload, reserve } = useHub();
  const reserving = useMutation({ mutationFn: () => reserve(m) });
  const worker = workload.workers.find((w) => w.machine.name === m.name);
  const manual = m.host.reserved;
  const projects = (m.host.approved?.length ?? 0) + (m.host.awaiting?.length ?? 0);
  return (
    <section>
      <h3>Forge</h3>
      {worker ? (
        <Detail name="Worker">
          <span className={workerWord(worker).tone}>{workerWord(worker).label}</span> · {worker.assigned.length} of{" "}
          {m.slots} slots in use
        </Detail>
      ) : (
        !projects && <p>Telemetry only. Add projects and named jobs to the worker config to take Forge jobs.</p>
      )}
      <Projects host={m.host} />
      {worker && (
        <>
          <div className="actions">
            <small>
              {manual ? "New jobs wait until you release this worker." : "Reserving lets current jobs finish first."}
            </small>
            <button type="button" className="action" onClick={() => reserving.mutate()}>
              {manual ? "Release worker" : "Reserve worker"}
            </button>
          </div>
          {reserving.isError && <p role="alert">{message(reserving.error)}</p>}
        </>
      )}
    </section>
  );
}

function Hardware({ m }: { m: Device }) {
  return (
    <section>
      <h3>Hardware</h3>
      {m.total > 0 && (
        <Detail name={`Volume ${m.volume}`}>
          {capacity(m.free)} free of {capacity(m.total)}
          {m.reserve > 0 && ` · ${capacity(m.reserve)} reserved`}
        </Detail>
      )}
      {m.power !== absent && <Detail name="Power">{m.power}</Detail>}
      {m.total > 0 && <Traffic memory="machine" choices={[m]} />}
    </section>
  );
}

function Machine({ m }: { m: Device }) {
  const { setBadge } = useHub();
  const [choosing, setChoosing] = useState(false);
  const chooser = useId();
  const chosen = chosenBadge(m);
  const badge = useMutation({ mutationFn: (choice: BadgeChoice | null) => setBadge(m, choice) });
  return (
    <>
      <div className="tw:mb-2 tw:flex tw:items-center tw:gap-3">
        <Glyph choice={chosen ?? autoBadge(m.name)} />
        <div className="tw:min-w-0 tw:flex-1">
          <strong>{m.system}</strong>
          {m.cores > 0 && (
            <small className="tw:block">
              {m.chip} · {m.cores} cores · {capacity(m.memory)} RAM
            </small>
          )}
        </div>
        <button
          type="button"
          className="icon-btn"
          aria-label="Change icon and color"
          aria-expanded={choosing}
          aria-controls={chooser}
          onClick={() => setChoosing(!choosing)}
        >
          <Palette size={17} />
        </button>
      </div>
      {choosing && (
        <div id={chooser} className="tw:mb-4">
          <BadgeChooser auto={autoBadge(m.name)} value={chosen} onChange={badge.mutate} />
          {badge.isError && <p role="alert">{message(badge.error)}</p>}
        </div>
      )}
      <div className="machine-groups">
        <div>
          <Health m={m} />
          <Rig m={m} />
        </div>
        {m.host.info && (
          <div>
            <Forge m={m} />
            <Hardware m={m} />
          </div>
        )}
      </div>
    </>
  );
}

/** The machine the address names, over the view and any job it was opened from. */
export function MachineDialog({ id }: { id: string }) {
  const { devices, real, setMachineId } = useHub();
  const m = devices.find((d) => d.name === id);
  const close = () => setMachineId(null);
  if (!real) {
    return null;
  }
  return (
    <Modal title={id} close={close} wide={!!m?.host.info}>
      {m ? <Machine m={m} /> : <p>No machine with this ID reports to the hub. It may have been revoked.</p>}
    </Modal>
  );
}
