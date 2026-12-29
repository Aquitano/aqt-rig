import { Effect, Schema, SchemaTransformation } from "effect";
import { commit, count, list, machineId, name, record, strict, uuid } from "./core.ts";

export const maxPatch = 4 * 1024 * 1024;
export const maxLog = 512 * 1024;

const target = { project: name, task: name, commit };
const patch = Schema.String.check(Schema.isBase64(), Schema.isMaxLength(4 * Math.ceil(maxPatch / 3))).pipe(
  Schema.withDecodingDefault(Effect.succeed("")),
);
const request = { ...target, patch, pin: Schema.optional(machineId) };

export const submission = strict(record({ ...request, replaces: Schema.optional(uuid) }));
export const assignment = record({ ...request, id: uuid });
export type Submission = typeof submission.Type;
export type Assignment = typeof assignment.Type;

const link = { conversationId: Schema.NullOr(uuid) };
export const linkJob = strict(record(link));
export const jobTrace = record({ ...link, url: Schema.optional(Schema.String) });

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
export const jobDetail = record({
  ...jobFields,
  log: Schema.String,
  // Offsets in UTF-16 code units of the job's whole output. A logStart past the requested offset means trimmed output.
  logStart: Schema.optional(count),
  logEnd: Schema.optional(count),
});
export type JobDetail = typeof jobDetail.Type;
export const jobPage = record({ jobs: list(job), nextCursor: Schema.NullOr(Schema.String) });
export type JobPage = typeof jobPage.Type;

export const jobSections = ["All", "Running", "Queued", "Publishing", "Finished", "Failed"] as const;
export const jobQuery = record({
  section: Schema.Literals(jobSections).pipe(Schema.withDecodingDefault(Effect.succeed("All" as const))),
  project: Schema.optional(name),
  cursor: Schema.optional(Schema.String.check(Schema.isPattern(/^\d{1,16}-\d{1,16}$/))),
  limit: Schema.optional(
    Schema.String.check(Schema.isPattern(/^\d{1,3}$/)).pipe(
      Schema.decodeTo(
        Schema.Int.check(Schema.isBetween({ minimum: 1, maximum: 300 })),
        SchemaTransformation.numberFromString,
      ),
    ),
  ),
});
export type JobQuery = typeof jobQuery.Type;

const offset = count.check(Schema.isLessThanOrEqualTo(Number.MAX_SAFE_INTEGER));
/** The output a job reply carries: what ends after the `logEnd` of an earlier reply, or all of it. */
export const logQuery = record({
  after: Schema.optional(
    Schema.String.check(Schema.isPattern(/^\d{1,16}$/)).pipe(
      Schema.decodeTo(offset, SchemaTransformation.numberFromString),
    ),
  ),
});
