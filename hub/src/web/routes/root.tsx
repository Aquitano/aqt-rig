import { Link, Outlet, useRouterState } from "@tanstack/react-router";
import { useEffect } from "react";
import { Grid2X2, Moon, RefreshCw, Sun } from "lucide-react";
import { JobDialog } from "../features/forge/forge";
import { QuickView } from "../features/quick-view/quick-view";
import {
  HubProvider,
  pageAt,
  paths,
  trial,
  useConnection,
  useHub,
  useNow,
  usePanel,
  useTheme,
  type Connection,
} from "../hub";
import { Navigation } from "../navigation";
import { Mark, Stacks } from "../ui";
import { unsaved, useDrafts } from "./drafts";

const shell =
  "tw:mx-auto tw:w-[min(100%-72px,1380px)] tw:max-xl:w-[calc(100%-48px)] tw:max-lg:w-[calc(100%-40px)] " +
  "tw:max-md:w-[calc(100%-36px)] tw:max-xs:w-[calc(100%-30px)]";
const tool = "icon-btn tw:max-md:size-10 tw:max-sm:row-[1/-1]";

const states: Record<Connection, { label: string; tone: string }> = {
  pilot: { label: "Proxy pilot", tone: "tw:text-green" },
  trial: { label: "Local trial", tone: "tw:text-green" },
  live: { label: "Live", tone: "tw:text-green" },
  connecting: { label: "Connecting", tone: "tw:text-muted" },
  reconnecting: { label: "Reconnecting", tone: "tw:text-amber" },
  offline: { label: "Offline", tone: "tw:text-red" },
};

function Clock() {
  const now = new Date(useNow());
  return (
    <time dateTime={now.toISOString()} className="tw:min-w-[92px] tw:text-right tw:max-md:hidden">
      {now.toLocaleTimeString("en-US")}
    </time>
  );
}

// The dialogs read what is open themselves, so opening or closing one leaves the view under it as it was.
function Dialogs() {
  const [panel, setPanel] = usePanel();
  const jobId = useRouterState({ select: (state): string | undefined => state.location.search.job });
  return (
    <>
      {panel && <QuickView view={panel} close={() => setPanel(null)} />}
      {jobId && <JobDialog key={jobId} id={jobId} />}
    </>
  );
}

function Frame() {
  const page = pageAt(useRouterState({ select: (state) => state.location.pathname }));
  const { open, sources, refresh, real, revision } = useHub();
  const { connection, error, sourcesError } = useConnection();
  const [theme, setTheme] = useTheme();
  const light = theme === "light";
  const dirty = useDrafts((state) => unsaved(state.drafts));
  const state = states[connection];
  useEffect(() => {
    document.title = `${page} · Argus`;
  }, [page]);
  useEffect(() => {
    if (!dirty) {
      return;
    }
    const warn = (event: BeforeUnloadEvent) => event.preventDefault();
    window.addEventListener("beforeunload", warn);
    return () => window.removeEventListener("beforeunload", warn);
  }, [dirty]);
  const hasFeeds = !!(sources.router || sources.turnstash || sources.traces);
  return (
    <div className={light ? "app light" : "app"}>
      <a
        href="#content"
        className="tw:sr-only tw:focus-visible:not-sr-only tw:focus-visible:fixed tw:focus-visible:top-2 tw:focus-visible:left-2 tw:focus-visible:z-10 tw:focus-visible:rounded-[5px] tw:focus-visible:bg-surface tw:focus-visible:px-3 tw:focus-visible:py-2"
        onClick={(event) => {
          event.preventDefault();
          document.getElementById("content")?.focus();
        }}
      >
        Skip to the view
      </a>
      <header className="tw:border-b tw:border-line">
        <div
          className={`${shell} tw:flex tw:h-[69px] tw:items-center tw:gap-[clamp(32px,3.2vw,56px)] tw:max-2xl:gap-8 tw:max-lg:h-[58px] tw:max-md:h-auto tw:max-md:flex-wrap tw:max-md:justify-between tw:max-md:gap-0 tw:max-md:pt-2.5`}
        >
          <Link
            to={paths.Overview}
            aria-label="Argus home"
            className="tw:flex tw:items-center tw:gap-[11px] tw:whitespace-nowrap tw:text-[22px] tw:font-semibold tw:tracking-[-.04em] tw:max-2xl:gap-[7px] tw:max-2xl:text-[20px] tw:max-md:text-[19px]"
          >
            <Mark />
            Argus
          </Link>
          <Navigation page={page} />
          <button
            type="button"
            className="icon-btn tw:-mr-1.5 tw:shrink-0 tw:max-md:mr-0"
            onClick={() => open("Guide")}
            aria-label="Open hub menu"
          >
            <Grid2X2 size={18} />
          </button>
        </div>
      </header>
      <main id="content" tabIndex={-1} className={`${shell} tw:outline-none`}>
        <div className="tw:grid tw:h-[114px] tw:grid-cols-[auto_minmax(0,1fr)_auto] tw:grid-rows-[100%] tw:items-center tw:max-lg:h-[91px] tw:max-md:h-[82px] tw:max-sm:grid-cols-[auto_minmax(0,1fr)_40px_40px] tw:max-sm:grid-rows-[1fr_1fr]">
          <h1 className="tw:min-w-[6.25em] tw:max-sm:self-end">{page === "Overview" ? "Fleet overview" : page}</h1>
          <Stacks />
          <div className="tw:flex tw:items-center tw:gap-[9px] tw:whitespace-nowrap tw:font-mono tw:text-[12.5px] tw:leading-[normal] tw:text-muted tw:max-md:gap-0 tw:max-sm:contents tw:md:relative tw:md:isolate tw:md:col-start-3 tw:md:row-start-1 tw:md:before:absolute tw:md:before:inset-[-10px_0_-10px_-32px] tw:md:before:-z-1 tw:md:before:bg-[radial-gradient(ellipse_68%_50%_at_58%_50%,var(--bg)_10%,transparent_100%)] tw:md:before:content-['']">
            <button
              type="button"
              className={`pressable tw:flex tw:items-center tw:gap-[9px] tw:rounded-[5px] tw:p-[7px] tw:transition-colors tw:duration-300 tw:hover:bg-hover tw:max-md:gap-1.5 tw:max-md:text-[12px] tw:max-sm:col-start-1 tw:max-sm:row-start-2 tw:max-sm:self-start tw:max-sm:justify-self-start tw:max-sm:px-0 tw:max-sm:py-1.5 ${state.tone}`}
              onClick={() => open("Guide")}
            >
              <i className="dot" />
              <span role="status">{state.label}</span>
            </button>
            <Clock />
            <button
              type="button"
              aria-label="Refresh readings"
              title="Refresh readings"
              className={tool}
              onClick={refresh}
            >
              <RefreshCw key={revision} className={revision ? "turn" : ""} size={16} />
            </button>
            <button
              type="button"
              aria-label={light ? "Use dark theme" : "Use light theme"}
              className={tool}
              onClick={() => setTheme(light ? "dark" : "light")}
            >
              {light ? <Moon size={18} /> : <Sun size={18} />}
            </button>
          </div>
        </div>
        {error && (
          <div className="notice" role="alert">
            {error} {real && "Showing the last snapshot."}{" "}
            <button type="button" className="blue" onClick={refresh}>
              Retry
            </button>
          </div>
        )}
        {sourcesError && !error && (
          <div className="notice" role="status">
            Service readings did not update: {sourcesError} {hasFeeds && "Showing the last readings."} Machines and
            jobs are current.{" "}
            <button type="button" className="blue" onClick={refresh}>
              Retry
            </button>
          </div>
        )}
        {trial && (
          <div className="notice">
            Local trial · This worker runs real tests in a temporary Git repository. The terminal shows how to send a
            patch.
          </div>
        )}
        {!real ? (
          !error && (
            <p className="empty" role="status">
              Connecting to the hub…
            </p>
          )
        ) : (
          <Outlet />
        )}
        <footer className="tw:mt-8 tw:flex tw:justify-between tw:gap-2 tw:border-t tw:border-line tw:pt-[18px] tw:pb-7 tw:text-[12px] tw:text-muted tw:max-md:text-[11px]">
          <button type="button" onClick={() => open("Guide")}>
            Argus · Connections
          </button>
        </footer>
      </main>
      <Dialogs />
    </div>
  );
}

export function Shell() {
  return (
    <HubProvider>
      <Frame />
    </HubProvider>
  );
}
