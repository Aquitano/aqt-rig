import { useState, type PointerEvent } from "react";

const width = 118;
const height = 28;
const x = (minute: number) => minute * 2;
const y = (percent: number) => height - (percent / 100) * height;

/** A percentage over the last hour on a fixed scale of 0 to 100, with a gap for each minute without a reading. */
export function Usage({ values, at, label }: { values: Array<number | null>; at: number | null; label?: string }) {
  const runs: Array<Array<[number, number]>> = [];
  values.forEach((value, i) => {
    if (value === null) {
      return;
    }
    if (i && values[i - 1] !== null) {
      runs.at(-1)!.push([x(i), y(value)]);
    } else {
      runs.push([[x(i), y(value)]]);
    }
  });
  return (
    <svg className="usage" viewBox={`0 0 ${width} ${height}`} preserveAspectRatio="none" {...(label ? { role: "img", "aria-label": label } : { "aria-hidden": true })}>
      {runs.map((run) => {
        // A minute alone between two gaps still gets a visible mark.
        const line = run.length > 1 ? run : [run[0], [run[0][0] + 1, run[0][1]]];
        const points = line.map((point) => point.join(" ")).join("L");
        return (
          <g key={run[0][0]}>
            <path className="area" d={`M${points}V${height}H${run[0][0]}Z`} />
            <path className="line" d={`M${points}`} />
          </g>
        );
      })}
      {at !== null && <path className="at" d={`M${x(at)} 0V${height}`} />}
    </svg>
  );
}

export const minuteLabel = (at: number, minutes: number) =>
  at === minutes - 1 ? "This minute" : `${minutes - 1 - at}m ago`;

/**
 * The minute of a graph under the pointer, or null without one, and the handlers for the element around the graphs.
 * Graphs in one element share the minute, so they can be read against each other.
 */
export function usePointedMinute(minutes: number) {
  const [at, point] = useState<number | null>(null);
  const onPointerMove = (event: PointerEvent<HTMLElement>) => {
    const box = [...event.currentTarget.querySelectorAll(".usage")]
      .map((graph) => graph.getBoundingClientRect())
      .find(({ left, right }) => event.clientX >= left && event.clientX <= right);
    point(box ? Math.round(((event.clientX - box.left) / box.width) * (minutes - 1)) : null);
  };
  return [at, { onPointerMove, onPointerLeave: () => point(null) }] as const;
}
