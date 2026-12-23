import { Schema } from "effect";
import { commit, label, list, name, nonnegative, percent, record, uuid } from "./core.ts";

export const inventory = list(
  record({
    agent: label,
    instructions: Schema.NullOr(commit),
    skills: list(record({ name: label, hash: commit })).check(Schema.isMaxLength(2500)),
  }),
);
export type Inventory = typeof inventory.Type;

export const sample = record({
  os: Schema.Literals(["linux", "mac", "windows"]),
  system: label,
  arch: label,
  chip: label,
  cores: Schema.Int.check(Schema.isGreaterThan(0)),
  cpu: Schema.NullOr(percent),
  memory: nonnegative,
  ram: percent,
  gpu: Schema.NullOr(percent),
  gpuFan: Schema.optional(Schema.NullOr(percent)),
  cpuTemp: Schema.NullOr(Schema.Finite),
  gpuTemp: Schema.NullOr(Schema.Finite),
  power: Schema.NullOr(label),
  battery: Schema.NullOr(Schema.Boolean),
  read: Schema.NullOr(nonnegative),
  write: Schema.NullOr(nonnegative),
  received: Schema.NullOr(nonnegative),
  sent: Schema.NullOr(nonnegative),
  volume: label,
  free: nonnegative,
  total: Schema.Finite.check(Schema.isGreaterThan(0)),
  rebootRequired: Schema.optional(Schema.Boolean),
}).check(Schema.makeFilter((value) => value.free <= value.total || "Free space exceeds capacity"));
export type Sample = typeof sample.Type;

const digest = Schema.String.check(Schema.isMinLength(1), Schema.isMaxLength(64));

export const offer = record({
  project: name,
  task: name,
  head: commit,
  timeout: Schema.Int.check(Schema.isBetween({ minimum: 1, maximum: 86_400 })),
  fetch: Schema.optional(Schema.Boolean),
});
export const heartbeat = record({
  workerVersion: Schema.optional(label),
  slots: Schema.Int.check(Schema.isBetween({ minimum: 1, maximum: 64 })),
  reserve: nonnegative,
  onBattery: Schema.Boolean,
  offers: list(offer).check(Schema.isMaxLength(256)),
  active: list(uuid).check(Schema.isMaxLength(64)),
  sample,
  inventory: Schema.optional(inventory),
  inventoryError: Schema.optional(Schema.String.check(Schema.isMaxLength(512))),
  inventoryDigest: Schema.optional(digest),
  configHead: Schema.optional(Schema.NullOr(commit)),
  turnstashId: Schema.optional(uuid),
});
export type Heartbeat = typeof heartbeat.Type;
export const workerReply = record({
  cancel: list(uuid),
  reserved: Schema.Boolean,
  queued: Schema.optional(Schema.Boolean),
  inventoryDigest: Schema.optional(digest),
  claimWait: Schema.optional(Schema.Int.check(Schema.isBetween({ minimum: 1, maximum: 20 }))),
});

export function held(info: Heartbeat) {
  if (info.sample.free < info.reserve) {
    return "Below disk reserve";
  }
  return !info.onBattery && info.sample.battery === true ? "Reserved on battery" : null;
}
