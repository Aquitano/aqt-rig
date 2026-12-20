import { Search as Glass } from "lucide-react";
import { age, type Device, type ReportState } from "../../domain/fleet";
import type { Worker } from "../../domain/work";
import { usePreference } from "../hub";
import { Badge } from "../ui";
import { reportStates } from "./words";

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

/** A worker the hub would hand a new job to right now. */
export const accepting = (w: Worker) =>
  w.state !== "Offline" && w.free > 0 && !w.machine.reserved && w.machine.free >= w.machine.reserve;

/** The ID Turnstash knows a machine by. */
export const turnstashId = (machine: Device) => machine.host.info?.turnstashId;

export function MachineName({ machine }: { machine: Device }) {
  return (
    <button type="button" className="inline">
      <Badge small machine={machine} />
      <span className="tw:line-clamp-2 tw:wrap-anywhere" title={machine.name}>
        {machine.name}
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
