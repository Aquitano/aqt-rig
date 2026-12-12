import { Effect, Schema } from "effect";
import { commit, list, machineId, name, record, strict, uuid } from "./core.ts";

export const maxPatch = 4 * 1024 * 1024;
export const maxLog = 512 * 1024;

const target = { project: name, task: name, commit };
const patch = Schema.String.check(Schema.isBase64(), Schema.isMaxLength(4 * Math.ceil(maxPatch / 3))).pipe(
  Schema.withDecodingDefault(Effect.succeed("")),
);
const request = { ...target, patch, pin: Schema.optional(machineId) };

export const submission = strict(record(request));
export const assignment = record({ ...request, id: uuid });
export type Submission = typeof submission.Type;
export type Assignment = typeof assignment.Type;

export const completion = record({
  state: Schema.Literals(["succeeded", "failed", "cancelled", "timed-out"]),
  exitCode: Schema.Int.check(Schema.isBetween({ minimum: -2_147_483_648, maximum: 4_294_967_295 })),
  error: Schema.NullOr(Schema.String.check(Schema.isMaxLength(4096))),
}).check(
  Schema.makeFilter(
    (result) => (result.state === "succeeded") === (result.exitCode === 0) || "Only a succeeded job exits with 0",
  ),
);
export type Completion = typeof completion.Type;

const jobFields = {
  ...target,
  id: uuid,
  pin: Schema.NullOr(machineId),
  worker: Schema.NullOr(machineId),
  state: Schema.Literals([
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
  created: Schema.Finite,
  started: Schema.NullOr(Schema.Finite),
  finished: Schema.NullOr(Schema.Finite),
  exitCode: Schema.NullOr(Schema.Int),
  error: Schema.NullOr(Schema.String),
  bytes: Schema.Finite,
};
export const job = record(jobFields);
export type Job = typeof job.Type;
export const jobDetail = record({ ...jobFields, log: Schema.String });
export type JobDetail = typeof jobDetail.Type;
export const jobPage = record({ jobs: list(job), nextCursor: Schema.NullOr(Schema.String) });
export type JobPage = typeof jobPage.Type;

export const jobSections = ["All", "Running", "Queued", "Publishing", "Finished"] as const;
export const jobQuery = record({
  section: Schema.Literals(jobSections).pipe(Schema.withDecodingDefault(Effect.succeed("All" as const))),
  project: Schema.optional(name),
  cursor: Schema.optional(Schema.String.check(Schema.isPattern(/^\d{1,16}-\d{1,16}$/))),
});
export type JobQuery = typeof jobQuery.Type;
