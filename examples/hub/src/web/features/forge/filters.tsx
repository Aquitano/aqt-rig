import { ArrowLeft, ArrowRight, ChevronRight } from "lucide-react";
import type { Worker } from "../../../domain/work";
import { live } from "../../hub";
import { Tabs } from "../../ui";

export const filters = ["All", "Busy", "Ready", "Reserved", "Offline"] as const;
export const orders = ["Fleet", "Name", "Busy first"] as const;
export type Filter = (typeof filters)[number];
export type Order = (typeof orders)[number];

export function oneOf<T extends string>(choices: readonly T[]) {
  return (value: unknown): value is T => choices.some((choice) => choice === value);
}

export function arrange(workers: readonly Worker[], filter: Filter, order: Order) {
  const visible = workers.filter((w) => filter === "All" || w.state === filter);
  if (order === "Name") visible.sort((a, b) => a.machine.name.localeCompare(b.machine.name));
  if (order === "Busy first") visible.sort((a, b) => b.assigned.length - a.assigned.length);
  return visible;
}

export function Filters({
  workers,
  filter,
  setFilter,
  order,
  setOrder,
}: {
  workers: readonly Worker[];
  filter: Filter;
  setFilter: (filter: Filter) => void;
  order: Order;
  setOrder: (order: Order) => void;
}) {
  const counts: Record<Filter, number> = { All: workers.length, Busy: 0, Ready: 0, Reserved: 0, Offline: 0 };
  for (const w of workers) counts[w.state]++;
  return (
    <div className="forge-filters tw:flex tw:items-center tw:justify-between tw:gap-5 tw:border-b tw:border-line tw:py-[11px] tw:max-[760px]:flex-wrap tw:max-[760px]:items-start tw:max-[760px]:gap-1">
      <div
        role="group"
        aria-label="Worker state"
        className="forge-states tw:flex tw:items-center tw:gap-[27px] tw:overflow-x-auto tw:whitespace-nowrap tw:max-[1000px]:gap-4 tw:max-[760px]:grow tw:max-[760px]:justify-between tw:max-[760px]:gap-3.5 tw:max-[520px]:gap-2.5"
      >
        {filters.map((f) => (
          <button key={f} aria-pressed={filter === f} onClick={() => setFilter(f)}>
            {f} <small>{counts[f]}</small>
          </button>
        ))}
      </div>
      <Tabs label="Worker order" choices={orders} value={order} onChange={setOrder} />
    </div>
  );
}

export function Legend({ low, inspectLow }: { low: number; inspectLow: () => void }) {
  return (
    <div className="forge-legend tw:flex tw:min-h-12 tw:items-center tw:gap-5 tw:border-b tw:border-line tw:text-[13px] tw:text-muted tw:max-[760px]:flex-wrap tw:max-[760px]:gap-3 tw:max-[760px]:py-3 tw:max-[760px]:text-xs tw:max-[520px]:gap-[9px] tw:max-[520px]:text-[11px]">
      <span>
        <i />
        Running <ArrowRight size={13} />
      </span>
      <span>
        <i className="dash" />
        <ArrowLeft size={13} /> Publishing
      </span>
      <span>
        <i className="dots" />
        Pinned wait
      </span>
      {live && (
        <span>
          <i className="available" />
          Available
        </span>
      )}
      {low > 0 && (
        <button className="tw:ml-auto tw:text-amber tw:hover:text-blue tw:max-[760px]:ml-0" onClick={inspectLow}>
          {low} below disk reserve <ChevronRight size={14} />
        </button>
      )}
    </div>
  );
}
