import { absent } from "../../domain/fleet";

// Every time and date on the page goes through here, in the browser's locale and time zone.

const clockFormat = new Intl.DateTimeFormat(undefined, { hour: "2-digit", minute: "2-digit", second: "2-digit" });
const minuteFormat = new Intl.DateTimeFormat(undefined, { hour: "2-digit", minute: "2-digit" });
const stampFormat = new Intl.DateTimeFormat(undefined, { dateStyle: "medium", timeStyle: "short" });
// A calendar day carries no time zone, so it is read and written in UTC to stay the same day everywhere.
const dayFormat = new Intl.DateTimeFormat(undefined, { month: "short", day: "numeric", timeZone: "UTC" });

/** The time of day to the second, such as 20:31:06. */
export const clock = (at: number) => clockFormat.format(at);
/** The time of day to the minute. */
export const minuteOf = (at: number) => minuteFormat.format(at);
/** A date and time, such as 19 Dec 2026, 20:31. */
export const stamp = (at: number) => stampFormat.format(at);
/** A calendar day such as 2026-12-06, written the way the browser's locale writes it. */
export const day = (date: string) => dayFormat.format(Date.parse(`${date}T00:00:00Z`));

/** How long something took, such as 42s, 3m 12s, 15m or 2h 5m. */
export function span(ms: number) {
  const seconds = Math.max(0, Math.round(ms / 1000));
  if (seconds < 60) {
    return `${seconds}s`;
  }
  if (seconds < 3600) {
    return seconds % 60 ? `${Math.floor(seconds / 60)}m ${seconds % 60}s` : `${seconds / 60}m`;
  }
  return `${Math.floor(seconds / 3600)}h ${Math.floor(seconds / 60) % 60}m`;
}

/** How long something ran from `start` to `end`. Something that never started has no duration. */
export const elapsed = (start: number | null, end: number) => (start === null ? absent : span(end - start));
