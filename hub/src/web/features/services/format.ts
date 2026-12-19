import type { SessionList, Traffic } from "../../../contract";
import { absent } from "../../../domain/fleet";
import { failingOften } from "../../../domain/traffic";
import { span } from "../time";

export type Session = SessionList["sessions"][number];

export const usd = (n: number) => n.toLocaleString("en-US", { style: "currency", currency: "USD" });
export const ms = (n: number | null) =>
  n === null ? absent : n < 1000 ? `${n} ms` : `${(n / 1000).toFixed(2)} s`;
export const success = (t: Pick<Traffic, "failed" | "count">) =>
  t.count ? `${((100 * (t.count - t.failed)) / t.count).toFixed(1)}%` : absent;
export const successTone = (t: Pick<Traffic, "failed" | "count">) => (failingOften(t) ? "amber" : "green");

export const duration = (s: Session) => span(Date.parse(s.endedAt) - Date.parse(s.startedAt));
