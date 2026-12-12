import { z } from "zod";
import type { Status } from "../../internal/rigts/status.ts";

export type { Status };
export type Report =
  | Status
  | {
      schema_version: number;
      machine: Pick<Status["machine"], "id" | "aqt_rig_version">;
      error: string;
    };
export const name = z.string().regex(/^[A-Za-z0-9_-][A-Za-z0-9._-]{0,63}$/);
export const commit = z.string().regex(/^(?:[0-9a-f]{40}|[0-9a-f]{64})$/);
const label = z.string().trim().min(1).max(200);
const percent = z.number().min(0).max(100);
const nonnegative = z.number().nonnegative();
export const events = z.enum(["init", "sync", "apply", "upgrade"]);
export const sources = z.enum(["scheduled", "manual"]);

export const inventory = z.array(
  z.object({
    agent: label,
    instructions: commit.nullable(),
    skills: z.array(z.object({ name: label, hash: commit })).max(2500),
  }),
);
export type Inventory = z.infer<typeof inventory>;

export const sample = z
  .object({
    os: z.enum(["linux", "mac", "windows"]),
    system: label,
    arch: label,
    chip: label,
    cores: z.int().positive(),
    cpu: percent.nullable(),
    memory: nonnegative,
    ram: percent,
    gpu: percent.nullable(),
    gpuFan: percent.nullish(),
    cpuTemp: z.number().nullable(),
    gpuTemp: z.number().nullable(),
    power: label.nullable(),
    battery: z.boolean().nullable(),
    read: nonnegative.nullable(),
    write: nonnegative.nullable(),
    received: nonnegative.nullable(),
    sent: nonnegative.nullable(),
    volume: label,
    free: nonnegative,
    total: z.number().positive(),
  })
  .refine((value) => value.free <= value.total, "Free space exceeds capacity");
export type Sample = z.infer<typeof sample>;

export const offer = z.object({
  project: name,
  task: name,
  head: commit,
  timeout: z.int().min(1).max(86400),
  fetch: z.boolean().optional(),
});
export const heartbeat = z.object({
  slots: z.int().min(1).max(64),
  reserve: nonnegative,
  onBattery: z.boolean(),
  offers: z.array(offer).max(256),
  active: z.array(z.uuid()).max(64),
  sample,
  inventory: inventory.optional(),
  inventoryError: z.string().max(512).optional(),
  configHead: commit.nullish(),
  turnstashId: z.uuid().optional(),
});
export type Heartbeat = z.infer<typeof heartbeat>;
export const workerReply = z.object({ cancel: z.array(z.uuid()), reserved: z.boolean() });

export const maxPatch = 4 * 1024 * 1024;
export const submission = z
  .object({
    project: name,
    task: name,
    commit,
    patch: z.base64().max(4 * Math.ceil(maxPatch / 3)).default(""),
    pin: name.optional(),
  })
  .strict();
export const assignment = submission.extend({ id: z.uuid() });
export type Submission = z.infer<typeof submission>;
export type Assignment = z.infer<typeof assignment>;
export const completion = z
  .object({
    state: z.enum(["succeeded", "failed", "cancelled", "timed-out"]),
    exitCode: z.int().min(-2147483648).max(4294967295),
    error: z.string().max(4096).nullable(),
  })
  .refine((r) => (r.state === "succeeded") === (r.exitCode === 0));
export type Completion = z.infer<typeof completion>;
export const job = submission.omit({ patch: true }).extend({
  id: z.uuid(),
  pin: name.nullable(),
  worker: name.nullable(),
  state: z.enum([
    "queued",
    "running",
    "publishing",
    "cancelling",
    "cancelled",
    "succeeded",
    "failed",
    "timed-out",
    "lost",
  ]),
  created: z.number(),
  started: z.number().nullable(),
  finished: z.number().nullable(),
  exitCode: z.int().nullable(),
  error: z.string().nullable(),
  bytes: z.number(),
});
export type Job = z.infer<typeof job>;
export const jobDetail = job.extend({ log: z.string() });
export type JobDetail = z.infer<typeof jobDetail>;

export type ReportEvent = {
  at: number;
  event: z.infer<typeof events>;
  source: z.infer<typeof sources>;
  verdict: Status["health"]["verdict"];
  summary: string;
  head: string;
};
export type Host = {
  id: string;
  reserved: boolean;
  seen: number | null;
  info: Heartbeat | null;
  observed: number | null;
  history: ReportEvent[];
  report: Report | null;
  interval: number;
  readings: { at: number; read: number | null; write: number | null; busy: number }[];
};
export type HubData = {
  at: number;
  hosts: Host[];
  jobs: Job[];
  config: boolean;
  submitters: string[];
};
export const staleAfter = 45_000;
export const minute = 60_000;
export const maxLog = 512 * 1024;

export function held(info: Heartbeat) {
  if (info.sample.free < info.reserve) return "Below disk reserve";
  if (!info.onBattery && info.sample.battery === true) return "Reserved on battery";
  return null;
}
