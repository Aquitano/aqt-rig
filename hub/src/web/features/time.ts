import { absent } from "../../domain/fleet";

// Every time and date on the page goes through here, in the browser's locale and time zone. A date a service sent
// that does not parse shows as missing instead of throwing during render.
const formatter = (options: Intl.DateTimeFormatOptions) => {
  const format = new Intl.DateTimeFormat(undefined, options);
  return (at: number) => (Number.isFinite(at) ? format.format(at) : absent);
};

/** The time of day to the second, such as 20:31:06. */
export const clock = formatter({ hour: "2-digit", minute: "2-digit", second: "2-digit" });
/** The time of day to the minute. */
export const minuteOf = formatter({ hour: "2-digit", minute: "2-digit" });
const dayAndTime = formatter({ month: "short", day: "numeric", hour: "2-digit", minute: "2-digit" });
/** The time of day, with the date when it is not today's. */
export const momentOf = (at: number) =>
  new Date(at).toDateString() === new Date().toDateString() ? minuteOf(at) : dayAndTime(at);
/** A date and time, such as 19 Dec 2026, 20:31. */
export const stamp = formatter({ dateStyle: "medium", timeStyle: "short" });
// A calendar day carries no time zone, so it is read and written in UTC to stay the same day everywhere.
const dayOf = formatter({ month: "short", day: "numeric", timeZone: "UTC" });
/** A calendar day such as 2026-12-06, written the way the browser's locale writes it. */
export const day = (date: string) => dayOf(Date.parse(`${date}T00:00:00Z`));

/** How long something took, such as 42s, 3m 12s, 15m, 2h 5m or 9d 3h. */
export function span(ms: number) {
  const seconds = Math.max(0, Math.round(ms / 1000));
  if (seconds < 60) {
    return `${seconds}s`;
  }
  if (seconds < 3600) {
    return seconds % 60 ? `${Math.floor(seconds / 60)}m ${seconds % 60}s` : `${seconds / 60}m`;
  }
  if (seconds >= 48 * 3600) {
    const hours = Math.floor(seconds / 3600);
    return `${Math.floor(hours / 24)}d${hours % 24 ? ` ${hours % 24}h` : ""}`;
  }
  const minutes = Math.floor(seconds / 60) % 60;
  return `${Math.floor(seconds / 3600)}h${minutes ? ` ${minutes}m` : ""}`;
}

/** How long something ran from `start` to `end`. Something that never started has no duration. */
export const elapsed = (start: number | null, end: number) => (start === null ? absent : span(end - start));
