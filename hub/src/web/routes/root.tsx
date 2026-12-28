import { Link, Outlet, useRouterState } from "@tanstack/react-router";
import { useEffect, useLayoutEffect, useRef } from "react";
import { createPortal } from "react-dom";
import { CircleQuestionMark, LucideProvider, PanelLeft, X } from "lucide-react";
import { Refresh, Search as Glass } from "../ui/icons";
import { JobDialog } from "../features/forge/jobs";
import { SendTask } from "../features/forge/send";
import { useIssues } from "../features/issues";
import { Palette, useSearchKey } from "../features/palette";
import { Shortcuts, useShortcuts } from "../features/shortcuts";
import { ConnectModal } from "../features/quick-view/connect";
import { MachineDialog } from "../features/quick-view/machine";
import {
  HubProvider,
  arrived,
  closeSearch,
  hideNotice,
  mac,
  message,
  pageAt,
  paths,
  sectionOf,
  setPanel,
  toggleSidebar,
  topDialog,
  trial,
  useBackCloses,
  useCollapsed,
  useConnection,
  useHub,
  useNotices,
  usePreference,
  useSession,
  useTheme,
  type Connection,
  type Search,
} from "../hub";
import { Navigation } from "../navigation";
import { about, Sidebar } from "../sidebar";
import { clock } from "../features/time";
import { Mark, Layers } from "../ui/brand";
import { unsaved, useDrafts } from "../features/agents/drafts";

const shell =
  "tw:mx-auto tw:w-[min(100%-72px,1380px)] tw:max-xl:w-[calc(100%-48px)] tw:max-lg:w-[calc(100%-40px)] " +
  "tw:max-md:w-[calc(100%-36px)] tw:max-xs:w-[calc(100%-30px)]";

const states: Record<Connection, { label: string; tone: string }> = {
  pilot: { label: "Proxy pilot", tone: "green" },
  trial: { label: "Local trial", tone: "green" },
  live: { label: "Live", tone: "green" },
  connecting: { label: "Connecting", tone: "muted" },
  reconnecting: { label: "Reconnecting", tone: "amber" },
  offline: { label: "Offline", tone: "red" },
};

// The dialogs read what is open themselves, so opening or closing one leaves the view under it as it was.
function Dialogs() {
  const panel = useSession((state) => state.panel);
  // Send job starts with the project whose jobs are open under it.
  const { project } = useHub();
  // A string, so a change elsewhere in the address does not draw the dialogs again.
  const opened = useRouterState({
    select: ({ location: { search } }) => JSON.stringify(Object.entries({ ...search } satisfies Search)),
  });
  const stack: Array<[string, string]> = JSON.parse(opened);
  // Back and a link leave what the search was opened over. The windows with a form stay until somebody closes them.
  const address = useRouterState({ select: ({ location }) => location.href });
  useEffect(() => {
    arrived();
    return closeSearch;
  }, [address]);
  useBackCloses(panel);
  return (
    <>
      {stack.map(([key, id]) =>
        key === "job" ? (
          <JobDialog key={`job ${id}`} id={id} />
        ) : key === "machine" ? (
          <MachineDialog key={`machine ${id}`} id={id} />
        ) : null,
      )}
      {panel === "Connect" && <ConnectModal close={() => setPanel(null)} />}
      {panel === "New CLI token" && <ConnectModal role="CLI" close={() => setPanel(null)} />}
      {panel === "Send job" && <SendTask project={project ?? undefined} close={() => setPanel(null)} />}
      {panel === "Shortcuts" && <Shortcuts close={() => setPanel(null)} />}
      {panel === "Search" && <Palette close={() => setPanel(null)} />}
    </>
  );
}

/** What the last actions did. A popover, so it also shows over an open panel. */
function Notices() {
  const notices = useNotices();
  const box = useRef<HTMLDivElement>(null);
  const moved = useRef(0);
  const from = useRef<Element | null>(null);
  // A press right after the messages moved was meant for what stood there before.
  const press = (then: () => void) => performance.now() - moved.current > 400 && then();
  // Only a popover that opens lies over the panels opened before it, so it opens again with each change. A window that
  // closes as another opens takes the messages out of the page for a moment, until carryNotice moves them.
  useLayoutEffect(() => {
    moved.current = performance.now();
    if (box.current?.isConnected) {
      box.current.hidePopover();
      box.current.showPopover();
    }
    // A button that had the focus went with its message, so the focus returns to where it was before.
    if (from.current && document.activeElement === document.body) {
      [...document.querySelectorAll<HTMLElement>("button, a, input, [tabindex]")].find((one) => one === from.current)?.focus({ preventScroll: true });
      from.current = null;
    }
  }, [notices]);
  if (!notices.length) {
    return null;
  }
  const texts = (
    <div
      ref={box}
      popover="manual"
      role="status"
      className="toast"
      onFocus={({ currentTarget, relatedTarget }) => {
        if (!currentTarget.contains(relatedTarget)) {
          from.current = relatedTarget;
        }
      }}
      onBlur={({ currentTarget, relatedTarget }) => {
        // Somebody went elsewhere, also when that is an empty part of the page. Another window keeps it.
        if (document.hasFocus() && !currentTarget.contains(relatedTarget)) {
          from.current = null;
        }
      }}
    >
      {/* The newest on top, so it moves none of the others. */}
      {notices.toReversed().map((notice) => (
        <div key={notice.about} className={notice.bad ? "red" : undefined}>
          <span>{notice.text}</span>
          {notice.undo && (
            <>
              <button
                type="button"
                onClick={() =>
                  press(() => {
                    hideNotice(notice.about);
                    notice.undo?.();
                  })
                }
              >
                Undo
              </button>
              <button type="button" aria-label="Hide this message" onClick={() => press(() => hideNotice(notice.about))}>
                <X size={14} />
              </button>
            </>
          )}
        </div>
      ))}
    </div>
  );
  // The browser lets nobody press what lies outside an open panel, so there the buttons go into it.
  const over = topDialog();
  return over ? createPortal(texts, over) : texts;
}

/** In place of the page after an error in the dashboard itself, which would otherwise leave it blank. */
export function Broken({ error }: { error: unknown }) {
  const [theme] = useTheme();
  return (
    <div className={`app ${theme}`}>
      <section className="unavailable" role="alert">
        <Layers />
        <h2>The dashboard stopped working</h2>
        <p>Your machines and jobs go on without it. Reload the page to continue. The error was: {message(error)}</p>
        <button type="button" className="action" onClick={() => location.reload()}>
          <Refresh /> Reload
        </button>
      </section>
    </div>
  );
}

/** What to check when the hub has not answered once since the page opened. */
function Unreachable({ error, retry }: { error: string; retry: () => void }) {
  return (
    <section className="unavailable" role="alert">
      <Layers />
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
  const { sources, refresh, real, revision, open } = useHub();
  const issues = useIssues();
  const failing = issues.filter((issue) => issue.severity === "failing").length;
  useSearchKey();
  useShortcuts();
  const { connection, stale, error, sourcesError } = useConnection();
  const [theme] = useTheme();
  const light = theme === "light";
  const collapsed = useCollapsed();
  const sidebarLabel = collapsed ? "Expand sidebar" : "Collapse sidebar";
  const dirty = useDrafts((state) => unsaved(state.drafts));
  const [trialNote, setTrialNote] = usePreference("trial-note", true);
  const state = states[connection];
  const section = sectionOf[page];
  useEffect(() => {
    const name = section === page ? `${page} · Argus` : `${page} · ${section} · Argus`;
    // A browser tab in the background still says how much is failing.
    document.title = failing ? `(${failing}) ${name}` : name;
  }, [page, section, failing]);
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
    <div className={`app${light ? " light" : ""}${collapsed ? " collapsed" : ""}`}>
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
      <Sidebar issues={issues} collapsed={collapsed} />
      <header className="tw:border-b tw:border-line tw:xl:hidden">
        <div
          className={`${shell} tw:flex tw:h-[69px] tw:items-center tw:gap-8 tw:max-lg:h-[58px] tw:max-md:h-auto tw:max-md:flex-wrap tw:max-md:justify-between tw:max-md:gap-0 tw:max-md:pt-2.5`}
        >
          <Link
            to={paths.Overview}
            aria-label="Argus home"
            className="tw:flex tw:items-center tw:gap-[7px] tw:whitespace-nowrap tw:text-[20px] tw:font-semibold tw:tracking-[-.04em] tw:max-md:text-[19px]"
          >
            <Mark />
            Argus
          </Link>
          <Navigation issues={issues} />
        </div>
      </header>
      <main id="content" tabIndex={-1} className="tw:min-w-0 tw:pb-14 tw:outline-none">
        <div className="bar">
          <button
            type="button"
            className="icon-btn sidebar-toggle"
            aria-label={sidebarLabel}
            aria-expanded={!collapsed}
            title={`${sidebarLabel} (${mac ? "⌘ B" : "Ctrl B"})`}
            onClick={toggleSidebar}
          >
            <PanelLeft />
          </button>
          <h1>{page === "Overview" ? "Fleet overview" : section === "Settings" ? section : page}</h1>
          <span role="status" className={state.tone}>
            <i className="dot" />
            {state.label}
          </span>
          {about[page] && <p>{about[page]}</p>}
          <div>
            <button type="button" aria-label="Search" aria-haspopup="dialog" className="icon-btn tw:xl:hidden" onClick={() => open("Search")}>
              <Glass />
            </button>
            <button type="button" aria-label="Refresh readings" title="Refresh readings" className="icon-btn" onClick={refresh}>
              <Refresh key={revision} className={revision ? "turn" : ""} />
            </button>
            <button type="button" aria-label="Help" aria-haspopup="dialog" className="icon-btn tw:xl:hidden" onClick={() => open("Shortcuts")}>
              <CircleQuestionMark size={18} />
            </button>
          </div>
        </div>
        <div className={`${shell} view`}>
        {stale && real && (
          <div className="notice" role="alert">
            {error} · Showing the snapshot from {clock(real.at)}{" "}
            <button type="button" className="blue" onClick={refresh}>
              Retry
            </button>
          </div>
        )}
        {sourcesError && !error && real && (
          <div className="notice" role="status">
            Service readings did not update: {sourcesError}. {hasFeeds && "Showing the last readings."} Machines and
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
            <p className="connecting" role="status">
              Connecting to the hub…
            </p>
          )
        ) : (
          <div className={stale ? "snapshot" : undefined}>
            <Outlet />
          </div>
        )}
        </div>
      </main>
      <Dialogs />
      <Notices />
    </div>
  );
}

export function Shell() {
  return (
    <LucideProvider size={16}>
      <HubProvider>
        <Frame />
      </HubProvider>
    </LucideProvider>
  );
}
