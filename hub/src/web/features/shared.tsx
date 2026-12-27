import { Link } from "@tanstack/react-router";
import { age, offline, reportsOnly, type Device, type ReportState } from "../../domain/fleet";
import type { Worker } from "../../domain/work";
import { paths, useHub, usePreference, type Page } from "../hub";
import { Badge } from "../ui";
import { Search as Glass } from "../ui/icons";
import { reportStates, severities, type Word } from "./words";

/** A tab choice this browser tab remembers. The first choice is the one a new tab starts with. */
export function useChoice<const T extends string>(key: string, choices: readonly [T, ...Array<T>]) {
  return usePreference<T>(key, choices[0], (value): value is T => choices.some((choice) => choice === value));
}

export const ago = (now: number, at: number | null) => age(at === null ? Infinity : (now - at) / 1000);

/** Where a machine's rig reports stand, with how long ago the hub last heard of one. */
export function reportLine(report: ReportState, now: number) {
  const { label } = reportStates[report.kind];
  switch (report.kind) {
    case "none":
      return label;
    case "rejected":
      return `${label} ${ago(now, report.rejection.at)}`;
    case "stale":
      return `${label} · accepted ${ago(now, report.accepted)}`;
    case "failed":
    case "accepted":
      return `${label} ${ago(now, report.accepted)}`;
  }
}

export function GuideLink({ href }: { href: string }) {
  return (
    <p>
      <a className="tw:text-blue tw:underline" href={href} target="_blank" rel="noreferrer">
        Rig 0.6.0 upgrade steps
      </a>
    </p>
  );
}

/** One state word per machine: whether its worker answers, then how bad its worst finding is. */
export function standing(m: Device): Word {
  const quiet = reportsOnly(m.host);
  if (offline(m) && !quiet) {
    return { label: "Offline", tone: "amber" };
  }
  const [worst] = m.host.findings;
  if (worst) {
    return severities[worst.severity];
  }
  if (m.memoryFull) {
    return severities.attention;
  }
  return quiet ? { label: "Reports only", tone: "muted" } : { label: "Online", tone: "green" };
}

/** A worker the hub would hand a new job to right now. */
export const accepting = (w: Worker) =>
  w.state !== "Offline" && w.free > 0 && !w.machine.reserved && w.machine.free >= w.machine.reserve;

/** The ID Turnstash knows a machine by. */
export const turnstashId = (machine: Device) => machine.host.info?.turnstashId;

/** The first cell of a machine's row in every Machines view: its badge, its name and when its worker last answered. */
export function MachineName({ machine }: { machine: Device }) {
  const { now } = useHub();
  const { label, tone } = standing(machine);
  const quiet = reportsOnly(machine.host);
  return (
    <button type="button" className="inline">
      <Badge machine={machine} />
      <span className="tw:min-w-0 tw:wrap-anywhere">
        <span className="tw:line-clamp-3" title={machine.name}>
          {machine.name}
        </span>
        <small>
          <i className={`dot ${tone}`} />{" "}
          {label !== "Online" && <span className={tone}>{label}</span>}
          {!quiet && (
            <span className={label === "Online" || label === "Offline" ? "" : "since"}>
              {label !== "Online" && " · "}
              {ago(now, machine.host.seen)}
            </span>
          )}
        </small>
      </span>
    </button>
  );
}

export function Search({
  label,
  placeholder = label,
  value,
  onChange,
}: {
  label: string;
  placeholder?: string;
  value: string;
  onChange: (value: string) => void;
}) {
  return (
    <label className="search">
      <Glass size={15} />
      <input
        type="search"
        aria-label={label}
        placeholder={placeholder}
        value={value}
        onChange={(event) => onChange(event.target.value)}
      />
    </label>
  );
}

/** The views of one page, as links under its title on a screen too narrow for the sidebar. */
export function Views({ label, views }: { label: string; views: ReadonlyArray<Page> }) {
  return (
    <nav aria-label={label} className="views tw:xl:hidden">
      {views.map((view) => (
        <Link key={view} to={paths[view]} activeOptions={{ exact: true, includeSearch: false }}>
          {view}
        </Link>
      ))}
    </nav>
  );
}
