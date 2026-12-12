import { useState } from "react";
import { Badge } from "./ui";
import { percent } from "./fleet";
import { live, useHub } from "./hub";
import { blocked, type Worker } from "./work";

const colors = ["#d9d087", "#7ed5c4", "#91c5fb", "#c79eea"];
const workerTone = { Busy: "blue", Ready: "green", Reserved: "amber", Offline: "muted" };
const height = 480;
const center = (i: number, count: number) => (height * (i + 0.5)) / count;

function Threads({
  from,
  to,
  start,
  end,
  reverse,
  pinned,
  count,
  id,
}: {
  from: number;
  to: number;
  start: string;
  end: string;
  reverse?: boolean;
  pinned?: boolean;
  count: number;
  id: string;
}) {
  const spread = Math.min(14, 7 + count * 2);
  function curve(n: number) {
    return `M0 ${from} C ${151 + n * 6} ${from + n * 8.5} ${329 + n * 6} ${to - n * 8.5} 480 ${to}`;
  }
  if (pinned)
    return (
      <path
        d={curve(0)}
        fill="none"
        stroke={end}
        opacity=".83"
        strokeWidth="1.7"
        strokeDasharray="2 4"
        vectorEffect="non-scaling-stroke"
      />
    );
  return (
    <g>
      <linearGradient id={id} x1="0%" x2="100%" y1="0%" y2="0%" gradientUnits="userSpaceOnUse">
        <stop stopColor={start} />
        <stop offset="60%" stopColor={end} stopOpacity=".84" />
        <stop offset="100%" stopColor={end} />
      </linearGradient>
      {Array.from({ length: spread + 1 }, (_, i) => (
        <path
          key={i}
          d={curve(i - spread / 2)}
          fill="none"
          stroke={`url(#${id})`}
          strokeWidth=".9"
          opacity=".74"
          vectorEffect="non-scaling-stroke"
          strokeDasharray={reverse ? "4 3" : undefined}
        />
      ))}
      <circle className="particle" r="2.9" fill="#fff" opacity=".92">
        <animateMotion
          dur={`${4.7 + (to % 31) / 10}s`}
          repeatCount="indefinite"
          path={curve(0)}
          begin={`-${(from + to) % 7}s`}
          keyPoints={reverse ? "1;0" : "0;1"}
          keyTimes="0;1"
          calcMode="linear"
        />
      </circle>
    </g>
  );
}

function Orbit({ index }: { index: number }) {
  return (
    <svg viewBox="-25 -25 50 50" className="orbit" fill="none" stroke="currentColor" aria-hidden="true">
      {Array.from({ length: 10 }, (_, n) => (
        <ellipse
          key={n}
          rx={18 + (n % 3)}
          ry={13.5 + n * 0.52}
          strokeWidth=".85"
          transform={`rotate(${(index * 19 + 26) * n})`}
          opacity={0.35 + n / 20}
        />
      ))}
    </svg>
  );
}

export function Flow({
  workers,
  inspect,
  project,
}: {
  workers: Worker[];
  inspect: (w: Worker) => void;
  project: (name: string) => void;
}) {
  const [focus, setFocus] = useState("");
  const {
    workload: { projects, recipes },
  } = useHub();
  const edges = projects.flatMap((p, i) =>
    workers.flatMap((w, j) => {
      const assigned = w.assigned.filter((r) => r.project === p.name);
      const publishing = assigned.filter((r) => r.state === "publishing").length;
      const pinned = p.pins.includes(w.machine.name) && !assigned.length;
      const available = !assigned.length && !pinned && recipes.some((r) => r.project === p.name && !blocked(w, r));
      return [
        { reverse: false, pinned: false, available: false, count: assigned.length - publishing },
        { reverse: true, pinned: false, available: false, count: publishing },
        { reverse: false, pinned: true, available: false, count: Number(pinned) },
        {
          reverse: false,
          pinned: false,
          available: true,
          count: Number(available && (live || focus === p.name || focus === w.machine.name)),
        },
      ]
        .filter((e) => e.count)
        .map((edge) => ({ i, j, name: p.name, target: w.machine.name, ...edge }));
    }),
  );
  function highlight(name: string) {
    return {
      onPointerEnter: () => setFocus(name),
      onPointerLeave: () => setFocus(""),
      onFocus: () => setFocus(name),
      onBlur: () => setFocus(""),
    };
  }
  return (
    <div
      className="flow"
      style={{ gridTemplateRows: `auto ${Math.max(140, projects.length * 101, workers.length * 76)}px` }}
    >
      <h2>
        Project queues <small>{projects.length}</small>
      </h2>
      <h2>
        Machines <small>{workers.length}</small>
      </h2>
      <div className="queue-nodes">
        {projects.map((p, i) => {
          const jobs = workers.flatMap((w) => w.assigned).filter((r) => r.project === p.name);
          return (
            <button key={p.name} className="project" onClick={() => project(p.name)} {...highlight(p.name)}>
              <Orbit index={i} />
              <span>
                <strong>{p.name}</strong>
                <small>
                  {jobs.length ? `${jobs.length} active · ` : ""}
                  {p.waiting} waiting
                </small>
                <progress value={p.progress} max={100} aria-label="Project progress" />
              </span>
              <i className="dot" style={{ color: colors[i % colors.length] }} />
            </button>
          );
        })}
      </div>
      <svg className="threads" viewBox={`0 0 480 ${height}`} preserveAspectRatio="none" aria-hidden="true">
        {edges.map(({ i, j, target, name, available, ...props }) => (
          <g key={`${i}-${j}-${props.reverse}`} opacity={focus && focus !== target && focus !== name ? 0.12 : 1}>
            {available ? (
              <path
                d={`M0 ${center(i, projects.length)} C175 ${center(i, projects.length)} 305 ${center(j, workers.length)} 480 ${center(j, workers.length)}`}
                stroke="var(--green)"
                fill="none"
                vectorEffect="non-scaling-stroke"
                opacity={focus ? 0.8 : 0.3}
              />
            ) : (
              <Threads
                id={`flow-${i}-${j}-${props.reverse}`}
                from={center(i, projects.length)}
                to={center(j, workers.length)}
                start={colors[i % colors.length]}
                end={workers[j].machine.accent}
                {...props}
              />
            )}
          </g>
        ))}
      </svg>
      <div className="worker-nodes">
        {workers.map((w) => {
          const { machine: m, assigned, state } = w;
          const names = [...new Set(assigned.map((r) => r.project))].join(", ");
          const isGPU = m.gpu !== null;
          return (
            <button key={m.name} className="worker" {...highlight(m.name)} onClick={() => inspect(w)}>
              <i className="dot" style={{ color: m.accent }} />
              <Badge machine={m} />
              <span className="worker-name">
                <strong>{m.name}</strong>
                <small>
                  {names || `${m.slots} slot${m.slots === 1 ? "" : "s"}`} · {m.arch}
                </small>
              </span>
              <span className="worker-load">
                <span>
                  <i className={`dot ${workerTone[state]}`} />
                  {state === "Busy" ? `${assigned.length} / ${m.slots} busy` : state}
                </span>
                <small>{isGPU ? `Graphics ${percent(m.gpu)}` : `Cores ${percent(m.cpu)}`}</small>
              </span>
            </button>
          );
        })}
      </div>
    </div>
  );
}
