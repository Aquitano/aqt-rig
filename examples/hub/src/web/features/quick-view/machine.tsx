import { useId, useState } from "react";
import { Palette } from "lucide-react";
import type { BadgeChoice } from "../../../contract";
import { age, capacity, chosenBadge, defaultBadge, osName, status, type Device } from "../../../domain/fleet";
import { message, useHub } from "../../hub";
import { Traffic } from "../../ui/chart";
import { BadgeChooser, Detail, Glyph } from "../../ui";

export function Machine({ m }: { m: Device }) {
  const { findings, workload, reserve, setBadge } = useHub();
  const [error, setError] = useState("");
  const [choosing, setChoosing] = useState(false);
  const [badgeError, setBadgeError] = useState("");
  const chooser = useId();
  const chosen = chosenBadge(m);
  const choose = (choice: BadgeChoice | null) => {
    setBadgeError("");
    void setBadge(m, choice).catch((e) => setBadgeError(message(e)));
  };
  const worker = workload.workers.find((w) => w.machine.name === m.name);
  const s = status(m.host);
  const manual = m.host?.reserved ?? m.reserved;
  return (
    <>
      <div className="tw:mb-4 tw:flex tw:items-center tw:gap-3">
        <Glyph choice={chosen ?? defaultBadge(m)} />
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
          <BadgeChooser auto={defaultBadge(m)} value={chosen} onChange={choose} />
          {badgeError && <p role="alert">{badgeError}</p>}
        </div>
      )}
      {findings
        .filter((f) => f.id === m.name)
        .map((f, i) => (
          <div key={i}>
            <h3 className="amber">{f.issue}</h3>
            <p>{f.cause}</p>
            {f.check && <pre>{f.check}</pre>}
          </div>
        ))}
      <Detail name="Profile">
        {m.profile} · {osName[m.os]} {m.arch}
      </Detail>
      <Detail name="Rig version">
        {m.version}
        {s?.machine.aqt_rig_pin && ` · ${s.machine.aqt_rig_pin_verdict} ${s.machine.aqt_rig_pin}`}
      </Detail>
      {s && (
        <Detail name="Config">
          {s.repo.branch || "Detached"} · {s.repo.unpushed} ahead · {s.repo.behind} behind
        </Detail>
      )}
      <Detail name="Last sync">
        {m.sync} · {age(m.syncMinutes * 60)}
      </Detail>
      <Detail name="Apply">
        {s && `${s.apply.state} · `}
        {m.revision}
      </Detail>
      {m.host?.info?.configHead && (
        <Detail name="Config checkout">
          <code>{m.host.info.configHead.slice(0, 10)}</code>
        </Detail>
      )}
      <Detail name="Timer">{m.timer}</Detail>
      <Detail name="Last upgrade">{m.upgrade}</Detail>
      {m.total > 0 && (
        <Detail name={m.volume}>
          {capacity(m.free)} free of {capacity(m.total)}
        </Detail>
      )}
      {worker && (
        <>
          <Detail name="Forge">
            {worker.state} · {worker.assigned.length} / {m.slots} slots
          </Detail>
          {m.host?.info?.offers.map((o) => (
            <Detail key={o.project + "/" + o.task} name={o.project}>
              {o.task} · {o.head.slice(0, 8)} · {o.timeout}s limit
            </Detail>
          ))}
          <div className="actions">
            <button
              type="button"
              className="action"
              onClick={() => {
                setError("");
                void reserve(m).catch((e) => setError(message(e)));
              }}
            >
              {manual ? "Release worker" : "Reserve worker"}
            </button>
          </div>
          {error && <p role="alert">{error}</p>}
          <p>
            {manual
              ? "New jobs wait until you release this worker."
              : "Reserving a worker lets its current jobs finish."}
          </p>
        </>
      )}
      {s && (
        <>
          {s.files.differ?.map((f) => (
            <Detail key={f.path} name={f.path}>
              {f.difference}
            </Detail>
          ))}
          {s.waiting.files?.map((f) => (
            <Detail key={f.path} name={f.path}>
              {f.why}
            </Detail>
          ))}
          {s.extensions.failed?.map((f) => (
            <Detail key={f.name} name={f.name}>
              {f.error}
            </Detail>
          ))}
          {s.upgrade.managers?.map((g) => (
            <Detail key={g.manager} name={g.manager}>
              {g.message || g.outcome}
            </Detail>
          ))}
        </>
      )}
      {m.total > 0 && <Traffic memory="machine" choices={[m]} />}
      {m.host?.report && (
        <>
          <details>
            <summary>Rig history ({m.host.history.length})</summary>
            {m.host.history.map((entry, i) => (
              <Detail key={i} name={new Date(entry.at).toLocaleString()}>
                {entry.event} · {entry.source} · {entry.verdict}
                <br />
                {entry.summary}
              </Detail>
            ))}
          </details>
          <details>
            <summary>Latest rig report</summary>
            <pre>{JSON.stringify(m.host.report, null, 2)}</pre>
          </details>
        </>
      )}
    </>
  );
}
