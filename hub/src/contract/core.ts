import { Schema, SchemaTransformation, Struct } from "effect";

export const record = <const Fields extends Schema.Struct.Fields>(fields: Fields) =>
  Schema.Struct(Struct.map(fields, Schema.mutableKey));
export const list = <S extends Schema.Constraint>(item: S) => Schema.mutable(Schema.Array(item));

// Parse options cannot be attached to a schema, so a strict request rejects unknown keys before its fields decode.
export const strict = <S extends Schema.Struct<Schema.Struct.Fields>>(schema: S) =>
  Schema.Record(Schema.String, Schema.Unknown)
    .check(
      Schema.makeFilter((input) => {
        const extra = Object.keys(input).find((key) => !Object.hasOwn(schema.fields, key));
        return extra === undefined ? undefined : { path: [extra], issue: "Unexpected field" };
      }),
    )
    .pipe(Schema.decodeTo(schema, SchemaTransformation.passthrough({ strict: false })));

export const name = Schema.String.check(Schema.isPattern(/^[A-Za-z0-9_-][A-Za-z0-9._-]{0,63}$/));
// Rig's own rule for a machine ID (crates/rig-config/src/machine.rs). The hyphen stays outside the class so the source is
// also a valid HTML pattern attribute, which the browser compiles with the v flag.
export const machineIdPattern = /^(?:[A-Za-z0-9._]|-){1,64}$/;
export const machineId = Schema.String.check(Schema.isPattern(machineIdPattern));
export const commit = Schema.String.check(Schema.isPattern(/^(?:[0-9a-f]{40}|[0-9a-f]{64})$/));
export const uuid = Schema.String.check(Schema.isUUID());
export const label = Schema.Trim.check(Schema.isMinLength(1), Schema.isMaxLength(200));
export const percent = Schema.Finite.check(Schema.isBetween({ minimum: 0, maximum: 100 }));
export const nonnegative = Schema.Finite.check(Schema.isGreaterThanOrEqualTo(0));
export const count = Schema.Int.check(Schema.isGreaterThanOrEqualTo(0));

export const staleAfter = 45_000;
export const minute = 60_000;
