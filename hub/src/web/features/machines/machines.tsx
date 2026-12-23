import { Outlet } from "@tanstack/react-router";
import { Plus } from "../../ui/icons";
import { absent, capacity, io, offline, percent, rate, rigStatus, type Device } from "../../../domain/fleet";
import { useHub, type Page } from "../../hub";
import { Onboarding } from "../overview/overview";
import { Tabs } from "../../ui";
import { ago, MachineName, turnstashId, useChoice, Views } from "../shared";
import { named, syncStates } from "../words";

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
  Resources: ["CPU", "Memory", "GPU", "Disk free"],
  Transfers: ["Disk read", "Disk write", "Received", "Sent"],
  Thermals: ["CPU", "GPU", "Fan", "Power"],
};

const temperature = (n: number | null) => (n === null ? absent : `${Math.round(n)} °C`);

function values(m: Device, mode: Mode, now: number) {
  switch (mode) {
    case "Resources":
      return [
        percent(m.cpu),
        m.memory ? `${percent(m.ram)} of ${capacity(m.memory)}` : absent,
        percent(m.gpu),
        m.total ? `${capacity(m.free)} · ${percent(Math.floor((100 * m.free) / m.total))}` : absent,
      ];
    case "Transfers": {
      const current = m.host.info?.sample;
      const disk = current ? [current.read, current.write] : io(m, now).at(-1)!;
      return [...disk.map(rate), rate(m.received), rate(m.sent)];
    }
    case "Thermals":
      return [
        temperature(m.cpuTemp),
        temperature(m.gpuTemp),
        percent(m.fan),
        m.power,
      ];
  }
}

function syncTone(m: Device) {
  const rig = rigStatus(m.host);
  return rig ? named(syncStates, rig.sync).tone : "muted";
}

export function Telemetry() {
  const [mode, setMode] = useChoice("machines:mode", modes);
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
  return (
    <section className="machines">
      <div className="section-title">
        <h2 className="inline">
          Fleet telemetry <small>{ago(now, Math.max(...devices.map((m) => m.host.seen ?? -Infinity)))}</small>
        </h2>
        <Tabs label="Telemetry" choices={modes} value={mode} onChange={setMode} />
      </div>
      {/* Mobile grid rows can lose their native table roles in the accessibility tree. */}
      <table role="table" aria-label={`${mode} by machine`} data-mode={mode}>
        <thead role="rowgroup">
          <tr role="row">
            <th role="columnheader">Machine</th>
            {columns[mode].map((c) => (
              <th role="columnheader" key={c}>{c}</th>
            ))}
            <th role="columnheader">Rig sync</th>
            {showArchive && <th role="columnheader">Turnstash</th>}
          </tr>
        </thead>
        <tbody role="rowgroup">
          {devices.map((m) => (
            <tr role="row" key={m.name} className="row" onClick={() => open(m)}>
              <td role="cell">
                <MachineName machine={m} />
              </td>
              {values(m, mode, now).map((value, i) => (
                <td
                  role="cell"
                  key={columns[mode][i]}
                  data-label={columns[mode][i]}
                  className={value === absent || offline(m) ? "reading numeric muted" : "reading numeric"}
                >
                  {value}
                </td>
              ))}
              <td
                role="cell"
                data-label="Rig sync"
                className={`numeric ${syncTone(m)}`}
              >
                {ago(now, m.syncAt)}
              </td>
              {showArchive && <td role="cell" data-label="Turnstash" className="numeric muted">{lastSeen(m)}</td>}
            </tr>
          ))}
        </tbody>
      </table>
      <div className="section-title tw:mt-[22px] tw:max-[760px]:mt-3">
        <small>
          Open a machine for reports, disk traffic and Forge settings. A dash means the machine did not report this
          reading.
        </small>
        <button type="button" className="blue inline tw:text-sm tw:whitespace-nowrap" onClick={() => open("Connect")}>
          <Plus size={16} />
          Connect machine
        </button>
      </div>
    </section>
  );
}
