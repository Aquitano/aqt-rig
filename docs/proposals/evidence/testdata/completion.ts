import { Schema } from "effect";
import { completion as current } from "./jobs.ts";

const error = Schema.NullOr(Schema.String.check(Schema.isMaxLength(4096)));
const nonzero = Schema.Int.check(
  Schema.isBetween({ minimum: -2147483648, maximum: 4294967295 }),
  Schema.makeFilter(n => n !== 0 || "Expected a nonzero exit code"),
).pipe(Schema.brand("NonzeroExit"));
const failure = <S extends "failed" | "cancelled" | "timed-out">(state: S) =>
  Schema.Struct({ state: Schema.tag(state), exitCode: nonzero, error });
const proposed = Schema.Union([
  Schema.Struct({ state: Schema.tag("succeeded"), exitCode: Schema.Literal(0), error }),
  failure("failed"), failure("cancelled"), failure("timed-out"),
]).pipe(Schema.toTaggedUnion("state"));

type Completion = typeof proposed.Type;
const valid: Completion = { state: "succeeded", exitCode: 0, error: null };
// @ts-expect-error Success requires zero.
const invalid: Completion = { ...valid, exitCode: 1 };
// @ts-expect-error A failed job needs a validated nonzero exit.
const invalidFailure: Completion = { state: "failed", exitCode: 0, error: null };

export const existing = Schema.decodeUnknownResult(current);
export const candidate = Schema.decodeUnknownResult(proposed);
