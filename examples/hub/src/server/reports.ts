import { Ajv2020 } from "ajv/dist/2020.js";
import addFormats from "ajv-formats";
import schema from "../../../../docs/report.schema.json" with { type: "json" };
import type { Report, ReportEvent } from "../contract/index.ts";

const ajv = new Ajv2020({ ownProperties: true });
addFormats(ajv);
export const validReport = ajv.compile<Report>(schema);

export function describe(
  report: Report,
  event: ReportEvent["event"],
  source: ReportEvent["source"],
  at: number,
): ReportEvent {
  if (!("health" in report)) {
    return { at, event, source, verdict: "failing", summary: report.error, head: "" };
  }
  const { sync, health, machine, upgrade, apply } = report;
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
    summary: health.findings?.[0]?.message || messages[event],
  };
}
