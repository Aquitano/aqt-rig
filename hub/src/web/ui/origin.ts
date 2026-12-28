import { getPreference, setPreference } from "../hub";

/**
 * The entry of a list that a dialog was opened from. J and K go on from it, and closing the dialog goes back to it.
 * The entries keep the order they had then, because a list can sort by a value that moves.
 */
type Origin = { entries: ReadonlyArray<HTMLElement>; at: number; /** Found by the address. The list may still be loading, so it is read again until somebody goes on from it. */ found?: boolean; /** Gone on from after that. What loads later still comes after the others. */ grows?: boolean };

/** Everything in a view or panel that stands for one thing and opens it. */
const stops = ".row td:first-child button, .issue, .fleet-cards button, .run, .services button, .owner > summary";

export const entriesIn = (scope: Element) => [...scope.querySelectorAll<HTMLElement>(stops)].filter((entry) => entry.checkVisibility());

/** Without those that lead to another view, which open no panel. */
const listedIn = (list: Element) => entriesIn(list).filter((entry) => !entry.dataset.leaves);

const opens = (entry: HTMLElement) => entry.dataset.opens ?? entry.closest("tr")?.dataset.opens;

/** The entries of the panel or the view a dialog lies over. */
function under(dialog: Element) {
  // The document has them in order. One that opens or closes just now is not among them.
  const open = [...document.querySelectorAll("dialog[open]")];
  const at = open.indexOf(dialog);
  const panel = at < 0 ? open.at(-1) : open[at - 1];
  return entriesIn(panel ?? document.getElementById("content") ?? document.body);
}

/** Those of them that open one thing. */
const alike = (dialog: Element, id: string) => under(dialog).filter((entry) => opens(entry) === id);

// What was pressed last, until the dialog it opens takes it.
let pressed: Origin | null = null;
const origins = new WeakMap<Element, Origin>();

export function notePress(event: MouseEvent) {
  const path = event.composedPath();
  note((row) => path.includes(row));
}

/** Forgets it when nothing opened after all. */
export const forgetRow = () => void (pressed = null);

/** Notes a row whose key opens something, as a press on it would. */
export const noteRow = (row: Element) => note((other) => other === row);

function note(isPressed: (row: Element) => boolean) {
  const entry = entriesIn(document.body).find((one) => isPressed(one.closest("tr") ?? one));
  const list = entry?.closest("tbody, section, dialog");
  const entries = list ? listedIn(list) : [];
  pressed = entry && entries.includes(entry) ? { entries, at: entries.indexOf(entry) } : null;
}

/** Gives a dialog that is about to open the entry it was opened from, and that entry the focus. */
export function takeOrigin(dialog: Element) {
  if (pressed) {
    const { entries, at } = pressed;
    origins.set(dialog, pressed);
    // One thing can be listed twice. A reload then finds the entry it was opened from by its place among them.
    const own = opens(entries[at]);
    if (own) {
      setPreference(`opened:${own}`, alike(dialog, own).indexOf(entries[at]));
    }
    entries[at].focus({ preventScroll: true });
    pressed = null;
  }
}

/** The entry a dialog was opened from. One that came with the address or a reload has the entry that would open it. */
function originOf(dialog: HTMLElement): Origin | undefined {
  const known = origins.get(dialog);
  if (known?.grows) {
    const list = known.entries[known.at]?.closest("tbody, section, dialog");
    const later = list?.isConnected ? listedIn(list).filter((entry) => !known.entries.includes(entry)) : [];
    known.entries = [...known.entries, ...later];
  }
  if (known && !(known.found && known.entries[known.at]?.isConnected)) {
    return known.entries.some((entry) => entry.isConnected) ? known : undefined;
  }
  const { shows } = dialog.dataset;
  if (!shows) {
    return;
  }
  const same = alike(dialog, shows);
  const entry = same[getPreference(`opened:${shows}`, 0)] ?? same[0];
  const list = entry?.closest("tbody, section, dialog");
  if (!entry || !list) {
    return;
  }
  const listed = listedIn(list);
  const origin = { entries: listed, at: listed.indexOf(entry), found: true };
  origins.set(dialog, origin);
  return origin;
}

/** The nearest entry still listed on one side of a dialog's own. */
function near(dialog: HTMLElement, { entries, at }: Origin, by: 1 | -1) {
  // A machine can be listed twice, and a new run has a row of its own. Neither may open what is open already.
  const open = [entries[at] && opens(entries[at]), dialog.dataset.shows];
  const next = (entry: HTMLElement) => entry.isConnected && !open.includes(opens(entry) ?? "");
  return by > 0 ? entries.findIndex((entry, i) => i > at && next(entry)) : entries.findLastIndex((entry, i) => i < at && next(entry));
}

const goneOn = ({ entries, found, grows }: Origin, at: number): Origin => ({ entries, at, grows: found || grows });

/** The next dialog takes the place of the one around `inside` in its list, as a new run does of the job it repeats. */
export function keepPlace(inside: Element) {
  const dialog = inside.closest<HTMLElement>("dialog");
  const origin = dialog && originOf(dialog);
  pressed = origin ? goneOn(origin, origin.at) : null;
}

/** The row or card a dialog belongs to. One that the list has drawn anew is found by what it opens. */
export function placeOf(dialog: HTMLElement) {
  const origin = originOf(dialog);
  const own = origin?.entries[origin.at];
  const entry = own?.isConnected ? own : alike(dialog, (own && opens(own)) ?? dialog.dataset.shows ?? "").at(0);
  return entry?.closest("tr") ?? entry;
}

/** Where focus goes when a dialog closes: to its own entry, or to the next one when that left the list. */
export function heir(dialog: HTMLElement) {
  const origin = originOf(dialog);
  const own = origin?.entries[origin.at];
  return own?.isConnected ? own : origin && (origin.entries[near(dialog, origin, 1)] ?? origin.entries[near(dialog, origin, -1)]);
}

/** The place before the first list under a dialog that no entry there opens, such as a job sent from the search. */
function before(dialog: HTMLElement): Origin | undefined {
  // One whose entry left the list stays, and so does a list of jobs.
  if (origins.has(dialog) || !dialog.dataset.shows || entriesIn(dialog).length) {
    return;
  }
  const [first] = under(dialog);
  const list = first?.closest("tbody, section, dialog");
  return list ? { entries: listedIn(list), at: -1 } : undefined;
}

/** Whether J and K go on from a dialog instead of walking through it. */
export const isListed = (dialog: HTMLElement) => !!(originOf(dialog) ?? before(dialog));

/** Opens the entry before or after a dialog's own in its place. */
export function follow(dialog: HTMLElement, by: 1 | -1) {
  const origin = originOf(dialog) ?? before(dialog);
  const at = origin ? near(dialog, origin, by) : -1;
  if (origin && at >= 0) {
    // What Escape does. A panel under this one stays.
    dialog.dispatchEvent(new Event("cancel", { cancelable: true }));
    origin.entries[at].click();
    pressed = goneOn(origin, at);
  }
}
