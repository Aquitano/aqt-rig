import { useRouter, useRouterState } from "@tanstack/react-router";
import { useCallback, useRef } from "react";
import { pageAt, paths, type Page } from "./mode";

export type Search = { job?: string; machine?: string; session?: string; project?: string };
export type Move = {
  page?: Page;
  job?: string | null;
  machine?: string | null;
  session?: string | null;
  project?: string | null;
};

declare module "@tanstack/history" {
  interface HistoryState {
    /** What each entry opened from this view showed, oldest first, so closing a dialog goes back to it. */
    under?: Array<Search>;
  }
}

const keys = ["job", "machine", "session", "project"] as const;
const places = (search: Search, key: keyof Search) => Object.keys(search).indexOf(key);
const same = (a: Search, b: Search) => keys.every((key) => a[key] === b[key]);

/** What the address names for the views, and the one way to change it. */
export function useNavigation() {
  const router = useRouter();
  const pathname = useRouterState({ select: (state) => state.location.pathname });
  const search = useRouterState({ select: (state): Search => state.location.search });
  const page = pageAt(pathname);
  const pending = useRef<Move | null>(null);

  // setTraceId("x") followed by open("Traces") is one step in the history, so Back undoes both.
  const move = useCallback(
    (change: Move) => {
      if (pending.current) {
        Object.assign(pending.current, change);
        return;
      }
      pending.current = { ...change };
      queueMicrotask(() => {
        const wanted = pending.current ?? {};
        pending.current = null;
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
        };
        // The newest panel comes last in the address, so a reload stacks the panels as they were opened.
        const isNew = (key: keyof Search) => picked[key] !== search[key];
        const order = [...keys].sort((a, b) => Number(isNew(a)) - Number(isNew(b)) || places(search, a) - places(search, b));
        const next: Search = Object.fromEntries(order.flatMap((key) => (picked[key] === undefined ? [] : [[key, picked[key]]])));
        if (page !== from) {
          void router.navigate({ to: paths[page], search: next });
          return;
        }
        if (same(next, search)) {
          return;
        }
        // A dialog opened here closes by going back to the entry it was opened from, so Back never reopens it.
        // One that came with the address has no such entry and is replaced, which keeps a pasted link in the app.
        const under = state.under ?? [];
        const below = under.findLastIndex((entry) => same(entry, next));
        if (below >= 0) {
          router.history.go(below - under.length);
          return;
        }
        const opens = keys.some((key) => next[key] !== undefined && next[key] !== search[key]);
        void router.navigate({
          to: paths[page],
          search: next,
          replace: !opens,
          resetScroll: false,
          state: { under: opens ? [...under, search] : under },
        });
      });
    },
    [router],
  );

  return {
    traceId: page === "Traces" ? (search.session ?? null) : null,
    project: page === "Forge" ? (search.project ?? null) : null,
    move,
  };
}
