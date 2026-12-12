import type { BadgeChoice } from "../contract";

export { machineIdPattern as rigId } from "../contract/core.ts";

export const sigils = [
  "Peak",
  "Tide",
  "Pine",
  "Dome",
  "Flare",
  "Hex",
  "Crescent",
  "Grid",
  "Diamond",
  "Steps",
] as const;
export type Sigil = (typeof sigils)[number];

export const colors = [
  { name: "Orange", value: "#fc9164" },
  { name: "Sky", value: "#76c6ec" },
  { name: "Green", value: "#91d99b" },
  { name: "Violet", value: "#b69df0" },
  { name: "Coral", value: "#f68487" },
  { name: "Gold", value: "#e6c15a" },
  { name: "Teal", value: "#5fcfc0" },
  { name: "Pink", value: "#ee9ad2" },
  { name: "Lime", value: "#c3d669" },
  { name: "Slate", value: "#a9b6c6" },
] as const;

/** FNV-1a over the UTF-16 units, then the murmur3 finalizer so the low digits spread evenly. */
export function hash(id: string) {
  let h = 0x811c9dc5;
  for (let i = 0; i < id.length; i++) h = Math.imul(h ^ id.charCodeAt(i), 0x01000193);
  h ^= h >>> 16;
  h = Math.imul(h, 0x85ebca6b);
  h ^= h >>> 13;
  h = Math.imul(h, 0xc2b2ae35);
  h ^= h >>> 16;
  return h >>> 0;
}

export function autoBadge(id: string): BadgeChoice {
  const h = hash(id);
  return { icon: h % sigils.length, color: Math.floor(h / sigils.length) % colors.length };
}

const within = (n: number, size: number) => Number.isInteger(n) && n >= 0 && n < size;

export function badgeOf(id: string, choice?: BadgeChoice | null): BadgeChoice {
  return choice && within(choice.icon, sigils.length) && within(choice.color, colors.length)
    ? { icon: choice.icon, color: choice.color }
    : autoBadge(id);
}

export const sameBadge = (a: BadgeChoice, b: BadgeChoice) => a.icon === b.icon && a.color === b.color;
