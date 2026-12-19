import { Link, Outlet, useRouterState } from "@tanstack/react-router";
import { useEffect } from "react";
import { X } from "lucide-react";
import { Menu, Moon, Refresh, Sun } from "../ui/icons";
import { JobDialog } from "../features/forge/forge";
import { QuickView } from "../features/quick-view/quick-view";
import { MachineDialog } from "../features/quick-view/machine";
import {
  HubProvider,
  pageAt,
  paths,
  trial,
  useConnection,
  useHub,
  useNow,
  usePanel,
  usePreference,
  useTheme,
  type Connection,
} from "../hub";
import { Navigation } from "../navigation";
import { clock } from "../features/time";
import layers from "../ui/layers.svg?inline";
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
    <time dateTime={now.toISOString()} className="tw:min-w-[92px] tw:font-mono tw:text-right tw:max-md:hidden">
      {clock(now.getTime())}
    </time>
  );
}

// The dialogs read what is open themselves, so opening or closing one leaves the view under it as it was.
function Dialogs() {
  const [panel, setPanel] = usePanel();
  const jobId = useRouterState({ select: (state): string | undefined => state.location.search.job });
  const machineId = useRouterState({ select: (state): string | undefined => state.location.search.machine });
  return (
    <>
      {panel && <QuickView view={panel} close={() => setPanel(null)} />}
      {jobId && <JobDialog key={jobId} id={jobId} />}
      {machineId && <MachineDialog key={machineId} id={machineId} />}
    </>
  );
}

/** What to check when the hub has not answered once since the page opened. */
function Unreachable({ error, retry }: { error: string; retry: () => void }) {
  return (
    <section className="unavailable" role="alert">
      <h2>{error}</h2>
      <p>
        Check that the hub runs, with <code>node dist/server.mjs</code> or its container, and that the address of this page,{" "}
        {location.origin}, reaches it. The page asks again every few seconds.
      </p>
      <button type="button" className="action" onClick={retry}>
        <Refresh /> Retry now
      </button>
    </section>
  );
}

function Frame() {
  const page = pageAt(useRouterState({ select: (state) => state.location.pathname }));
  const { open, sources, refresh, real, revision } = useHub();
  const { connection, error, sourcesError } = useConnection();
  const [theme, setTheme] = useTheme();
  const light = theme === "light";
  const dirty = useDrafts((state) => unsaved(state.drafts));
  const [trialNote, setTrialNote] = usePreference("trial-note", true);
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
            <img src={layers} width="24" height="24" alt="" />
            Argus
          </Link>
          <Navigation page={page} />
          <button
            type="button"
            className="icon-btn tw:-mr-1.5 tw:shrink-0 tw:max-md:mr-0"
            onClick={() => open("Guide")}
            aria-label="Open hub menu"
          >
            <Menu />
          </button>
        </div>
      </header>
      <main id="content" tabIndex={-1} className={`${shell} tw:outline-none`}>
        <div className="tw:grid tw:h-[114px] tw:grid-cols-[minmax(0,1fr)_auto] tw:grid-rows-[100%] tw:items-center tw:max-lg:h-[91px] tw:max-md:h-[82px] tw:max-sm:grid-cols-[minmax(0,1fr)_40px_40px] tw:max-sm:grid-rows-[1fr_1fr]">
          <h1 className="tw:max-sm:self-end">{page === "Overview" ? "Fleet overview" : page}</h1>
          <div className="tw:flex tw:items-center tw:gap-[9px] tw:whitespace-nowrap tw:text-[13px] tw:leading-[normal] tw:text-muted tw:max-md:gap-0 tw:max-sm:contents">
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
              <Refresh key={revision} className={revision ? "turn" : ""} />
            </button>
            <button
              type="button"
              aria-label={light ? "Use dark theme" : "Use light theme"}
              className={tool}
              onClick={() => setTheme(light ? "dark" : "light")}
            >
              {light ? <Moon /> : <Sun />}
            </button>
          </div>
        </div>
        {error && real && (
          <div className="notice" role="alert">
            {error} · Showing the snapshot from {clock(real.at)}{" "}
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
        {trial && trialNote && (
          <div className="notice tw:flex tw:items-start tw:justify-between tw:gap-3 tw:text-muted">
            Local trial · This worker runs real tests in a temporary Git repository. The terminal shows how to send a
            patch.
            <button type="button" className="icon-btn tw:-my-1.5" aria-label="Hide this note" onClick={() => setTrialNote(false)}>
              <X size={16} />
            </button>
          </div>
        )}
        {!real ? (
          error ? (
            <Unreachable error={error} retry={refresh} />
          ) : (
            <p className="empty" role="status">
              Connecting to the hub…
            </p>
          )
        ) : (
          <div className={error ? "snapshot" : undefined}>
            <Outlet />
          </div>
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
