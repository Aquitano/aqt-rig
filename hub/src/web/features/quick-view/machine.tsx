import { useId, useState } from "react";
import { useMutation, useQuery } from "@tanstack/react-query";
import { Palette } from "lucide-react";
import type { BadgeChoice, Host } from "../../../contract";
import {
  age,
  capacity,
  chosenBadge,
  offline,
  osName,
  reported,
  reportState,
  rigStatus,
  type Device,
} from "../../../domain/fleet";
import { autoBadge } from "../../../domain/identity";
import { groupBy } from "../../../domain/work";
import { message, requests, useHub } from "../../hub";
import { presentation } from "../findings";
import { ago, GuideLink, reportLine } from "../shared";
import { stamp } from "../time";
import { reportEvents, reportSources, reportStates, verdicts, workerWord } from "../words";
import { Traffic } from "../../ui/chart";
import { BadgeChooser, Code, Detail, Glyph } from "../../ui";

/** The heartbeat and the rig reports arrive separately, so a worker can be online while its reports are refused. */
function Delivery({ host, offline, now }: { host: Host; offline: boolean; now: number }) {
  const since = (at: number) => ago(now, at);
  const report = reportState(host, now);
  return (
    <>
      <Detail name="Worker">
        {!host.seen ? (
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

/** A worker gets jobs only for the projects the operator approved for it, whatever else it offers. */
function Projects({ host }: { host: Host }) {
  const { refresh } = useHub();
  const change = useMutation({
    mutationFn: (input: { project: string; approved: boolean }) => requests.approve({ id: host.id, ...input }),
    onSuccess: refresh,
  });
  const rows = [
    ...Array.from(groupBy(host.awaiting ?? [], (o) => o.project), ([project, offers]) => ({
      project,
      approved: false,
      note: `Waiting for approval · ${offers.map((o) => o.task).join(", ")}`,
    })),
    ...(host.approved ?? []).map((project) => ({ project, approved: true, note: "Approved" })),
  ];
  return (
    <>
      {rows.map(({ project, approved, note }) => (
        <div key={project} className="detail">
          <span>{project}</span>
          <span className="inline">
            <span className={approved ? "" : "amber"}>{note}</span>{" "}
            <button
              type="button"
              disabled={change.isPending}
              onClick={() => change.mutate({ project, approved: !approved })}
            >
              {approved ? "Withdraw" : "Approve"}
            </button>
          </span>
        </div>
      ))}
      {change.isError && <p role="alert">{message(change.error)}</p>}
    </>
  );
}

export function Machine({ m }: { m: Device }) {
  const { workload, reserve, setBadge, now } = useHub();
  const [choosing, setChoosing] = useState(false);
  const chooser = useId();
  const chosen = chosenBadge(m);
  const badge = useMutation({ mutationFn: (choice: BadgeChoice | null) => setBadge(m, choice) });
  const reserving = useMutation({ mutationFn: () => reserve(m) });
  const worker = workload.workers.find((w) => w.machine.name === m.name);
  // The whole report is fetched when the machine opens, and again only after a new one arrived.
  const detail = useQuery({
    queryKey: ["host", m.name, m.host.lastReport?.at ?? null],
    queryFn: ({ signal }) => requests.host(m.name, signal),
    placeholderData: (previous) => (previous?.id === m.name ? previous : undefined),
  });
  const report = detail.data?.report ?? null;
  const s = report && "health" in report ? report : null;
  const rig = rigStatus(m.host);
  const full = reported(m);
  const manual = m.host.reserved;
  const notes = s
    ? [
        ...(s.files.differ?.map((f) => [f.path, f.difference]) ?? []),
        ...(s.waiting.files?.map((f) => [f.path, f.why]) ?? []),
        ...(s.extensions.failed?.map((f) => [f.name, f.error]) ?? []),
        ...(s.upgrade.managers?.map((g) => [g.manager, g.message || g.outcome]) ?? []),
      ]
    : [];
  return (
    <>
      <div className="tw:mb-4 tw:flex tw:items-center tw:gap-3">
        <Glyph choice={chosen ?? autoBadge(m.name)} />
        <div className="tw:min-w-0 tw:flex-1">
          <strong>{m.system}</strong>
          <br />
          <small>
            {m.chip}
            {m.cores > 0 && ` · ${m.cores} cores · ${capacity(m.memory)} RAM`}
          </small>
        </div>
        <button
          type="button"
          className="icon-btn"
          aria-label="Change icon and color"
          title="Change icon and color"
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
      {m.host.findings.map((f, i) => (
        <div key={i}>
          <h3 className="amber">{presentation(f).label}</h3>
          <p>
            {f.message}
            {f.since !== undefined && <small> · {ago(now, f.since)}</small>}
          </p>
          {f.guide && <GuideLink href={f.guide} />}
          {f.check && <Code>{f.check}</Code>}
        </div>
      ))}
      <Delivery host={m.host} offline={offline(m)} now={now} />
      {full && (
        <Detail name="Profile">
          {m.profile} · {osName[m.os]} {m.arch}
        </Detail>
      )}
      {m.host.rig && (
        <Detail name="Rig version">
          {m.version}
          {s?.machine.aqt_rig_pin && ` · ${s.machine.aqt_rig_pin_verdict} ${s.machine.aqt_rig_pin}`}
        </Detail>
      )}
      {s && (
        <Detail name="Config">
          {s.repo.branch || "Detached"} · {s.repo.unpushed} ahead · {s.repo.behind} behind
        </Detail>
      )}
      {full && (
        <>
          <Detail name="Last sync">
            {m.sync} · {age(m.syncMinutes * 60)}
          </Detail>
          <Detail name="Apply">
            {rig && `${rig.apply} · `}
            {m.revision}
          </Detail>
        </>
      )}
      {m.host.info?.configHead && (
        <Detail name="Config checkout">
          <code>{m.host.info.configHead.slice(0, 10)}</code>
        </Detail>
      )}
      {full && (
        <>
          <Detail name="Timer">{m.timer}</Detail>
          <Detail name="Last upgrade">{m.upgrade}</Detail>
        </>
      )}
      {m.total > 0 && (
        <Detail name={m.volume}>
          {capacity(m.free)} free of {capacity(m.total)}
        </Detail>
      )}
      {worker && (
        <>
          <Detail name="Forge">
            {workerWord(worker).label} · {worker.assigned.length} / {m.slots} slots
          </Detail>
          {m.host.info?.offers.map((o) => (
            <Detail key={o.project + "/" + o.task} name={o.project}>
              {o.task} · {o.head.slice(0, 8)} · {o.timeout}s limit
            </Detail>
          ))}
          <div className="actions">
            <button type="button" className="action" onClick={() => reserving.mutate()}>
              {manual ? "Release worker" : "Reserve worker"}
            </button>
          </div>
          {reserving.isError && <p role="alert">{message(reserving.error)}</p>}
          <p>
            {manual
              ? "New jobs wait until you release this worker."
              : "Reserving a worker lets its current jobs finish."}
          </p>
        </>
      )}
      <Projects host={m.host} />
      {notes.map(([name, note], i) => (
        <Detail key={i} name={name}>
          {note}
        </Detail>
      ))}
      {m.total > 0 && <Traffic memory="machine" choices={[m]} />}
      {detail.isError && <p role="alert">{message(detail.error)}</p>}
      {detail.data && report && (
        <>
          <details>
            <summary>Rig history ({detail.data.history.length})</summary>
            {detail.data.history.map((entry, i) => (
              <Detail key={i} name={stamp(entry.at)}>
                {reportEvents[entry.event].label} · {reportSources[entry.source].label} · {verdicts[entry.verdict].label}
                <br />
                {entry.summary}
              </Detail>
            ))}
          </details>
          <details>
            <summary>{m.host.reportRejection ? "Last accepted rig report" : "Latest rig report"}</summary>
            <pre>{JSON.stringify(report, null, 2)}</pre>
          </details>
        </>
      )}
    </>
  );
}
