import type { Catalog } from "../../../contract";
import { baseline } from "../../../domain/fleet";
import { instructions, skillFolder } from "../../../domain/inventory";
import guidance from "../../../../../config-repo/common/agents/AGENTS.md?raw";
import review from "../../../../../config-repo/common/agents/skills/review/SKILL.md?raw";
import pdfTools from "../../../../../config-repo/common/agents/skills/pdf-tools/SKILL.md?raw";
import configs from "../../../../../config-repo/modules/agents.ts?raw";
import fleet from "../../../../rig/modules/fleet.ts?raw";
import forge from "../../../../rig/modules/forge.ts?raw";
import gateway from "../../../../rig/modules/gateway.ts?raw";
import turnstash from "../../../../rig/modules/turnstash.ts?raw";

export const sampleFiles: Record<string, string> = {
  [instructions]: guidance,
  [skillFolder + "review/SKILL.md"]: review,
  [skillFolder + "pdf-tools/SKILL.md"]: pdfTools,
  "modules/agents.ts": configs,
  "modules/fleet.ts": fleet,
  "modules/forge.ts": forge,
  "modules/gateway.ts": gateway,
  "modules/turnstash.ts": turnstash,
};

export const sampleCatalog: Catalog = {
  base: baseline,
  repo: "Sample config",
  files: Object.keys(sampleFiles).map((path) => ({ path, sha: baseline })),
  changes: [
    {
      path: instructions,
      number: 42,
      branch: "rig/agents-42",
      state: "merged",
      merge: baseline,
      url: "",
      applied: ["Atlas", "Haven", "Selene", "Ember"],
      checkedOut: ["Juniper"],
      unknown: [],
    },
  ],
};
