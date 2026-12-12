import { useCallback, useSyncExternalStore, type Dispatch, type SetStateAction } from "react";

const prefix = "rig-hub:";
const values = new Map<string, unknown>();
const listeners = new Map<string, Set<() => void>>();

// A page opened from a file or in a locked-down browser may refuse storage. The preference then lasts until the tab closes.
function stored(area: "sessionStorage" | "localStorage", key: string): unknown {
  try {
    const text = window[area].getItem(prefix + key);
    return text === null ? undefined : JSON.parse(text);
  } catch {
    return undefined;
  }
}

function store(area: "sessionStorage" | "localStorage", key: string, value: unknown) {
  try {
    window[area].setItem(prefix + key, JSON.stringify(value));
  } catch {
    return;
  }
}

function sameKind<T>(value: unknown, initial: T): value is T {
  if (initial === null || typeof initial !== "object") return typeof value === typeof initial;
  return typeof value === "object" && value !== null && Array.isArray(value) === Array.isArray(initial);
}

function read<T>(key: string, initial: T, accepts: (value: unknown) => value is T): T {
  if (!values.has(key)) {
    const saved = stored("sessionStorage", key);
    values.set(key, accepts(saved) ? saved : initial);
  }
  const value = values.get(key);
  return accepts(value) ? value : initial;
}

function subscribe(key: string, listener: () => void) {
  const set = listeners.get(key) ?? new Set();
  listeners.set(key, set.add(listener));
  return () => void set.delete(listener);
}

/**
 * useState for a filter, a sort order or a tab choice. The value belongs to this browser tab: it survives a move
 * to another view and back, and a reload, and it never leaves the browser. Not for tokens or anything the hub sent.
 */
export function usePreference<T>(
  key: string,
  initial: T,
  accepts: (value: unknown) => value is T = (value): value is T => sameKind(value, initial),
): [T, Dispatch<SetStateAction<T>>] {
  const value = useSyncExternalStore(
    useCallback((listener) => subscribe(key, listener), [key]),
    () => read(key, initial, accepts),
  );
  const set = useCallback<Dispatch<SetStateAction<T>>>(
    (next) => {
      const previous = read(key, initial, accepts);
      const value = typeof next === "function" ? (next as (previous: T) => T)(previous) : next;
      if (Object.is(value, previous)) return;
      values.set(key, value);
      store("sessionStorage", key, value);
      listeners.get(key)?.forEach((listener) => listener());
    },
    // The first initial value and check for a key stand for its lifetime, as with useState.
    [key],
  );
  return [value, set];
}

export type Theme = "dark" | "light";
const isTheme = (value: unknown): value is Theme => value === "dark" || value === "light";
let theme: Theme | undefined;
const themeListeners = new Set<() => void>();

function currentTheme(): Theme {
  if (!theme) {
    const saved = stored("localStorage", "theme");
    theme = isTheme(saved) ? saved : "dark";
  }
  return theme;
}

export function useTheme(): [Theme, (next: Theme) => void] {
  const value = useSyncExternalStore((listener) => {
    themeListeners.add(listener);
    return () => void themeListeners.delete(listener);
  }, currentTheme);
  return [
    value,
    (next) => {
      theme = next;
      store("localStorage", "theme", next);
      themeListeners.forEach((listener) => listener());
    },
  ];
}
