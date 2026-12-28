import { useRouter, useRouterState } from "@tanstack/react-router";
import { useCallback, useEffect, useEffectEvent, useRef, useState } from "react";
import { pageAt, paths, type Page } from "./mode";
import { usePreference } from "./preferences";
import { arrived, askToClose, goBack, topDialog, useSession, waits } from "./state";

/** What opens over a view. Opening one is a step in the history, so Back closes it. */
const panels = ["job", "machine", "session", "project", "queue"] as const;
/** How a view shows its lists. A change replaces the address, so Back leaves the view at once. */
const filters = ["map", "workers", "order", "columns", "sort", "show", "find", "by", "calls", "jobs", "match"] as const;
/** The filters of the open list of jobs, which end with it. */
const ofQueue: ReadonlyArray<string> = ["jobs", "match"];
export const searchKeys = [...panels, ...filters];
type Panel = (typeof panels)[number];
type Filter = (typeof filters)[number];
export type Search = { [Key in Panel | Filter]?: string };
export type Move = { page?: Page } & { [Key in Panel | Filter]?: string | null };

declare module "@tanstack/history" {
  interface HistoryState {
    /** What each entry opened from this view showed, oldest first, so closing a dialog goes back to it. */
    under?: Array<Search>;
    /** Whether this entry stands for a window that is not in the address, such as the search. */
    window?: boolean;
    /** Whether a link of another view opened the panel, because closing it leads back there. */
    entered?: boolean;
  }
}

const places = (search: Search, key: Panel) => Object.keys(search).indexOf(key);
/** Which list of jobs is open. Its tabs share one sort order. */
const queueOf = ({ project, queue }: Search) => project ?? (queue && "");
const isOpen = (search: Search) => panels.some((key) => search[key] !== undefined);
const same = (a: Search, b: Search, keys: ReadonlyArray<keyof Search>) => keys.every((key) => a[key] === b[key]);

// One for the page, so moves made together by several filters and panels stay one step.
let pending: Move | null = null;
// J and K close one panel and open the next in one step, which then takes its place.
let swaps = false;

/** What the address names for the views, and the one way to change it. */
export function useNavigation() {
  const router = useRouter();
  const pathname = useRouterState({ select: (state) => state.location.pathname });
  const search = useRouterState({ select: (state): Search => state.location.search });
  const page = pageAt(pathname);

  // setTraceId("x") followed by open("Traces") is one step in the history, so Back undoes both.
  const move = useCallback(
    function move(change: Move) {
      if (waits(() => move(change))) {
        return;
      }
      if (pending) {
        const closed = pending;
        swaps ||= panels.some((key) => closed[key] === null) && panels.some((key) => change[key]);
        Object.assign(pending, change);
        return;
      }
      pending = { ...change };
      queueMicrotask(() => {
        const wanted = pending ?? {};
        const swapped = swaps;
        pending = null;
        swaps = false;
        const { pathname, search, state } = router.state.location;
        const from = pageAt(pathname);
        const page = wanted.page ?? from;
        const kept: Search = page === from ? search : {};
        const pick = (key: keyof Search, allowed: boolean) => {
          const value = wanted[key];
          return allowed ? (value === undefined ? kept[key] : (value ?? undefined)) : undefined;
        };
        const picked: Search = {
          job: pick("job", true),
          machine: pick("machine", true),
          session: pick("session", page === "Traces"),
          project: pick("project", page === "Forge"),
          queue: pick("queue", page === "Forge"),
        };
        // The newest panel comes last in the address, so a reload stacks the panels as they were opened.
        const isNew = (key: Panel) => picked[key] !== search[key];
        const order = [...panels].sort((a, b) => Number(isNew(a)) - Number(isNew(b)) || places(search, a) - places(search, b));
        const queue = queueOf(picked);
        const keepsQueue = queue !== undefined && queue === queueOf(kept);
        const shown = [
          ...filters.map((key) => [key, pick(key, keepsQueue || !ofQueue.includes(key))]),
          ...order.map((key) => [key, picked[key]]),
        ];
        const next: Search = Object.fromEntries(shown.filter(([, value]) => value !== undefined));
        // What a window leads to takes the place of its own entry.
        const over = !!state.window;
        if (page !== from) {
          void router.navigate({ to: paths[page], search: next, replace: over, state: { entered: isOpen(next) } });
          return;
        }
        if (same(next, search, searchKeys)) {
          if (over && !useSession.getState().panel) {
            goBack(router.history);
          }
          return;
        }
        if (state.entered && !wanted.page && !isOpen(next)) {
          goBack(router.history, (state.under?.length ?? 0) + 1 + Number(over));
          return;
        }
        // A dialog opened here closes by going back to the entry it was opened from, so Back never reopens it.
        // One that came with the address has no such entry and is replaced, which keeps a pasted link in the app.
        const under = state.under ?? [];
        const moved = !same(next, search, panels);
        const below = !moved ? -1 : under.findLastIndex((entry) => same(entry, next, panels));
        if (below >= 0) {
          goBack(router.history, under.length - below + Number(over));
          return;
        }
        // Another tab of the open queue is still the same panel.
        const opens = !swapped && panels.some(
          (key) => next[key] !== undefined && next[key] !== search[key] && !(key === "queue" && (search.queue || search.project)),
        );
        void router.navigate({
          to: paths[page],
          search: next,
          replace: !opens || over,
          resetScroll: false,
          // One for each entry on top of the view, and one that took the place of a window lies on what the window lay on.
          state: { under: opens || over ? [...under, search] : under, entered: state.entered && isOpen(next) },
        });
      });
    },
    [router],
  );

  return {
    traceId: page === "Traces" ? (search.session ?? null) : null,
    project: page === "Forge" ? (search.project ?? null) : null,
    queue: page === "Forge" ? (search.queue ?? null) : null,
    move,
  };
}

/** Gives the open window an entry in the history, so Back does what Escape does, wherever the page was opened from. */
export function useBackCloses(panel: string | null) {
  const router = useRouter();
  const { move } = useNavigation();
  const inHistory = useRouterState({ select: (state) => !!state.location.state.window });
  const had = useRef(false);
  useEffect(() => {
    if (panel && !inHistory) {
      if (had.current) {
        askToClose(topDialog());
      }
      // A window can ask before it closes, and then it is still there.
      if (useSession.getState().panel) {
        const { href, state } = router.state.location;
        void router.navigate({ href, state: { under: state.under, window: true, entered: state.entered }, resetScroll: false });
      }
    } else if (!panel && inHistory) {
      move({});
    }
    if (!inHistory) {
      arrived();
    }
    had.current = !!panel && inHistory;
  }, [panel, inHistory, router, move]);
}

/**
 * useState for a filter, a sort order or a tab of a view. The address names every choice but the first, so a link and
 * a bookmark show the same list. This browser tab also remembers it for the next visit under `key`.
 */
export function useFilter<T extends string>(
  param: Filter,
  key: string,
  initial: T,
  accepts: (value: unknown) => value is T,
): [T, (value: T) => void] {
  const router = useRouter();
  const { move } = useNavigation();
  const [home] = useState(() => pageAt(router.state.location.pathname));
  const named = useRouterState({ select: (state): string | undefined => state.location.search[param] });
  const [kept, keep] = usePreference(key, initial, accepts);
  const linked = accepts(named) ? named : undefined;
  // Only a new address is news here. A choice made in the view is stored and sent to the address together.
  const follow = useEffectEvent(() => {
    // The address moves on before the view it leaves is gone. What it names then belongs to the next view.
    if (pageAt(router.state.location.pathname) !== home) {
      return;
    }
    if (linked !== undefined) {
      keep(linked);
    } else if (kept !== initial) {
      move({ [param]: kept });
    }
  });
  useEffect(() => follow(), [linked, key]);
  return [
    linked ?? kept,
    (value) => {
      keep(value);
      move({ [param]: value === initial ? null : value });
    },
  ];
}
