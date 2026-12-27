import { useState, type ReactNode } from "react";
import { Check, ChevronRight, Minus } from "lucide-react";
import { age, agentsIn } from "../../../domain/fleet";
import type { Inspection } from "../../../domain/inventory";
import { useHub } from "../../hub";
import { Detail, Sheet } from "../../ui";
import { Records } from "../records";
import { MachineName, useMachines } from "../shared";
import { alignments } from "../words";

const alignment = (aligned: boolean | null) => (aligned === null ? "unknown" : aligned ? "aligned" : "differs");

type Profile = Inspection["profiles"][number];

function Report({ row, close }: { row: Inspection; close: () => void }) {
  const { open } = useHub();
  const { machine, profiles } = row;
  return (
    <Sheet title={machine.name + " · Agents"} close={close}>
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
          {p.skipped.length > 0 && (
            <small className="tw:block">Skipped, because a command is missing: {p.skipped.join(", ")}</small>
          )}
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
    </Sheet>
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
      <span aria-hidden="true" className="agent-mark">{marks[mark]}</span>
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

const profileOf = (r: Inspection, name: string) => r.profiles.find((p) => agentsIn(p.agent).includes(name));

export function Inventory({ rows, compared }: { rows: Array<Inspection>; compared: boolean }) {
  const { now } = useHub();
  const listed = useMachines();
  const [selected, select] = useState("");
  const names = [...new Set(rows.flatMap((r) => r.machine.agents.flatMap(agentsIn)))];
  const row = rows.find((r) => r.machine.name === selected);
  const profiles = rows.flatMap((r) => r.profiles);
  const aligned = (key: "files" | "skills") => `${profiles.filter((p) => p[key]).length} / ${profiles.length}`;
  const elapsed = ({ machine: m, scanned }: Inspection) => {
    const timestamp = scanned ? (m.host.observed ?? -Infinity) : (m.host.lastReport?.at ?? -Infinity);
    return (now - timestamp) / 1000;
  };
  return (
    <section>
      <div className="section-title">
        <h2 className="inline">
          Agent inventory <small>{age(Math.min(...rows.map(elapsed)))}</small>
        </h2>
        {profiles.length > 0 && (
          <small>
            {compared
              ? `Instructions aligned ${aligned("files")} · Skills aligned ${aligned("skills")}`
              : "Not compared with a config repository"}
          </small>
        )}
      </div>
      <Records
        memory="agents"
        tools={listed.toggle}
        rows={rows.filter((r) => listed.devices.includes(r.machine))}
        id={(r) => r.machine.name}
        open={(r) => select(r.machine.name)}
        columns={[
          { label: "Machine", by: (r) => r.machine.name, cell: (r) => <MachineName machine={r.machine} /> },
          {
            label: "Status",
            by: (r) => r.label,
            className: (r) => r.tone,
            cell: (r) => (
              <>
                {r.label}
                {r.gap && <small className="tw:block tw:text-muted">{r.gap}</small>}
              </>
            ),
          },
          ...names.map((name) => ({
            label: name,
            by: (r: Inspection) => {
              const profile = profileOf(r, name);
              return profile ? ["aligned", "unknown", "differs"].indexOf(markOf(profile)) : null;
            },
            className: (r: Inspection) => (profileOf(r, name) ? "" : "tw:max-md:hidden"),
            cell: (r: Inspection) => <Alignment profile={profileOf(r, name)} />,
          })),
          { label: "Observed", className: "aside", by: (r) => (Number.isFinite(elapsed(r)) ? -elapsed(r) : null), cell: (r) => age(elapsed(r)) },
        ]}
      />
      {listed.none}
      <Legend />
      {row && <Report row={row} close={() => select("")} />}
      {!compared && (
        <p className="explain">
          Rig reports show linked and missing skills. Connect the config repository and report agent directories to
          compare content.
        </p>
      )}
    </section>
  );
}
