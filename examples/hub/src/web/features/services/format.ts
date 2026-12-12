import type { SessionList, Traffic } from "../../../contract";

export type Session = SessionList["sessions"][number];

export const usd = (n: number) => n.toLocaleString("en-US", { style: "currency", currency: "USD" });
export const ms = (n: number | null) =>
  n === null ? "N/A" : n < 1000 ? `${n} ms` : `${(n / 1000).toFixed(2)} s`;
export const success = (t: Pick<Traffic, "failed" | "count">) =>
  t.count ? `${((100 * (t.count - t.failed)) / t.count).toFixed(1)}%` : "N/A";

export function duration(s: Session) {
  const seconds = Math.max(0, Math.round((Date.parse(s.endedAt) - Date.parse(s.startedAt)) / 1000));
  return seconds < 60
    ? `${seconds}s`
    : seconds < 3600
      ? `${Math.floor(seconds / 60)}m ${seconds % 60}s`
      : `${Math.floor(seconds / 3600)}h ${Math.floor(seconds / 60) % 60}m`;
}

export const oneOf =
  <const T extends string>(choices: readonly T[]) =>
  (value: unknown): value is T =>
    choices.some((choice) => choice === value);
