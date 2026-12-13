import { useCallback, useEffect, useState } from "react";
import { ChevronLeft, ChevronRight, Plus } from "lucide-react";
import { age, capacity, io, offline, percent, rate, type Device } from "../../../domain/fleet";
import { live, useHub } from "../../hub";
import { Onboarding } from "../overview/overview";
import { Badge, Tabs } from "../../ui";
import { ago, turnstashId, useChoice } from "../shared";

export { Activity } from "./activity";
export { Maintenance } from "./maintenance";
export { Storage } from "./storage";

const modes = ["Resources", "Transfers", "Thermals"] as const;
type Mode = (typeof modes)[number];
const steps = [
  ["Show earlier readings", ChevronLeft, -1],
  ["Show more readings", ChevronRight, 1],
] as const;
const columns = {
  Resources: ["CPU", "Memory", "GPU", "Disk free"],
  Transfers: ["Disk read", "Disk write", "Received", "Sent"],
  Thermals: ["CPU", "GPU", "Fan", "Power"],
};

const temperature = (n: number | null) => (n === null ? "N/A" : `${Math.round(n)} °C`);

function values(m: Device, mode: Mode, revision: number, now: number) {
  switch (mode) {
    case "Resources":
      return [
        percent(m.cpu),
        m.memory ? `${percent(m.ram)} of ${capacity(m.memory)}` : "N/A",
        percent(m.gpu),
        m.total ? capacity(m.free) : "N/A",
      ];
    case "Transfers": {
      const current = m.host?.info?.sample;
      const disk = current ? [current.read, current.write] : io(m, revision, now).at(-1)!;
      return [...disk.map(rate), rate(m.received), rate(m.sent)];
    }
    case "Thermals":
      return [
        temperature(m.cpuTemp),
        temperature(m.gpuTemp),
        m.host ? percent(m.fan) : m.fan ? `${m.fan} rpm` : "N/A",
        m.power,
      ];
  }
}

export function Machines() {
  const [mode, setMode] = useChoice("machines:mode", modes);
  const { devices, revision, now, open, sources } = useHub();
  const showArchive = !live || devices.some((d) => d.host?.info?.turnstashId);
  const archive = new Map(sources.turnstash?.data?.byMachine.map((m) => [m.id, m]));
  function lastSeen(machine: Device) {
    const id = turnstashId(machine);
    if (!id) {
      return "Not linked";
    }
    const record = archive.get(id);
    if (!record) {
      return "N/A";
    }
    return record.lastSeenAt ? ago(now, Date.parse(record.lastSeenAt)) : "Never";
  }
  const [scroller, setScroller] = useState<HTMLDivElement | null>(null);
  const [hidden, setHidden] = useState({ before: false, after: false });
  const measure = useCallback(() => {
    if (!scroller) {
      return;
    }
    const before = scroller.scrollLeft >= 1;
    const after = scroller.scrollLeft + scroller.clientWidth < scroller.scrollWidth - 1;
    setHidden((was) => (was.before === before && was.after === after ? was : { before, after }));
  }, [scroller]);
  useEffect(() => {
    if (!scroller) {
      return;
    }
    const observer = new ResizeObserver(measure);
    observer.observe(scroller);
    return () => observer.disconnect();
  }, [scroller, measure]);
  const scrolls = hidden.before || hidden.after;
  if (!devices.length) {
    return <Onboarding />;
  }
  return (
    <section className="machines">
      <div className="section-title">
        <h2 className="inline">
          Fleet telemetry <small>{age(Math.min(...devices.map((m) => m.age)))}</small>
        </h2>
        {scrolls && (
          <span className="tw:-my-1 tw:ml-auto tw:flex">
            {steps.map(([label, Icon, direction]) => {
              const ended = direction < 0 ? !hidden.before : !hidden.after;
              return (
                // aria-disabled keeps the focus on a step that has reached its end.
                <button
                  type="button"
                  key={label}
                  className="icon-btn tw:aria-disabled:opacity-40"
                  aria-label={label}
                  title={label}
                  aria-disabled={ended}
                  onClick={() => scroller?.scrollBy({ left: direction * scroller.clientWidth * 0.5 })}
                >
                  <Icon size={17} />
                </button>
              );
            })}
          </span>
        )}
        <Tabs label="Telemetry" choices={modes} value={mode} onChange={setMode} />
      </div>
      <div className="scroll-frame" data-more={hidden.after || undefined}>
        <div
          className="grid-scroll tw:scroll-smooth"
          ref={setScroller}
          onScroll={measure}
          role="region"
          aria-label={`${mode} by machine`}
          tabIndex={scrolls ? 0 : undefined}
        >
          <table>
            <thead>
              <tr>
                <th>Machine</th>
                {columns[mode].map((c) => (
                  <th key={c}>{c}</th>
                ))}
                <th>Rig sync</th>
                {showArchive && <th>Turnstash</th>}
              </tr>
            </thead>
            <tbody>
              {devices.map((m) => (
                <tr key={m.name} className="row" onClick={() => open(m)}>
                  <td>
                    <button type="button" className="inline">
                      <Badge machine={m} />
                      <span>
                        <span className="tw:line-clamp-2" title={m.name}>
                          {m.name}
                        </span>
                        <small>
                          <i className={offline(m) ? "dot amber" : "dot green"} /> {age(m.age)}
                        </small>
                      </span>
                    </button>
                  </td>
                  {values(m, mode, revision, now).map((value, i) => (
                    <td className={value === "N/A" || offline(m) ? "numeric muted" : "numeric"} key={i}>
                      {value}
                    </td>
                  ))}
                  <td className={m.sync === "ok" ? "numeric" : "numeric amber"}>{age(m.syncMinutes * 60)}</td>
                  {showArchive && <td className="numeric">{lastSeen(m)}</td>}
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      </div>
      <div className="section-title tw:mt-[22px] tw:max-[760px]:mt-3">
        <small>
          Open a machine for reports, disk traffic and Forge settings. N/A means the machine did not report this
          reading.
        </small>
        {live && (
          <button type="button" className="blue inline tw:text-sm tw:whitespace-nowrap" onClick={() => open("Connect")}>
            <Plus size={16} />
            Connect machine
          </button>
        )}
      </div>
    </section>
  );
}
