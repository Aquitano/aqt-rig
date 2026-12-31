import { useState, type PointerEvent, type ReactNode } from "react";
import { io, rate, type Device } from "../../domain/fleet";
import { useHub, usePreference } from "../hub";
import { Tabs } from ".";
import { ago } from "../features/shared";

/** The smallest round step that lets three of them hold `top`. Rates count in 1024s, so theirs is round in the unit shown. */
function roundStep(top: number, base: number) {
  const unit = base ** Math.max(0, Math.floor(Math.log(top / 3) / Math.log(base)));
  const ten = 10 ** Math.floor(Math.log10(top / 3 / unit));
  const step = [1, 2, 3, 4, 5, 6, 8, 10].find((n) => n * ten * unit * 3 >= top) ?? 10;
  return step * ten * unit;
}

type Sample = ReadonlyArray<number | null>;

export function Chart({
  title,
  labels,
  samples,
  format,
  peak,
  caption,
  detail,
  controls,
  dates,
  summary,
  period,
  base = 1000,
}: {
  title: string;
  /** One or two series. */
  labels: ReadonlyArray<string>;
  samples: Array<Sample>;
  format: (n: number | null) => string;
  peak: string;
  caption?: string;
  detail: string;
  controls?: ReactNode;
  dates?: Array<string>;
  summary?: Sample;
  /** What the summary above the bars covers. Without it the summary reads as the latest sample. */
  period?: string;
  /** How many of one unit make the next: 1000, or 1024 for KiB. */
  base?: number;
}) {
  const [hover, setHover] = useState<number | null>(null);
  const end = samples.length - 1;
  const index = Math.min(end, hover ?? end);
  // Touch keeps sending moves to the bar where the drag began.
  function inspect(event: PointerEvent<HTMLDivElement>) {
    if (event.isPrimary) {
      if (event.type === "pointerdown" && event.pointerType !== "mouse") {
        event.currentTarget.focus({ preventScroll: true });
      }
      const { left, width } = event.currentTarget.getBoundingClientRect();
      const bar = Math.floor(((event.clientX - left) / width) * samples.length);
      setHover(Math.max(0, Math.min(end, bar)));
    }
  }
  const step = roundStep(Math.max(1, ...samples.flat().map((n) => n ?? 0)), base);
  const top = 3 * step;
  const when = (dates && (index === end ? `${dates[index]} so far` : dates[index])) ?? (end === index ? "This minute" : `${end - index}m ago`);
  function legend(pair: Sample) {
    return pair.map((n, i) => (
      <span key={labels[i]}>
        <i className={i ? "dot second" : "dot first"} />
        {labels[i]} <b>{format(n)}</b>
      </span>
    ));
  }
  return (
    <section className="traffic">
      <div className="section-title">
        <h2>{title}</h2>
        {controls}
      </div>
      {!samples.length || samples.every((pair) => pair.every((n) => n === null)) ? (
        <p className="empty">No readings in this period.</p>
      ) : (
        <>
          <div className="legend">
            {period && <span>{period}</span>}
            {legend(summary ?? samples[end])}
          </div>
          <div className="plot">
            <div
              className={dates ? "chart daily" : "chart"}
              role="slider"
              aria-label={title}
              tabIndex={0}
              aria-valuenow={index}
              aria-valuetext={`${when}, ${samples[index].map((n, i) => labels[i] + " " + format(n)).join(", ")}`}
              aria-valuemin={0}
              aria-valuemax={end}
              onBlur={() => setHover(null)}
              onKeyDown={(event) => {
                if (event.key === "ArrowLeft" || event.key === "ArrowRight") {
                  event.preventDefault();
                  setHover(Math.max(0, Math.min(end, index + (event.key === "ArrowLeft" ? -1 : 1))));
                }
              }}
              onPointerDown={inspect}
              onPointerMove={inspect}
              onPointerCancel={() => setHover(null)}
              onPointerLeave={(event) => {
                if (event.pointerType === "mouse") {
                  setHover(null);
                }
              }}
            >
              {samples.map((pair, i) => (
                <span key={i} className={hover === i ? "highlight" : ""}>
                  {pair.map((n, j) => (
                    <i key={j} style={n === null ? { visibility: "hidden" } : { height: `${(100 * n) / top}%` }} />
                  ))}
                </span>
              ))}
            </div>
            <div className="axis">
              <span>{dates?.[0] ?? "1 hour ago"}</span>
              <span>{peak}</span>
              <span>{dates?.[end] ?? "Now"}</span>
            </div>
            <div className="scale" aria-hidden="true">
              {[3, 2, 1].map((n) => (
                <span key={n}>{format(n * step)}</span>
              ))}
            </div>
          </div>
          <div className="legend cursor">
            <span>{when}</span>
            {legend(samples[index])}
          </div>
        </>
      )}
      <div className="axis chart-caption">
        {caption && (
          <span className="tw:line-clamp-2" title={caption}>
            {caption}
          </span>
        )}
        <span>{detail}</span>
      </div>
    </section>
  );
}

/** `memory` names where the chart sits, so each place keeps its own selected machine across navigation. */
export function Traffic({ choices, memory, initial }: { choices: Array<Device>; memory: string; initial?: string }) {
  const { now } = useHub();
  const [selection, select] = usePreference(`disk:${memory}`, "");
  const named = (name?: string) => choices.find((m) => m.name === name);
  const machine = named(selection) ?? named(initial) ?? choices[0];
  if (!machine) {
    return (
      <section>
        <h2>Disk traffic</h2>
        <p className="empty">Waiting for the first volume report.</p>
      </section>
    );
  }
  const samples = io(machine, now);
  const rates = samples.flatMap(([read, write]) => (read === null || write === null ? [] : [read + write]));
  const missing = samples.length - rates.length;
  let detail = "";
  if (!missing) {
    detail = `1h combined avg · ${rate(rates.reduce((sum, n) => sum + n, 0) / rates.length)}`;
  } else if (rates.length) {
    detail = `${missing} min with missing data`;
  } else if (samples.some(([r, w]) => r !== null || w !== null)) {
    detail = "No paired read and write samples";
  }
  return (
    <Chart
      title="Disk traffic"
      labels={["Read", "Write"]}
      samples={samples}
      format={rate}
      base={1024}
      summary={machine.host.info ? [machine.read, machine.write] : undefined}
      period="Now"
      peak={rates.length ? `Peak minute in total · ${rate(Math.max(...rates))}` : ""}
      caption={choices.length > 1 ? `${machine.name} · Host disk I/O` : undefined}
      detail={detail}
      controls={
        <>
          <small>{ago(now, machine.host.seen)}</small>
          {choices.length === 2 && (
            <Tabs
              choices={choices.map((c) => c.name)}
              label="Disk traffic by machine"
              value={machine.name}
              onChange={select}
            />
          )}
          {choices.length > 2 && (
            <select
              className="tw:max-w-72 tw:truncate tw:rounded-lg tw:border-line tw:py-[6px] tw:pr-1 tw:pl-2.5 tw:text-(length:--fs-s) tw:max-xs:max-w-full tw:max-xs:flex-auto"
              aria-label="Disk traffic by machine"
              value={machine.name}
              onChange={(e) => select(e.target.value)}
            >
              {choices.map((c) => (
                <option key={c.name} value={c.name}>
                  {c.name}
                  {c.free < c.reserve ? " · below reserve" : ""}
                </option>
              ))}
            </select>
          )}
        </>
      }
    />
  );
}
