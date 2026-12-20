import type { ReactNode } from "react";

export type Column<T> = {
  label: string;
  cell: (row: T) => ReactNode;
  className?: string | ((row: T) => string);
  numeric?: boolean;
};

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
}: {
  columns: ReadonlyArray<Column<T>>;
  rows: ReadonlyArray<T>;
  id?: (row: T) => string;
  open?: (row: T) => void;
}) {
  return (
    <div className="tw:overflow-x-auto">
      <table className="records">
        <thead>
          <tr>
            {columns.map((column) => (
              <th key={column.label} className={column.numeric ? "numeric" : undefined}>
                {column.label}
              </th>
            ))}
          </tr>
        </thead>
        <tbody>
          {rows.map((row, index) => (
            <tr key={id?.(row) ?? index} className={open && "row"} onClick={open && (() => open(row))}>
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
