// The CLI, local extensions and Hub all read the same documents.
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";

const read = (file: string) => readFileSync(file, "utf8").replaceAll("\r\n", "\n");
assert.equal(read("internal/rigts/status.ts"), read("hub/src/contract/status.ts"));
assert.equal(read("docs/report.schema.json"), read("hub/src/contract/report.schema.json"));

const sections = new Map(read("skills/aqt-rig/codes.md").split("\n## ").slice(1).map(part => {
  const end = part.indexOf("\n");
  return [part.slice(0, end).replaceAll("`", ""), part.slice(end)] as const;
}));

// The wire enums use kebab-case or an explicit serde name.
function variants(source: string, name: string) {
  const body = read(`crates/${source}.rs`).split(`pub enum ${name} {`)[1]?.split("\n}")[0];
  assert(body, `missing ${source}::${name}`);
  const members = body.matchAll(/(?:^    #\[serde\(rename = "([^"]+)"\)\]\n)?^    ([A-Z]\w*)(?:\(.*\))?(?:,| \{)/gm);
  const names = Array.from(members, ([, rename, member]) =>
    rename ?? member.replace(/([a-z])([A-Z])/g, "$1-$2").toLowerCase());
  assert(names.length, `no variants for ${name}`);
  return names;
}

function check(source: string, enums: Record<string, string>) {
  for (const [name, heading] of Object.entries(enums)) {
    const rows = sections.get(heading);
    assert(rows, `missing codes.md section ${heading}`);
    for (const value of variants(source, name)) {
      assert(rows.includes(`| \`${value}\` |`), `missing ${heading} row for ${value}`);
    }
  }
}

for (const [, code] of read("crates/aqt-rig/src/outcome.rs").matchAll(/Self::\w+ => (\d+),/g)) {
  assert(sections.get("Exit codes")?.includes(`| ${code} |`), `missing exit code ${code}`);
}
check("aqt-rig/src/outcome", { ErrorCode: "error_code" });
check("aqt-rig/src/library", { Standing: "aqt-rig module outdated state" });
check("rig-status/src/health", { Verdict: "health.verdict", Code: "health.findings[].code" });
check("rig-status/src/document", {
  ApplyState: "apply.state", Difference: "files.differ[].difference",
  NotLinkedWhy: "skills.agents[].not_linked[].why", TimerState: "timer.state", UpgradeState: "upgrade.state",
});
check("rig-sync/src/report", {
  State: "sync.state", Code: "sync.reason.code", Why: "waiting.files[].why",
  SettingState: "sync.shared_settings[].state", Held: "sync.shared_settings[].reason",
});
check("rig-config/src/pin", { PinVerdict: "machine.aqt_rig_pin_verdict" });
check("rig-apply/src/item", {
  Kind: "apply items[].kind", Action: "apply items[].action", Reason: "apply items[].reason",
  KeyOutcome: "apply items[].keys[].outcome",
});
check("rig-apply/src/report", { Gap: "apply incomplete[]" });

const plan = read("internal/rigts/plan.ts");
for (const [name, field] of [["PlannedKind", "kind"], ["CallChange", "change"]]) {
  const union = plan.split(`readonly ${field}: `)[1].split(";")[0];
  const values = union.split(" | ").map(value => JSON.parse(value));
  assert.deepEqual(values.sort(), variants("rig-config/src/describe", name).sort(), field);
}
