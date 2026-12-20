import { useSyncExternalStore } from "react";

const listeners = new Set<() => void>();
let current = Date.now();
let timer: number | undefined;

function tick() {
  current = Date.now();
  listeners.forEach((listener) => listener());
}

// The clock runs only while something on a visible page reads it.
function pace() {
  const wanted = listeners.size > 0 && !document.hidden;
  if (wanted && timer === undefined) {
    timer = window.setInterval(tick, 1000);
    if (Date.now() - current >= 1000) {
      tick();
    }
  } else if (!wanted && timer !== undefined) {
    window.clearInterval(timer);
    timer = undefined;
  }
}

document.addEventListener("visibilitychange", pace);

function subscribe(listener: () => void) {
  listeners.add(listener);
  pace();
  return () => {
    listeners.delete(listener);
    pace();
  };
}

const still = () => () => {};

/** The wall clock, once a second while `running`. Call it in the smallest component that shows a running time. */
export function useNow(running = true) {
  return useSyncExternalStore(running ? subscribe : still, () => current);
}
