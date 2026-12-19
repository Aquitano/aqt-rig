import { useState, type ReactNode } from "react";
import { Check, ChevronRight, Minus } from "lucide-react";
import { age, agentsIn } from "../../../domain/fleet";
import type { Inspection } from "../../../domain/inventory";
import { useHub } from "../../hub";
import { Badge, Detail, Modal } from "../../ui";
import { alignments } from "../words";

const alignment = (aligned: boolean | null) => (aligned === null ? "unknown" : aligned ? "aligned" : "differs");

type Profile = Inspection["profiles"][number];

function Report({ row, close }: { row: Inspection; close: () => void }) {
  const { open } = useHub();
  const { machine, profiles } = row;
  return (
    <Modal title={machine.name + " · Agents"} close={close}>
      <Detail name="Profile">{machine.profile}</Detail>
      <Detail name="Applied revision">
        <code>{machine.revision}</code>
      </Detail>
      {machine.host.info?.configHead && (
        <Detail name="Config checkout">
          <code>{machine.host.info.configHead.slice(0, 10)}</code>
        </Detail>
      )}
      {!profiles.length && <p className="empty">Configure agent directories on the worker or send a rig report.</p>}
      {profiles.map((p) => (
        <div key={p.agent}>
          <h3>{p.agent}</h3>
          <Detail name="Instructions">{alignments[alignment(p.files)].label}</Detail>
          <Detail name="Skills">{alignments[alignment(p.skills)].label}</Detail>
          <p>{p.observations.join(" ")}</p>
        </div>
      ))}
      <div className="actions">
        <button
          type="button"
          className="action"
          onClick={() => {
            close();
            open(machine);
          }}
        >
          Machine details <ChevronRight size={14} />
        </button>
      </div>
    </Modal>
  );
}

type Mark = keyof typeof alignments;

const marks = {
  aligned: <Check className="green" size={18} />,
  differs: <b className="amber">!</b>,
  unknown: <span className="muted">?</span>,
  absent: <Minus size={16} />,
} satisfies Record<Mark, ReactNode>;

function markOf(profile?: Profile): Mark {
  if (!profile) {
    return "absent";
  }
  if (profile.files === false || profile.skills === false) {
    return "differs";
  }
  return profile.files && profile.skills ? "aligned" : "unknown";
}

function Alignment({ profile }: { profile?: Profile }) {
  const mark = markOf(profile);
  return (
    <>
      <span aria-hidden="true">{marks[mark]}</span>
      <span className="tw:sr-only">{alignments[mark].label}</span>
    </>
  );
}

function Legend() {
  return (
    <p className="agent-legend">
      {(Object.keys(marks) as Array<Mark>).map((mark) => (
        <span key={mark}>
          <span aria-hidden="true">{marks[mark]}</span>
          {alignments[mark].label}
        </span>
      ))}
    </p>
  );
}

export function Inventory({ rows, compared }: { rows: Array<Inspection>; compared: boolean }) {
  const { devices, now } = useHub();
  const [selected, select] = useState("");
  const names = [...new Set(rows.flatMap((r) => r.machine.agents.flatMap(agentsIn)))];
  const row = rows.find((r) => r.machine.name === selected);
  const elapsed = ({ machine: m, scanned }: Pick<Inspection, "machine" | "scanned">) => {
    const timestamp = scanned ? (m.host.observed ?? -Infinity) : (m.host.lastReport?.at ?? -Infinity);
    return (now - timestamp) / 1000;
  };
  return (
    <>
      <div className="section-title tw:mt-6.5 tw:mb-4">
        <h2>Agent inventory</h2>
        <small>{age(Math.min(...rows.map(elapsed)))}</small>
      </div>
      {!devices.length ? (
        <p className="empty">Connect a machine to see the instructions and skills it reports.</p>
      ) : (
        <div className="tw:overflow-x-auto">
          <table className="inventory">
            <thead>
              <tr>
                <th>Machine</th>
                <th>Status</th>
                {names.map((n) => (
                  <th key={n}>{n}</th>
                ))}
                <th>Observed</th>
                <th />
              </tr>
            </thead>
            <tbody>
              {rows.map(({ machine: m, profiles, tone, label, gap, scanned }) => (
                <tr key={m.name} className="row" onClick={() => select(m.name)}>
                  <td>
                    <button type="button" className="inline" aria-haspopup="dialog">
                      <Badge machine={m} small />
                      {m.name}
                    </button>
                  </td>
                  <td className={tone}>
                    {label}
                    {gap && <small className="tw:block tw:text-muted">{gap}</small>}
                  </td>
                  {names.map((n) => {
                    const profile = profiles.find((p) => agentsIn(p.agent).includes(n));
                    return (
                      <td key={n} data-label={n} className={profile ? "" : "tw:max-[760px]:hidden"}>
                        <Alignment profile={profile} />
                      </td>
                    );
                  })}
                  <td className="numeric" data-label="Observed">
                    {age(elapsed({ machine: m, scanned }))}
                  </td>
                  <td>
                    <ChevronRight size={15} />
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
          <Legend />
        </div>
      )}
      {row && <Report row={row} close={() => select("")} />}
      {!compared && (
        <p className="explain">
          Rig reports show linked and missing skills. Connect the config repository and report agent directories to
          compare content.
        </p>
      )}
    </>
  );
}
