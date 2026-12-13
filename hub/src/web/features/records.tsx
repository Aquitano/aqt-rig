import type { ReactNode } from "react";

export type Column<T> = {
  label: string;
  cell: (row: T) => ReactNode;
  className?: string | ((row: T) => string);
};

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
              <th key={column.label}>{column.label}</th>
            ))}
          </tr>
        </thead>
        <tbody>
          {rows.map((row, index) => (
            <tr key={id?.(row) ?? index} className={open && "row"} onClick={open && (() => open(row))}>
              {columns.map(({ label, cell, className }, first) => (
                <td
                  key={label}
                  data-label={first ? label : undefined}
                  className={typeof className === "function" ? className(row) : className}
                >
                  {cell(row)}
                </td>
              ))}
            </tr>
          ))}
        </tbody>
      </table>
    </div>
  );
}
