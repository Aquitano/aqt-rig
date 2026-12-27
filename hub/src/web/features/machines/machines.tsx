import { Fragment } from "react";
import { Outlet } from "@tanstack/react-router";
import { ChevronDown } from "lucide-react";
import { Plus } from "../../ui/icons";
import { absent, capacity, diskUsed, offline, percent, rate, rigStatus, usage, type Device } from "../../../domain/fleet";
import { useHub, usePreference, type Page } from "../../hub";
import { Onboarding } from "../overview/overview";
import { Tabs } from "../../ui";
import { ago, MachineName, turnstashId, useChoice, Views } from "../shared";
import { named, syncStates } from "../words";
import { diskLow } from "./disk";

export { Disk } from "./disk";
export { Rig } from "./rig";

const sets = ["Telemetry", "Rig", "Disk", "Agents"] as const satisfies ReadonlyArray<Page>;

/** One row per machine, with the columns of the view the address names. */
export function Machines() {
  return (
    <>
      <Views label="Machine columns" views={sets} />
      <div className="machine-views">
        <Outlet />
      </div>
    </>
  );
}

const modes = ["Resources", "Transfers", "Thermals"] as const;
type Mode = (typeof modes)[number];
const columns = {
  Resources: ["CPU", "Memory", "GPU", "Disk"],
  Transfers: ["Disk read", "Disk write", "Received", "Sent"],
  Thermals: ["CPU", "GPU", "Fan", "Power"],
};

/** Power is a phrase such as "Battery · 83%", which has no order. */
const sortable = (column: string) => column !== "Power";

const temperature = (n: number | null) => (n === null ? absent : `${Math.round(n)} °C`);

type Reading = {
  text: string;
  /** What the text is a part of, left out where the column is narrow. */
  of?: string;
  /** What the column sorts by. A machine without the reading has null and sorts last. */
  by: number | null;
  /** The reading as a bar, with a line at the last hour's peak where the hub keeps one. */
  meter?: { value: number | null; peak?: number; /** Amber, because the reading needs the operator. */ low?: boolean; note: string };
};

function percentage(m: Device, of: "cpu" | "ram", now: number, size?: string): Reading {
  const value = m[of];
  const low = of === "ram" && m.memoryFull;
  const peak = Math.max(value ?? 0, ...usage(m.host, of, now).map((n) => n ?? 0));
  return {
    text: percent(value),
    of: value === null ? undefined : size,
    by: value,
    meter: value === null ? { value, note: "" } : { value, peak, low, note: `Peak ${percent(peak)}` },
  };
}

const plain = (by: number | null, text: string): Reading => ({ by, text });

function values(m: Device, mode: Mode, now: number): Array<Reading> {
  switch (mode) {
    case "Resources": {
      const used = m.total ? diskUsed(m) : null;
      return [
        percentage(m, "cpu", now),
        percentage(m, "ram", now, m.memory ? ` of ${capacity(m.memory)}` : undefined),
        { ...plain(m.gpu, percent(m.gpu)), meter: { value: m.gpu, note: "" } },
        {
          by: used,
          text: m.total ? `${capacity(m.free)} free` : absent,
          meter: { value: used, low: diskLow(m), note: used === null ? "" : percent(used) },
        },
      ];
    }
    case "Transfers":
      return [m.read, m.write, m.received, m.sent].map((n) => plain(n, rate(n)));
    case "Thermals":
      return [
        plain(m.cpuTemp, temperature(m.cpuTemp)),
        plain(m.gpuTemp, temperature(m.gpuTemp)),
        plain(m.fan, percent(m.fan)),
        plain(null, m.power),
      ];
  }
}

function Meter({ value, peak, low, note, text, of }: NonNullable<Reading["meter"]> & Pick<Reading, "text" | "of">) {
  return (
    <span className={low ? "gauge amber" : "gauge"}>
      <span>
        {text}
        {of && <span className="gauge-of">{of}</span>}
      </span>
      <small>{note}</small>
      {value !== null && (
        <span className="gauge-bar" aria-hidden="true">
          <i style={{ width: `${value}%` }} />
          {peak !== undefined && <b style={{ left: `${peak}%` }} />}
        </span>
      )}
    </span>
  );
}

function syncWord(m: Device) {
  const rig = rigStatus(m.host);
  return rig ? named(syncStates, rig.sync) : { label: "", tone: "muted" as const };
}

export function Telemetry() {
  const [mode, setMode] = useChoice("machines:mode", modes);
  const [sort, setSort] = usePreference(`machines:sort:${mode}`, "");
  const { devices, now, open, sources } = useHub();
  const showArchive = devices.some((d) => d.host.info?.turnstashId);
  const archive = new Map(sources.turnstash?.data?.byMachine.map((m) => [m.id, m]));
  function lastSeen(machine: Device) {
    const id = turnstashId(machine);
    if (!id) {
      return "Not linked";
    }
    const record = archive.get(id);
    if (!record) {
      return absent;
    }
    return record.lastSeenAt ? ago(now, Date.parse(record.lastSeenAt)) : "Never";
  }
  if (!devices.length) {
    return <Onboarding />;
  }
  const ascending = sort.startsWith("-");
  const column = columns[mode].indexOf(sort.replace("-", ""));
  const rows = devices.map((machine) => ({ machine, readings: values(machine, mode, now) }));
  if (column >= 0) {
    rows.sort(({ readings: a }, { readings: b }) => {
      const [x, y] = [a[column].by, b[column].by];
      return x === null || y === null ? Number(x === null) - Number(y === null) : ascending ? x - y : y - x;
    });
  }
  return (
    <section className="machines">
      <div className="section-title">
        <small>Newest reading {ago(now, Math.max(...devices.map((m) => m.host.seen ?? -Infinity)))}</small>
        <Tabs label="Telemetry" choices={modes} value={mode} onChange={setMode} />
        {/* A phone shows no column heads to sort by. */}
        <select className="tw:md:hidden" aria-label="Sort by" value={sort} onChange={(event) => setSort(event.target.value)}>
          <option value="">By name</option>
          {columns[mode].filter(sortable).map((c) => (
            <Fragment key={c}>
              <option value={c}>{c}, highest first</option>
              <option value={`-${c}`}>{c}, lowest first</option>
            </Fragment>
          ))}
        </select>
      </div>
      {/* Mobile grid rows can lose their native table roles in the accessibility tree. */}
      <table role="table" aria-label={`${mode} by machine`} data-mode={mode}>
        <thead role="rowgroup">
          <tr role="row">
            <th role="columnheader" aria-label="Machine" aria-sort={column < 0 ? "ascending" : undefined}>
              <button type="button" onClick={() => setSort("")}>
                Machine
              </button>
            </th>
            {columns[mode].map((c, i) => (
              <th
                role="columnheader"
                key={c}
                aria-label={c}
                aria-sort={i === column ? (ascending ? "ascending" : "descending") : undefined}
              >
                {sortable(c) ? (
                  <button type="button" onClick={() => setSort(i === column && !ascending ? `-${c}` : c)}>
                    {c}
                    <ChevronDown size={14} className={i !== column ? "tw:opacity-40" : ascending ? "tw:rotate-180" : ""} />
                  </button>
                ) : (
                  c
                )}
              </th>
            ))}
            <th role="columnheader">Rig sync</th>
            {showArchive && <th role="columnheader">Turnstash</th>}
          </tr>
        </thead>
        <tbody role="rowgroup">
          {rows.map(({ machine: m, readings }) => (
            <tr role="row" key={m.name} className="row" onClick={() => open(m)}>
              <td role="cell">
                <MachineName machine={m} />
              </td>
              {readings.map(({ text, of, meter }, i) => (
                <td
                  role="cell"
                  key={columns[mode][i]}
                  data-label={columns[mode][i]}
                  className={`reading ${meter ? "" : "numeric"} ${text === absent || offline(m) ? "muted" : ""} ${columns[mode][i] === "GPU" && meter?.value === null ? "tw:max-md:sr-only" : ""}`}
                >
                  {meter ? <Meter text={text} of={of} {...meter} /> : text}
                </td>
              ))}
              <td
                role="cell"
                data-label="Rig sync"
                className={`numeric ${syncWord(m).tone}`}
              >
                {syncWord(m).tone && syncWord(m).label && <span className="tw:block">{syncWord(m).label}</span>}
                {(m.syncAt !== null || !syncWord(m).label) && ago(now, m.syncAt)}
              </td>
              {showArchive && <td role="cell" data-label="Turnstash" className="numeric muted">{lastSeen(m)}</td>}
            </tr>
          ))}
        </tbody>
      </table>
      <div className="section-title tw:mt-[22px] tw:max-[760px]:mt-3">
        <small>
          {mode === "Resources" && "The line on a bar is the peak of the last hour. "}A dash means the machine did not
          report this reading.
        </small>
        <button type="button" className="blue inline tw:text-(length:--fs) tw:whitespace-nowrap" onClick={() => open("Connect")}>
          <Plus size={16} />
          Connect machine
        </button>
      </div>
    </section>
  );
}
