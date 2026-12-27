import { useState, type FocusEvent, type ReactNode } from "react";
import { ArrowDown, ArrowUp, ChevronsUpDown } from "lucide-react";
import { useFilter } from "../hub";

/** What a row sorts by. A row without the value has null and comes last either way. */
type Key = number | string | null;

export type Column<T> = {
  label: string;
  cell: (row: T) => ReactNode;
  /** Makes the column sortable: numbers start with the highest, names with A. */
  by?: (row: T) => Key;
  className?: string | ((row: T) => string);
  numeric?: boolean;
};

type Sortable<T> = { label: string; by?: (row: T) => Key };

export function isText<T>(value: T | string): value is string {
  return typeof value === "string";
}

/** The rows in the order the operator picked: a column's label, with a minus in front for the reverse. */
function arranged<T>(rows: ReadonlyArray<T>, columns: ReadonlyArray<Sortable<T>>, sort: string) {
  const by = columns.find(({ label }) => label === sort.replace(/^-/, ""))?.by;
  if (!by) {
    return rows;
  }
  const turn = sort.startsWith("-") ? -1 : 1;
  return rows.toSorted((a, b) => {
    const [x, y] = [by(a), by(b)];
    if (x === null || y === null) {
      return Number(x === null) - Number(y === null);
    }
    return turn * (isText(x) || isText(y) ? String(x).localeCompare(String(y), undefined, { numeric: true }) : y - x);
  });
}

/** Sorts a table by its columns. The address names the choice under `param`, and this browser tab remembers it under `memory`. */
export function useSort<T>(
  rows: ReadonlyArray<T>,
  columns: ReadonlyArray<Sortable<T>>,
  memory: string,
  id: (row: T, index: number) => string | number,
  param: "sort" | "order" | "jobs" = "sort",
) {
  const labels = columns.flatMap(({ label, by }) => (by ? [label] : []));
  const [sort, setSort] = useFilter(
    param,
    `${memory}:sort`,
    "",
    (value): value is string => isText(value) && (value === "" || labels.includes(value.replace(/^-/, ""))),
  );
  const numbers = (label: string) => {
    const by = columns.find((column) => column.label === label)?.by;
    return !rows.some((row) => isText(by?.(row)));
  };
  /** What `aria-sort` says of a column. */
  const sorted = (label: string) =>
    sort.replace(/^-/, "") !== label ? undefined : numbers(label) === sort.startsWith("-") ? "ascending" : "descending";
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
  // A row under the keyboard stays where it is, though the value it sorts by moves. New rows come last until then.
  const [held, hold] = useState<ReadonlyArray<string | number> | null>(null);
  const place = (row: T, index: number) => {
    const at = held?.indexOf(id(row, index)) ?? -1;
    return at < 0 ? Infinity : at;
  };
  const steady = held && sort ? now.map((row, i) => ({ row, at: place(row, i) })).toSorted((a, b) => (a.at === b.at ? 0 : a.at - b.at)).map(({ row }) => row) : now;
  const holding = {
    onFocus: () => hold((order) => order ?? now.map(id)),
    onBlur: ({ currentTarget, relatedTarget }: FocusEvent) => !currentTarget.contains(relatedTarget) && hold(null),
  };
  return { rows: steady, holding, head, sorted, select };
}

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
        <tbody {...sort.holding}>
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
