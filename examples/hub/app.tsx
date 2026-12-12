import { useEffect, useRef, useState } from "react";
import { createRoot } from "react-dom/client";
import {
  Activity as Pulse,
  Bot,
  ChartNoAxesColumn,
  ChevronLeft,
  ChevronRight,
  Database,
  Grid2X2,
  Layers,
  LayoutGrid,
  Monitor,
  Moon,
  RefreshCw,
  Route,
  Sun,
  Waypoints,
  Wrench,
  type LucideIcon,
} from "lucide-react";
import { Agents, type Drafts } from "./agents";
import { Overview } from "./overview";
import { Forge, JobDialog } from "./forge";
import { QuickView } from "./quick-view";
import { Activity, Machines, Maintenance, Storage } from "./machines";
import { Router, Tokens, Traces } from "./services";
import { Mark, Stacks } from "./ui";
import { live, pilot, trial, Runtime, useRuntime, type Page } from "./hub";
import "./style.css";
import "./pages.css";
import "./forge.css";
import "./agents.css";
import "./services.css";

const nav = {
  Overview: LayoutGrid,
  Machines: Monitor,
  Activity: Pulse,
  Forge: Layers,
  Storage: Database,
  Tokens: ChartNoAxesColumn,
  Router: Waypoints,
  Traces: Route,
  Agents: Bot,
  Maintenance: Wrench,
} satisfies Record<Page, LucideIcon>;
const items = Object.entries(nav) as [Page, LucideIcon][];
const pageFromHash = () =>
  items.find(([name]) => location.hash.split("?")[0] === `#${name.toLowerCase()}`)?.[0] ??
  (pilot ? "Router" : "Overview");

function Navigation({ page }: { page: Page }) {
  const views = useRef<HTMLElement>(null);
  const [atStart, setAtStart] = useState(true);
  const [atEnd, setAtEnd] = useState(true);
  function updateEdges() {
    const root = views.current!;
    const start = root.scrollLeft < 1;
    const end = root.scrollLeft + root.clientWidth >= root.scrollWidth - 1;
    if (start && document.activeElement === root.previousElementSibling)
      root.querySelector<HTMLAnchorElement>("a:first-child")?.focus({ preventScroll: true });
    if (end && document.activeElement === root.nextElementSibling)
      root.querySelector<HTMLAnchorElement>("a:last-child")?.focus({ preventScroll: true });
    setAtStart(start);
    setAtEnd(end);
  }
  function reveal(link: HTMLAnchorElement) {
    const root = views.current!;
    const start = link.offsetLeft;
    if (start < root.scrollLeft || start + link.offsetWidth > root.scrollLeft + root.clientWidth)
      root.scrollTo({ left: start + (link.offsetWidth - root.clientWidth) / 2, behavior: "instant" });
  }
  useEffect(() => {
    const root = views.current!;
    const current = root.querySelector<HTMLAnchorElement>("[aria-current]")!;
    const observer = new ResizeObserver(() => {
      reveal(current);
      updateEdges();
    });
    observer.observe(root);
    observer.observe(current);
    return () => observer.disconnect();
  }, [page]);
  function scroll(direction: number) {
    const root = views.current!;
    root.scrollBy({ left: direction * root.clientWidth * 0.8 });
  }
  return (
    <div className="views">
      {!atStart && (
        <button className="earlier" aria-label="Show earlier views" onClick={() => scroll(-1)}>
          <ChevronLeft size={16} />
        </button>
      )}
      <nav aria-label="Fleet views" ref={views} onScroll={updateEdges}>
        {items.map(([name, Icon]) => (
          <a
            key={name}
            href={`#${name.toLowerCase()}`}
            aria-current={page === name ? "page" : undefined}
            onFocus={({ currentTarget }) => {
              if (currentTarget.matches(":focus-visible")) reveal(currentTarget);
            }}
          >
            <Icon size={15} />
            {name}
          </a>
        ))}
      </nav>
      {!atEnd && (
        <button className="later" aria-label="Show more views" onClick={() => scroll(1)}>
          <ChevronRight size={16} />
        </button>
      )}
    </div>
  );
}

function App() {
  const [page, setPage] = useState<Page>(pageFromHash);
  const [light, setLight] = useState(false);
  const [drafts, setDrafts] = useState<Drafts>({});
  const hub = useRuntime();
  const { setPanel, setJobId, setTraceId, panel, open, error, refresh, time, real } = hub;
  useEffect(() => {
    const navigate = () => {
      setPage(pageFromHash());
      setPanel(null);
      setJobId(null);
      if (pageFromHash() !== "Traces") setTraceId(null);
      window.scrollTo(0, 0);
    };
    window.addEventListener("hashchange", navigate);
    return () => window.removeEventListener("hashchange", navigate);
  }, [setJobId, setPanel, setTraceId]);
  useEffect(() => {
    document.title = `${page} · Rig Hub${live ? "" : " · Sample fleet"}`;
  }, [page]);
  useEffect(() => {
    if (!live || !Object.values(drafts).some((d) => d.original !== d.text)) return;
    const warn = (event: BeforeUnloadEvent) => event.preventDefault();
    window.addEventListener("beforeunload", warn);
    return () => window.removeEventListener("beforeunload", warn);
  }, [drafts]);
  const pages = {
    Overview: <Overview />,
    Machines: <Machines />,
    Activity: <Activity />,
    Forge: <Forge />,
    Storage: <Storage />,
    Tokens: <Tokens />,
    Router: <Router />,
    Traces: <Traces />,
    Maintenance: <Maintenance />,
    Agents: <Agents drafts={drafts} setDrafts={setDrafts} />,
  } satisfies Record<Page, React.ReactNode>;
  return (
    <Runtime.Provider value={hub}>
      <div className={light ? "app light" : "app"}>
        <header>
          <div className="shell bar">
            <a className="brand" href="#overview" aria-label="Rig Hub home">
              <Mark />
              Rig Hub
            </a>
            <Navigation page={page} />
            <button className="icon-btn menu" onClick={() => open("Guide")} aria-label="Open hub menu">
              <Grid2X2 size={18} />
            </button>
          </div>
        </header>
        <main className="shell">
          <div className="mast">
            <h1>{page === "Overview" ? "Fleet overview" : page}</h1>
            <Stacks />
            <div className="toolbar">
              <button className={error ? "demo disconnected" : "demo"} onClick={() => open("Guide")}>
                <i className="dot" />
                {live
                  ? error
                    ? "Offline"
                    : pilot
                      ? "Proxy pilot"
                      : trial
                        ? "Local trial"
                        : real
                          ? "Live"
                          : "Connecting"
                  : "Sample fleet"}
              </button>
              <time>{new Date(time).toLocaleTimeString("en-US")}</time>
              <button
                aria-label="Refresh readings"
                title="Refresh readings"
                className="icon-btn"
                onClick={refresh}
              >
                <RefreshCw key={hub.revision} className={hub.revision ? "turn" : ""} size={16} />
              </button>
              <button
                aria-label={light ? "Use dark theme" : "Use light theme"}
                className="icon-btn"
                onClick={() => setLight(!light)}
              >
                {light ? <Moon size={18} /> : <Sun size={18} />}
              </button>
            </div>
          </div>
          {error && (
            <div className="notice" role="alert">
              {error} {real && "Showing the last snapshot."}{" "}
              <button className="blue" onClick={refresh}>
                Retry
              </button>
            </div>
          )}
          {trial && (
            <div className="notice">
              Local trial · This worker runs real tests in a temporary Git repository. The terminal shows how to
              send a patch.
            </div>
          )}
          {live && !real
            ? !error && (
                <p className="empty" role="status">
                  Connecting to the hub…
                </p>
              )
            : pages[page]}
          <footer>
            <button onClick={() => open("Guide")}>Rig Hub · {live ? "Connections" : "Sample fleet"}</button>
            {live ? (
              <a href="/demo" target="_blank" rel="noreferrer">
                Open sample fleet
              </a>
            ) : (
              <span>Changes stay in this tab</span>
            )}
          </footer>
        </main>
        {panel && <QuickView view={panel} close={() => setPanel(null)} />}
        {hub.jobId && <JobDialog key={hub.jobId} id={hub.jobId} />}
      </div>
    </Runtime.Provider>
  );
}

createRoot(document.getElementById("root")!).render(<App />);
