import {
  memo,
  useCallback,
  useEffect,
  useId,
  useLayoutEffect,
  useMemo,
  useRef,
  useState,
  useSyncExternalStore,
  type FocusEvent,
  type PointerEvent,
  type RefObject,
} from "react";
import type { Job } from "../../../contract";
import { percent } from "../../../domain/fleet";
import { blocked, groupBy, holders, takers, type ProjectQueue, type Recipe, type Worker } from "../../../domain/work";
import { useHub } from "../../hub";
import { Badge } from "../../ui";
import { blocks, holdOf, standstill, workerWord } from "../words";

const colors = ["#d9d087", "#7ed5c4", "#91c5fb", "#c79eea"];
// Curves are laid out on a square of this size and stretched over the measured column, so the fan keeps its proportions.
const frame = 480;
const steps = 16;

export type LinkKind = "running" | "publishing" | "waiting" | "available";
export type Link = {
  key: string;
  kind: LinkKind;
  project: string;
  worker: string;
  row: number;
  target: number;
  count: number;
  start: string;
  end: string;
};

export function links(
  projects: ReadonlyArray<ProjectQueue>,
  workers: ReadonlyArray<Worker>,
  recipes: ReadonlyArray<Recipe>,
  jobs: ReadonlyArray<Job>,
): Array<Link> {
  // A queued job waits for each machine that offers it and cannot take it now, or for the one it is pinned to.
  const awaited = new Set(
    jobs
      .filter((job) => job.state === "queued")
      .flatMap((job) => takers(job, workers).flatMap(({ worker, block }) => (block ? [`${job.project}\n${worker.machine.name}`] : []))),
  );
  const offers = groupBy(recipes, (recipe) => recipe.project);
  const loads = workers.map((w) => {
    const load = new Map<string, { running: number; publishing: number }>();
    for (const job of w.assigned) {
      let entry = load.get(job.project);
      if (!entry) {
        load.set(job.project, (entry = { running: 0, publishing: 0 }));
      }
      entry[job.state === "publishing" ? "publishing" : "running"]++;
    }
    return load;
  });
  return projects.flatMap((p, row) => {
    const held = holders(p.name, { workers, recipes });
    const pins = new Set(p.pins);
    const start = colors[row % colors.length];
    return workers.flatMap((w, target) => {
      const name = w.machine.name;
      const link = (kind: LinkKind, count: number): Link => ({
        key: `${p.name}\n${name}\n${kind}`,
        kind,
        project: p.name,
        worker: name,
        row,
        target,
        count,
        start,
        end: w.machine.accent,
      });
      const load = loads[target].get(p.name);
      if (load) {
        return [
          ...(load.running ? [link("running", load.running)] : []),
          ...(load.publishing ? [link("publishing", load.publishing)] : []),
        ];
      }
      if (pins.has(name) || awaited.has(`${p.name}\n${name}`)) {
        return [link("waiting", 1)];
      }
      return held?.has(name) || offers.get(p.name)?.some((recipe) => !blocked(w, recipe)) ? [link("available", 1)] : [];
    });
  });
}

type Shape = Link & { strands: Array<string>; route: Array<Keyframe>; duration: number; phase: number };

function shape(link: Link, projects: number, workers: number, width: number, height: number): Shape {
  const from = (frame * (link.row + 0.5)) / projects;
  const to = (frame * (link.target + 0.5)) / workers;
  const x = (value: number) => Math.round((value * width * 10) / frame) / 10;
  const y = (value: number) => Math.round((value * height * 10) / frame) / 10;
  const curve = (n: number, lead = 151, trail = 329) =>
    `M0 ${y(from)}C${x(lead + n * 6)} ${y(from + n * 8.5)} ${x(trail + n * 6)} ${y(to - n * 8.5)} ${x(frame)} ${y(to)}`;
  // One line for each job, up to six.
  const lines = Math.min(6, link.count);
  const flowing = link.kind === "running" || link.kind === "publishing";
  return {
    ...link,
    strands: flowing
      ? Array.from({ length: lines }, (_, n) => curve((n - (lines - 1) / 2) * 1.6))
      : [link.kind === "available" ? curve(0, 175, 305) : curve(0)],
    route: flowing
      ? Array.from({ length: steps + 1 }, (_, n) => {
          const t = n / steps;
          const a = 3 * (1 - t) ** 2 * t;
          const b = 3 * (1 - t) * t ** 2;
          const c = t ** 3;
          return {
            transform: `translate(${x(a * 151 + b * 329 + c * frame)}px,${y((1 - t) ** 3 * from + a * from + (b + c) * to)}px)`,
          };
        })
      : [],
    duration: 4700 + (to % 31) * 100,
    phase: ((from + to) % 7) * 1000,
  };
}

function useSize(ref: RefObject<Element | null>) {
  const [size, setSize] = useState({ width: 0, height: 0 });
  useLayoutEffect(() => {
    const element = ref.current;
    if (!element) {
      return;
    }
    const observer = new ResizeObserver(([entry]) => {
      const width = Math.round(entry.contentRect.width);
      const height = Math.round(entry.contentRect.height);
      setSize((old) => (old.width === width && old.height === height ? old : { width, height }));
    });
    observer.observe(element);
    return () => observer.disconnect();
  }, [ref]);
  return size;
}

function useMedia(query: string) {
  return useSyncExternalStore(
    useCallback(
      (notify) => {
        const media = matchMedia(query);
        media.addEventListener("change", notify);
        return () => media.removeEventListener("change", notify);
      },
      [query],
    ),
    () => matchMedia(query).matches,
  );
}

/** The last value whose signature differs from the one before it, so equal content keeps one identity. */
function useStable<T>(value: T, signature: string) {
  const [held, hold] = useState({ value, signature });
  if (held.signature === signature) {
    return held.value;
  }
  hold({ value, signature });
  return value;
}

function useOnScreen(ref: RefObject<Element | null>) {
  const [shown, setShown] = useState(false);
  useEffect(() => {
    const element = ref.current;
    if (!element) {
      return;
    }
    let inView = false;
    const update = () => setShown(inView && !document.hidden);
    const observer = new IntersectionObserver((entries) => {
      inView = entries.some((entry) => entry.isIntersecting);
      update();
    });
    observer.observe(element);
    document.addEventListener("visibilitychange", update);
    return () => {
      observer.disconnect();
      document.removeEventListener("visibilitychange", update);
    };
  }, [ref]);
  return shown;
}

const projectKey = (name: string) => `project\n${name}`;
const workerKey = (name: string) => `worker\n${name}`;

const touches = (link: Link, focus: string) => focus === projectKey(link.project) || focus === workerKey(link.worker);
const emphasis = (link: Link, focus: string | null) => (focus === null ? undefined : touches(link, focus) ? "lit" : "dim");

const Strands = memo(function Strands({ shape, paint }: { shape: Shape; paint?: string }) {
  switch (shape.kind) {
    case "available":
      return <path d={shape.strands[0]} stroke="var(--green)" />;
    case "waiting":
      return <path d={shape.strands[0]} stroke={shape.end} strokeWidth="1.7" strokeDasharray="2 4" opacity=".83" />;
    case "running":
    case "publishing":
      return shape.strands.map((d, n) => (
        <path
          key={n}
          d={d}
          stroke={paint}
          strokeWidth="1.5"
          opacity=".85"
          strokeDasharray={shape.kind === "publishing" ? "4 3" : undefined}
        />
      ));
  }
});

const Ribbons = memo(function Ribbons({
  shapes,
  width,
  focus,
}: {
  shapes: ReadonlyArray<Shape>;
  width: number;
  focus: string | null;
}) {
  const id = useId().replaceAll(/[^\w-]/g, "");
  const paints = useMemo(() => {
    const map = new Map<string, { id: string; start: string; end: string }>();
    for (const { kind, start, end } of shapes) {
      const pair = `${start}\n${end}`;
      if ((kind === "running" || kind === "publishing") && !map.has(pair)) {
        map.set(pair, { id: `${id}-${map.size}`, start, end });
      }
    }
    return map;
  }, [shapes, id]);
  return (
    <svg className="forge-threads" fill="none" aria-hidden="true">
      <defs>
        {Array.from(paints.values(), (paint) => (
          <linearGradient key={paint.id} id={paint.id} gradientUnits="userSpaceOnUse" x1="0" x2={width} y1="0" y2="0">
            <stop color={paint.start} stopColor="currentColor" />
            <stop offset="60%" stopColor={paint.end} stopOpacity=".84" />
            <stop offset="100%" stopColor={paint.end} />
          </linearGradient>
        ))}
      </defs>
      {shapes.map((s) => {
        const paint = paints.get(`${s.start}\n${s.end}`);
        return (
          <g key={s.key} className={`forge-link ${s.kind}`} data-state={emphasis(s, focus)}>
            <Strands shape={s} paint={paint && `url(#${paint.id})`} />
          </g>
        );
      })}
    </svg>
  );
});

const Particle = memo(function Particle({
  shape,
  lane,
  lanes,
  state,
}: {
  shape: Shape;
  lane: number;
  lanes: number;
  state?: "lit" | "dim";
}) {
  const dot = useRef<HTMLElement>(null);
  useEffect(() => {
    // Transform keyframes run on the compositor, so the ribbons underneath are never repainted for a moving dot.
    const animation = dot.current?.animate(shape.route, {
      duration: shape.duration,
      iterations: Infinity,
      delay: -(shape.phase + (shape.duration * lane) / lanes),
      direction: shape.kind === "publishing" ? "reverse" : "normal",
    });
    return () => animation?.cancel();
  }, [shape, lane, lanes]);
  return <i ref={dot} className="forge-particle" data-state={state} />;
});

const Particles = memo(function Particles({ shapes, focus }: { shapes: ReadonlyArray<Shape>; focus: string | null }) {
  return (
    <div className="forge-particles" aria-hidden="true">
      {shapes.flatMap((s) => {
        const lanes = s.route.length ? Math.min(s.count, 3) : 0;
        return Array.from({ length: lanes }, (_, lane) => (
          <Particle key={`${s.key}\n${lane}`} shape={s} lane={lane} lanes={lanes} state={emphasis(s, focus)} />
        ));
      })}
    </div>
  );
});

const Orbit = memo(function Orbit({ index, idle }: { index: number; idle: boolean }) {
  return (
    <svg viewBox="-25 -25 50 50" className={idle ? "forge-orbit idle" : "forge-orbit"} fill="none" stroke="currentColor" aria-hidden="true">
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
});

export function Flow({
  workers,
  inspect,
  project,
}: {
  workers: Array<Worker>;
  inspect: (w: Worker) => void;
  project: (name: string) => void;
}) {
  const {
    jobs,
    workload,
  } = useHub();
  const { projects, recipes } = workload;
  const [pointed, setFocus] = useState<string | null>(null);
  const area = useRef<HTMLDivElement>(null);
  const { width, height } = useSize(area);
  const onScreen = useOnScreen(area);
  const moving = useMedia("(min-width: 761px) and (prefers-reduced-motion: no-preference)");

  // Every fleet snapshot builds a new graph. The paths are rebuilt only when what is drawn changes, never for a hover or a tick.
  const next = useMemo(() => {
    const graph = { list: links(projects, workers, recipes, jobs), rows: projects.length, targets: workers.length };
    return { graph, signature: JSON.stringify(graph) };
  }, [projects, workers, recipes, jobs]);
  const graph = useStable(next.graph, next.signature);
  // Something without a line has nothing to light, so the others keep their strength.
  const focus = pointed !== null && graph.list.some((link) => touches(link, pointed)) ? pointed : null;
  const shapes = useMemo(
    () => (width && height ? graph.list.map((l) => shape(l, graph.rows, graph.targets, width, height)) : []),
    [graph, width, height],
  );

  function highlight(key: string) {
    return {
      onPointerEnter: (event: PointerEvent) => {
        if (event.pointerType === "mouse") {
          setFocus(key);
        }
      },
      onPointerLeave: () => setFocus(null),
      onFocus: (event: FocusEvent) => {
        if (event.currentTarget.matches(":focus-visible")) {
          setFocus(key);
        }
      },
      onBlur: () => setFocus(null),
    };
  }
  return (
    <div
      className="forge-flow"
      style={{ gridTemplateRows: `auto ${Math.max(140, projects.length * 101, workers.length * 76)}px` }}
    >
      <h2>
        Project queues <small>{projects.length}</small>
      </h2>
      <h2>
        Machines <small>{workers.length}</small>
      </h2>
      <div className="forge-nodes">
        {projects.map((p, i) => {
          const held = holders(p.name, workload);
          const still = standstill(jobs.filter((job) => job.project === p.name), workload.workers, p.waiting) || (held && !p.active ? (p.waiting ? "on hold" : "On hold") : "");
          return (
          <button
            type="button"
            key={p.name}
            title={held ? `Runs only on ${Array.from(held, ([name, block]) => `${name}: ${blocks[block]}`).join(", ")}` : undefined}
            className="forge-project"
            onClick={() => project(p.name)}
            {...highlight(projectKey(p.name))}
          >
            <Orbit index={i} idle={!p.active} />
            <span>
              <strong>{p.name}</strong>
              <small>
                {p.active ? `${p.active} active · ` : ""}
                {(p.waiting > 1 || !still) && `${p.waiting} waiting${still && ", "}`}
                {still && <span className="amber">{still}</span>}
              </small>
            </span>
            <i className="dot" style={{ color: colors[i % colors.length] }} />
          </button>
          );
        })}
        {!projects.length && <p className="tw:text-(length:--fs) tw:text-muted">No jobs are advertised or queued.</p>}
      </div>
      <div className="forge-ribbons" ref={area}>
        <Ribbons shapes={shapes} width={width} focus={focus} />
        {moving && onScreen && <Particles shapes={shapes} focus={focus} />}
      </div>
      <div className="forge-nodes">
        {workers.map((w) => {
          const { machine: m, assigned, state } = w;
          const { label, tone } = workerWord(w);
          const hold = holdOf(m);
          const names = [...new Set(assigned.map((r) => r.project))].join(", ");
          return (
            <button
              type="button"
              key={m.name}
              className="forge-worker"
              {...highlight(workerKey(m.name))}
              onClick={() => inspect(w)}
            >
              <i className="dot" style={{ color: m.accent }} />
              <Badge machine={m} />
              <span className="forge-worker-name">
                <strong>{m.name}</strong>
                <small>
                  {names || `${m.slots} slot${m.slots === 1 ? "" : "s"}`} · {m.arch}
                </small>
              </span>
              <span className="forge-worker-load">
                <span>
                  <i className={`dot ${tone}`} />
                  {state === "Busy" ? `${assigned.length} / ${m.slots} busy` : label}
                  {state === "Busy" && hold && <span className={hold.tone}> · {hold.label}</span>}
                </span>
                <small>CPU {percent(m.cpu)}</small>
              </span>
            </button>
          );
        })}
      </div>
    </div>
  );
}
