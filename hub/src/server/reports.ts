import { Ajv2020 } from "ajv/dist/2020.js";
import addFormats from "ajv-formats";
import schema from "../contract/report.schema.json" with { type: "json" };
import { Effect, Option, Schema, SchemaTransformation } from "effect";
import {
  events,
  release,
  reportSource,
  schemaVersion,
  type Report,
  type ReportEvent,
  type ReportRejection,
} from "../contract/index.ts";

const ajv = new Ajv2020({ ownProperties: true });
addFormats(ajv);
export const validReport = ajv.compile<Report>(schema);
export const reportSchema = schema.$defs.Status.properties.schema_version.const;

type Rejection = Omit<ReportRejection, "at">;

const summaryLength = 300;
const brief = (text: string) => (text.length > summaryLength ? `${text.slice(0, summaryLength - 1)}…` : text);

// A rejected body is untrusted, so only a value its schema proves safe to show survives, and the rest reads as absent.
const shown = <S extends Schema.Constraint>(field: S) =>
  Schema.optionalKey(Schema.catchDecoding<S>(() => Effect.succeedNone)(field));
// The text of aqt-rig --version (internal/cli.Describe): the release, then maybe its commit and build or commit time.
const described = Schema.String.check(
  Schema.isPattern(
    /^\S+(?: \((?:commit [0-9a-f]{7,40}(?: with local changes)?(?:, (?:built|committed) [\dTZ:.+-]{10,35})?|(?:built|committed) [\dTZ:.+-]{10,35})\))?$/,
  ),
).pipe(
  Schema.decodeTo(
    release,
    SchemaTransformation.transform({ decode: (text) => text.split(" ", 1)[0], encode: (plain) => plain }),
  ),
);
const sent = Schema.decodeUnknownOption(
  Schema.Struct({
    schema_version: shown(schemaVersion),
    machine: shown(Schema.Struct({ id: Schema.String, aqt_rig_version: shown(described) })),
  }),
);

export function rejection(data: unknown, id: string, valid: { headers: boolean; body: boolean }): Rejection {
  const sender = Option.getOrUndefined(sent(data));
  const schema = sender?.schema_version;
  const machine = sender?.machine;
  const reason =
    schema !== undefined && schema !== reportSchema
      ? "schema"
      : !valid.headers
        ? "headers"
        : !valid.body
          ? "body"
          : "identity";
  if (machine?.id !== id) {
    return { reason };
  }
  return {
    reason,
    ...(schema !== undefined && { schema }),
    ...(machine.aqt_rig_version !== undefined && { version: machine.aqt_rig_version }),
  };
}

export function explain({ reason, schema }: Rejection) {
  switch (reason) {
    case "schema":
      if (schema !== undefined && schema > reportSchema) {
        return `This hub reads report schema ${reportSchema}, not ${schema}. Run an Argus build that reads schema ${schema}.`;
      }
      return `This hub reads report schema ${reportSchema}${schema === undefined ? "" : `, not ${schema}`}. Run an aqt-rig release that sends schema ${reportSchema}.`;
    case "headers":
      return `X-Aqt-Rig-Event must be one of ${events.literals.join(", ")}, and X-Aqt-Rig-Source one of ${reportSource.literals.join(", ")}.`;
    case "body":
      return `The body is not a rig report of schema ${reportSchema}.`;
    case "identity":
      return "Report does not match this machine";
  }
}

export function describe(
  report: Report,
  event: ReportEvent["event"],
  source: ReportEvent["source"],
  at: number,
): ReportEvent {
  if (!("health" in report)) {
    return { at, event, source, verdict: "failing", summary: brief(report.error), head: "" };
  }
  const { sync, health, machine, upgrade, apply } = report;
  const { files = [], links = [], skills = [], steps = [] } = apply.changes;
  const messages = {
    init: `Profile ${machine.profile || "unassigned"}`,
    sync: sync.reason?.message || `Sync ${sync.state}`,
    apply: `Apply ${apply.state}`,
    upgrade: `Upgrade ${upgrade.state}`,
  };
  return {
    at,
    event,
    source,
    verdict: health.verdict,
    head: report.repo.head,
    summary: brief(health.findings?.[0]?.message || messages[event]),
    changes: files.length + links.length + skills.length + steps.length + (sync.committed?.length ?? 0) + sync.pushed,
  };
}
