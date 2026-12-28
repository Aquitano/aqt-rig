import { useCallback, useEffect, useSyncExternalStore, type Dispatch, type SetStateAction } from "react";

type Area = "sessionStorage" | "localStorage";
type Accepts<T> = (value: unknown) => value is T;

const prefix = "rig-hub:";
const values = new Map<string, unknown>();
const listeners = new Map<string, Set<() => void>>();

// A page opened from a file or in a locked-down browser may refuse storage. The value then lasts until the tab closes.
function load<T>(area: Area, key: string, initial: T, accepts: Accepts<T>): T {
  try {
    const text = window[area].getItem(prefix + key);
    const saved: unknown = text === null ? undefined : JSON.parse(text);
    return accepts(saved) ? saved : initial;
  } catch {
    return initial;
  }
}

function save(area: Area, key: string, value: unknown) {
  try {
    window[area].setItem(prefix + key, JSON.stringify(value));
  } catch {
    return;
  }
}

function store(area: Area, key: string, value: unknown) {
  const id = `${area}/${key}`;
  values.set(id, value);
  save(area, key, value);
  listeners.get(id)?.forEach((listener) => listener());
}

// Another tab changed a choice that every tab shares, such as the theme.
window.addEventListener("storage", ({ key, storageArea }) => {
  if (key?.startsWith(prefix) && storageArea === window.localStorage) {
    const id = `localStorage/${key.slice(prefix.length)}`;
    values.delete(id);
    listeners.get(id)?.forEach((listener) => listener());
  }
});

function sameKind<T>(value: unknown, initial: T): value is T {
  if (initial === null || typeof initial !== "object") {
    return typeof value === typeof initial;
  }
  return typeof value === "object" && value !== null && Array.isArray(value) === Array.isArray(initial);
}

// The first initial value for a key stands for its lifetime, as with useState.
function read<T>(area: Area, key: string, initial: T, accepts: Accepts<T>): T {
  const id = `${area}/${key}`;
  if (!values.has(id)) {
    values.set(id, load(area, key, initial, accepts));
  }
  const value = values.get(id);
  return accepts(value) ? value : initial;
}

function useStored<T>(area: Area, key: string, initial: T, accepts: Accepts<T>): [T, Dispatch<SetStateAction<T>>] {
  const id = `${area}/${key}`;
  const current = () => read(area, key, initial, accepts);
  const value = useSyncExternalStore(
    useCallback(
      (listener) => {
        const set = listeners.get(id) ?? new Set();
        listeners.set(id, set.add(listener));
        return () => void set.delete(listener);
      },
      [id],
    ),
    current,
  );
  return [
    value,
    (next) => {
      const previous = current();
      const value = typeof next === "function" ? (next as (previous: T) => T)(previous) : next;
      if (!Object.is(value, previous)) {
        store(area, key, value);
      }
    },
  ];
}

/**
 * useState for a choice such as which machine a chart shows. A filter that a link should carry uses useFilter. The value belongs to this browser tab: it survives a move
 * to another view and back, and a reload, and it never leaves the browser. Not for tokens or anything the hub sent.
 */
export function usePreference<T>(
  key: string,
  initial: T,
  accepts: Accepts<T> = (value): value is T => sameKind(value, initial),
) {
  return useStored("sessionStorage", key, initial, accepts);
}

/** Reads a usePreference value outside a view. */
export const getPreference = <T>(key: string, initial: T) =>
  read("sessionStorage", key, initial, (value): value is T => sameKind(value, initial));

/** Sets a usePreference value from outside a view, such as a redirect that opens the view on one of its tabs. */
export const setPreference = (key: string, value: unknown) => store("sessionStorage", key, value);

/** Drops a choice once its view is gone. The next view, or the next visit, starts with everything and shows it. */
export const useForgotten = (key: string, initial: unknown = "") => useEffect(() => () => setPreference(key, initial), [key, initial]);

const isList = (value: unknown): value is ReadonlyArray<string> =>
  Array.isArray(value) && value.every((item) => typeof item === "string");
const dismissed = "dismissed-jobs";
/** What stands for a project that waits for approval on a machine, once somebody ignored it. */
export const offerOf = (machine: string, project: string) => `offer ${machine} ${project}`;
const nothing: ReadonlyArray<string> = [];

/** The failed jobs and offered projects somebody took off Needs attention in this browser, in any tab. */
export const useDismissed = () => useStored("localStorage", dismissed, nothing, isList)[0];

export function dismiss(id: string, off = true) {
  const others = read("localStorage", dismissed, nothing, isList).filter((other) => other !== id);
  store("localStorage", dismissed, off ? [id, ...others].slice(0, 1000) : others);
}

const isCollapsed = "sidebar-collapsed";
const isBoolean = (value: unknown): value is boolean => typeof value === "boolean";

/** Whether the sidebar shows only its icons. This browser remembers it. */
export const useCollapsed = () => useStored("localStorage", isCollapsed, false, isBoolean)[0];
export const toggleSidebar = () => store("localStorage", isCollapsed, !read("localStorage", isCollapsed, false, isBoolean));

export type Theme = "dark" | "light";
const isPicked = (value: unknown): value is Theme | null => value === "dark" || value === "light" || value === null;

const lightSystem = () => window.matchMedia("(prefers-color-scheme: light)");
const watchSystem = (listener: () => void) => {
  const query = lightSystem();
  query.addEventListener("change", listener);
  return () => query.removeEventListener("change", listener);
};
const systemTheme = (): Theme => (lightSystem().matches ? "light" : "dark");

/** The one choice that outlives the tab. Until the operator picks a theme, it follows the system. */
export function useTheme(): [Theme, (theme: Theme | null) => void, picked: Theme | null] {
  const [picked, pick] = useStored<Theme | null>("localStorage", "theme", null, isPicked);
  const system = useSyncExternalStore(watchSystem, systemTheme);
  return [picked ?? system, pick, picked];
}
