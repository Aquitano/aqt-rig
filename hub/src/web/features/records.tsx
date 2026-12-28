import { useCallback, useEffect, useRef, useState, type ReactNode } from "react";
import { ArrowDown, ArrowUp, ChevronsUpDown } from "lucide-react";
import { useFilter } from "../hub";

/** What a row sorts by. A row without the value has null and comes last either way. */
type Key = number | string | null;

/** For a column a phone leaves out, because the panel or a wider screen has it. */
export const narrowHidden = "tw:max-[760px]:hidden";

export type Column<T> = {
  label: string;
  cell: (row: T) => ReactNode;
  /** Makes the column sortable: numbers start with the highest, names with A. */
  by?: (row: T) => Key;
  /** Starts with the lowest number instead, because that one matters most. */
  low?: boolean;
  className?: string | ((row: T) => string);
  numeric?: boolean;
};

type Sortable<T> = Pick<Column<T>, "label" | "by" | "low">;

export function isText<T>(value: T | string): value is string {
  return typeof value === "string";
}

/** The rows in the order the operator picked: a column's label, with a minus in front for the reverse. */
function arranged<T>(rows: ReadonlyArray<T>, columns: ReadonlyArray<Sortable<T>>, sort: string) {
  const { by, low } = columns.find(({ label }) => label === sort.replace(/^-/, "")) ?? {};
  if (!by) {
    return rows;
  }
  const turn = sort.startsWith("-") ? -1 : 1;
  return rows.toSorted((a, b) => {
    const [x, y] = [by(a), by(b)];
    if (x === null || y === null) {
      return Number(x === null) - Number(y === null);
    }
    return turn * (isText(x) || isText(y) ? String(x).localeCompare(String(y), undefined, { numeric: true }) : low ? x - y : y - x);
  });
}

type Order = ReadonlyArray<string | number>;

/**
 * The order of a table's rows while the mouse is over them, so a click reaches the row it was meant for, and of a sorted
 * table while one of them has the focus. It stays then, though the value it sorts by moves, and new rows come last. React
 * misses the focus that a closing dialog gives back and a focused row that goes away, so this listens itself and looks
 * again after every change.
 */
function useHeld<T>(idsOf: (rows: ReadonlyArray<T>) => Order, rows: ReadonlyArray<T>, sort: string, filling: boolean) {
  const [focused, hold] = useState<Order | null>(null);
  const [pointed, point] = useState<{ sort: string; ids: Order } | null>(null);
  const selected = sort ? focused : null;
  const held = pointed?.sort === sort ? pointed.ids : selected;
  const table = useRef<HTMLElement>(null);
  const order = useRef<{ sort: string; ids: Order; filling: boolean }>({ sort, ids: [], filling });
  const pressed = useRef(false);
  useEffect(() => {
    order.current = { sort, ids: held ?? idsOf(rows), filling };
    if (focused && !pressed.current && !table.current?.contains(document.activeElement)) {
      hold(null);
    }
  }, [focused, held, idsOf, rows, sort, filling]);
  const body = useCallback((node: HTMLTableSectionElement | null) => {
    if (!node) {
      return;
    }
    const enter = () => hold(order.current.ids);
    const over = ({ pointerType }: PointerEvent) => {
      const { filling: more, ...shown } = order.current;
      if (pointerType === "mouse" && !more) {
        point((before) => (before?.sort === shown.sort ? before : shown));
      }
    };
    // Whoever goes on with the keyboard wants to see what it did, wherever the mouse rests.
    const away = () => point(null);
    // Between two rows the focus is nowhere for a moment, and a press on a cell takes it away before the click. An order
    // let go then would move the row away from under the click.
    const leave = () =>
      setTimeout(() => {
        if (!pressed.current && !node.contains(document.activeElement)) {
          hold(null);
        }
      });
    const down = () => (pressed.current = true);
    const up = () => {
      pressed.current = false;
      leave();
    };
    // In a panel Escape closes the panel.
    const key = (event: KeyboardEvent) => {
      if (event.key === "Escape" && !node.closest("dialog")) {
        node.querySelector<HTMLElement>(":focus")?.blur();
      }
    };
    table.current = node;
    node.addEventListener("keydown", key);
    node.addEventListener("focusin", enter);
    node.addEventListener("focusout", leave);
    node.addEventListener("pointermove", over);
    node.addEventListener("pointerleave", away);
    window.addEventListener("keydown", away, true);
    window.addEventListener("pointerdown", down, true);
    window.addEventListener("pointerup", up, true);
    window.addEventListener("pointercancel", up, true);
    return () => {
      table.current = null;
      node.removeEventListener("keydown", key);
      node.removeEventListener("focusin", enter);
      node.removeEventListener("focusout", leave);
      node.removeEventListener("pointermove", over);
      node.removeEventListener("pointerleave", away);
      window.removeEventListener("keydown", away, true);
      window.removeEventListener("pointerdown", down, true);
      window.removeEventListener("pointerup", up, true);
      window.removeEventListener("pointercancel", up, true);
      // Rows that are gone send no pointerleave.
      point(null);
    };
  }, []);
  return { held, selected: selected !== null, pointed: pointed?.sort === sort, body };
}

/** Sorts a table by its columns. The address names the choice under `param`, and this browser tab remembers it under `memory`. */
export function useSort<T>(
  rows: ReadonlyArray<T>,
  columns: ReadonlyArray<Sortable<T>>,
  memory: string,
  id: (row: T, index: number) => string | number,
  param: "sort" | "order" | "jobs" = "sort",
  /** While more rows are being read, their order does not hold under the mouse. */
  filling = false,
) {
  const labels = columns.flatMap(({ label, by }) => (by ? [label] : []));
  const [sort, setSort] = useFilter(
    param,
    `${memory}:sort`,
    "",
    (value): value is string => isText(value) && (value === "" || labels.includes(value.replace(/^-/, ""))),
  );
  const falls = (label: string) => {
    const { by, low } = columns.find((column) => column.label === label) ?? {};
    return !low && !rows.some((row) => isText(by?.(row)));
  };
  /** What `aria-sort` says of a column. */
  const sorted = (label: string) =>
    sort.replace(/^-/, "") !== label ? undefined : falls(label) === sort.startsWith("-") ? "ascending" : "descending";
  const head = (label: string) => {
    if (!labels.includes(label)) {
      return label;
    }
    const Way = { ascending: ArrowUp, descending: ArrowDown, none: ChevronsUpDown }[sorted(label) ?? "none"];
    return (
      <button type="button" className="sort" onClick={() => setSort(sort === label ? `-${label}` : sort === `-${label}` ? "" : label)}>
        {label}
        <Way size={13} />
      </button>
    );
  };
  // A phone shows no column heads to sort by.
  const select = labels.length > 0 && rows.length > 1 && (
    <select className="tw:md:hidden" aria-label="Sort by" value={sort} onChange={(event) => setSort(event.target.value)}>
      <option value="">Sort by…</option>
      {labels.flatMap((label) => [
        <option key={label} value={label}>
          By {label}
        </option>,
        <option key={`-${label}`} value={`-${label}`}>
          By {label}, reversed
        </option>,
      ])}
    </select>
  );
  const now = arranged(rows, columns, sort);
  const { held, selected, pointed, body } = useHeld((shown) => shown.map(id), now, sort, filling);
  const place = (row: T, index: number) => {
    const at = held?.indexOf(id(row, index)) ?? -1;
    return at < 0 ? Infinity : at;
  };
  const steady = held ? now.map((row, i) => ({ row, at: place(row, i) })).toSorted((a, b) => (a.at === b.at ? 0 : a.at - b.at)).map(({ row }) => row) : now;
  /** Whether the rows are not in the order the head names, because one of them is selected. */
  const waits = selected && steady.some((row, i) => row !== now[i]);
  /** The rows that came since the mouse is over the table and stand last until it leaves, each with its place after that. */
  const late = pointed ? now.flatMap((row, at) => (place(row, at) === Infinity ? [{ row, at }] : [])) : [];
  return { rows: steady, body, head, sorted, select, waits, late };
}

/** Says that a table waits with its order. In a panel Escape closes the panel. */
export const Held = ({ panel = false }: { panel?: boolean }) => (
  <>
    Order held while a row is selected.{!panel && <span className="tw:max-md:hidden"> Esc sorts again.</span>}
  </>
);

function classOf<T>({ className, numeric }: Column<T>, row: T) {
  const own = typeof className === "function" ? className(row) : className;
  return numeric ? `numeric ${own ?? ""}` : own;
}

/**
 * A wide table on a wide screen, one labelled record per row on a narrow one. The first column names the record.
 * With `open`, a click anywhere on a row opens it, and the first cell holds the button a keyboard reaches.
 */
export function Records<T>({
  columns,
  rows,
  id,
  open,
  memory,
  param,
  tools,
  steady,
}: {
  columns: ReadonlyArray<Column<T>>;
  rows: ReadonlyArray<T>;
  id?: (row: T) => string;
  open?: (row: T) => void;
  /** Where this browser tab remembers the table's sort order. */
  memory: string;
  param?: "sort" | "order";
  /** Controls above the table. */
  tools?: ReactNode;
  /** Keeps the columns where they are when a filter changes the rows. */
  steady?: boolean;
}) {
  const sort = useSort(rows, columns, memory, (row, index) => id?.(row) ?? index, param);
  return (
    <div className="records-scroll tw:overflow-x-auto">
      <div className="table-tools">
        {tools}
        {sort.select}
        {sort.waits && <small><Held /></small>}
      </div>
      <table className={steady ? "records steady" : "records"}>
        <thead>
          <tr>
            {columns.map(({ label, numeric }) => (
              <th key={label} className={numeric ? "numeric" : undefined} aria-label={label} aria-sort={sort.sorted(label)}>
                {sort.head(label)}
              </th>
            ))}
          </tr>
        </thead>
        <tbody ref={sort.body}>
          {sort.rows.map((row, index) => (
            <tr key={id?.(row) ?? index} data-opens={id?.(row)} className={open && "row"} onClick={open && (() => open(row))}>
              {columns.map((column, first) => (
                <td key={column.label} data-label={first ? column.label : undefined} className={classOf(column, row)}>
                  {column.cell(row)}
                </td>
              ))}
            </tr>
          ))}
        </tbody>
      </table>
    </div>
  );
}
