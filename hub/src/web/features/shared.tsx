import { useEffect, useRef, useState } from "react";
import { queryOptions, useQuery } from "@tanstack/react-query";
import { ArrowUpRight, X } from "lucide-react";
import { Link } from "@tanstack/react-router";
import { age, offline, reportsOnly, type Device, type ReportState } from "../../domain/fleet";
import type { Finding, HostDetail } from "../../contract";
import type { Worker } from "../../domain/work";
import { paths, requests, useFilter, useForgotten, useHub, type Page } from "../hub";
import { Badge } from "../ui";
import { Search as Glass } from "../ui/icons";
import { holdOf, reportStates, severities, type Word } from "./words";
import { entriesIn } from "../ui/origin";

/** One of a few tabs. The first is the one a new browser tab starts with, and the address names any other. */
export function useChoice<const T extends string>(
  param: Parameters<typeof useFilter>[0],
  key: string,
  choices: readonly [T, ...Array<T>],
) {
  return useFilter<T>(param, key, choices[0], (value): value is T => choices.some((choice) => choice === value));
}

const needy = (m: Device) => m.host.findings.length > 0 || m.memoryFull || !!m.host.awaiting?.length;
const shows = ["all", "attention"] as const;

/** The machines of `pool`, or all, that a table of the Machines page lists, with the switch between all of them and those that need somebody. */
export function useMachines(pool?: ReadonlyArray<Device>) {
  const hub = useHub();
  const devices = pool ?? hub.devices;
  // Each view has its own, so the next one starts with every machine.
  const [key] = useState(() => `machines:show:${location.hash.split("?", 1)[0]}`);
  const [show, setShow] = useChoice("show", key, shows);
  useForgotten(key, "all");
  const wanting = devices.filter(needy);
  const only = show === "attention";
  return {
    devices: only ? wanting : devices,
    none: only && !wanting.length && <p className="empty">No machine needs attention.</p>,
    toggle: (
      <button type="button" className="chip" aria-pressed={only} onClick={() => setShow(only ? "all" : "attention")}>
        Machines that need attention <small>{only ? `${wanting.length} of ${devices.length}` : wanting.length}</small>
        {only && <X size={13} />}
      </button>
    ),
  };
}

export const ago = (now: number, at: number | null) => age(at === null ? Infinity : (now - at) / 1000);

/** Stands for the age of a problem nobody knows the start of: that it goes on, or when it was last seen. */
export const seen = (now: number, at: number | null) => {
  if (at === null) {
    return "Never seen";
  }
  return now - at < 60_000 ? "Ongoing" : `Seen ${ago(now, at)}`;
};

/** The machine's whole report, read when it is needed and again only after a new one arrived. */
export const reportQuery = (m: Device) =>
  queryOptions({
    queryKey: ["host", m.name, m.host.lastReport?.at ?? null],
    queryFn: ({ signal }) => requests.host(m.name, signal),
    staleTime: Infinity,
    placeholderData: (previous) => (previous?.id === m.name ? previous : undefined),
  });

const isSync = (code: string) => code.startsWith("sync");

/**
 * Since when a sync has not worked, or when the last upgrade failed. Rig tries a failed apply again with every sync, so
 * its time says nothing about how long it lasts.
 */
function startIn(report: HostDetail["report"], code: string) {
  if (!report || !("health" in report)) {
    return null;
  }
  const at = isSync(code) ? report.sync.last_ok_at : report.upgrade.at;
  return at ? Date.parse(at) : null;
}

/** How long a problem of a machine lasts, the same on Overview and in its panel. */
export function Since({ m, of }: { m: Device; of: Finding }) {
  const { now } = useHub();
  const rig = of.source === "rig";
  const dated = rig && of.since === undefined && (isSync(of.code) || of.code === "upgrade-failed");
  const { data, isLoading } = useQuery({ ...reportQuery(m), enabled: dated });
  // The panel loads the same report, which must not blank the age of a problem that has no date in it.
  if (dated && isLoading) {
    return null;
  }
  const start = of.since ?? (dated && data ? startIn(data.report, of.code) : null);
  return start === null ? seen(now, (rig ? m.host.lastReport?.at : m.host.seen) ?? null) : ago(now, start);
}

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
        Upgrade steps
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
  if (m.memoryFull || m.host.awaiting?.length) {
    return severities.attention;
  }
  return quiet ? { label: "Reports only", tone: "muted" } : { label: "Online", tone: "green" };
}

/** A worker the hub would hand a new job to right now. */
export const accepting = (w: Worker) =>
  w.state !== "Offline" && w.free > 0 && !holdOf(w.machine);

/** The ID Turnstash knows a machine by. */
export const turnstashId = (machine: Device) => machine.host.info?.turnstashId;

export function turnstashLink(url: string | undefined, id: string | null | undefined) {
  if (!url || !id) {
    return null;
  }
  return (
    <a
      href={url.replace(/\/+$/, "") + "/conversations/" + encodeURIComponent(id)}
      target="_blank"
      rel="noreferrer"
      className="action"
    >
      Open in Turnstash <ArrowUpRight size={15} />
    </a>
  );
}

/** What keeps a machine from new jobs, or null for one that is offline or offers none. */
export const holdNow = (machine: Device) => (machine.slots && !offline(machine) ? holdOf(machine) : null);

/** The first cell of a machine's row in every Machines view: its badge, its name and when its worker last answered. */
export function MachineName({ machine }: { machine: Device }) {
  const { now } = useHub();
  const { label, tone } = standing(machine);
  const quiet = reportsOnly(machine.host);
  const hold = holdNow(machine);
  return (
    <button type="button" className="inline">
      <Badge machine={machine} />
      <span className="tw:min-w-0 tw:wrap-anywhere">
        <span className="tw:line-clamp-3" title={machine.name}>
          {machine.name}
        </span>
        <small className="tw:whitespace-normal">
          <i className={`dot ${tone}`} />{" "}
          {(hold || label !== "Online") && <span className={tone}>{label}</span>}
          {!quiet && (
            <span className={!hold && (label === "Online" || label === "Offline") ? "" : "since"}>
              {(hold || label !== "Online") && " · "}
              {!hold && ago(now, machine.host.seen)}
            </span>
          )}
          {hold && <span className={`hold ${hold.tone}`}>{hold.label}</span>}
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
  const input = useRef<HTMLInputElement>(null);
  // The address answers a moment after a key. What comes back from the field itself must not overwrite what was typed
  // since, and any other value comes from a link.
  const sent = useRef<Array<string>>([]);
  useEffect(() => {
    const at = sent.current.indexOf(value);
    sent.current = at < 0 ? [] : sent.current.slice(at + 1);
    if (at < 0 && input.current) {
      input.current.value = value;
    }
  }, [value]);
  return (
    <label className="search">
      <Glass size={15} />
      <input
        ref={input}
        type="search"
        aria-label={label}
        placeholder={placeholder}
        defaultValue={value}
        onChange={(event) => {
          sent.current.push(event.target.value);
          onChange(event.target.value);
        }}
        onKeyDown={(event) => {
          const field = event.currentTarget;
          // These keys then belong to the input method.
          if (event.nativeEvent.isComposing) {
            return;
          }
          if (event.key === "Enter" || event.key === "ArrowDown") {
            event.preventDefault();
            entriesIn(field.closest("dialog, main") ?? document.body)
              .find((entry) => field.compareDocumentPosition(entry) & Node.DOCUMENT_POSITION_FOLLOWING)
              ?.focus();
          } else if (event.key === "Escape" && (field.value || !field.closest("dialog"))) {
            // It leaves the field and keeps the filter, so J and K work on what was found.
            event.preventDefault();
            field.blur();
          }
        }}
      />
      {value && (
        <button
          type="button"
          className="icon-btn"
          aria-label="Clear the filter"
          onClick={() => {
            onChange("");
            input.current?.focus();
          }}
        >
          <X size={14} />
        </button>
      )}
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
