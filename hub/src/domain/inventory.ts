import type { Catalog } from "../contract/index.ts";
import { agentName, status, type Device } from "./fleet.ts";
import { sampleAlignment } from "./sample.ts";

export const instructions = "common/agents/AGENTS.md";
export const skillFolder = "common/agents/skills/";
export const skillName = (path: string) => path.slice(skillFolder.length).split("/")[0];
export const group = (path: string) =>
  path.startsWith(skillFolder) ? "Skills" : path === instructions ? "Instructions" : "Configs";
export type Category = ReturnType<typeof group>;

export type Alignment = {
  agent: string;
  files: boolean | null;
  skills: boolean | null;
  observations: Array<string>;
};

function check(m: Device, agent: string, catalog?: Catalog): Alignment {
  if (!m.host) {
    return sampleAlignment(m, agent);
  }
  const a = m.host.info?.inventory?.find((a) => a.agent === agent);
  const rule = status(m.host)?.skills.agents?.find((entry) => agentName(entry.name) === agent);
  const file = catalog?.files.find((f) => f.path === instructions);
  const files = a && file ? a.instructions === file.sha : null;
  const observations: Array<string> = [];
  if (a) {
    observations.push(
      !a.instructions
        ? "The instructions file is missing."
        : !file
          ? "No instructions baseline is available."
          : files
            ? "AGENTS.md matches."
            : "AGENTS.md differs from the baseline.",
    );
  }
  if (rule?.blocked) {
    observations.push("The skills directory is blocked.");
  }
  for (const gap of rule?.not_linked ?? []) {
    observations.push(`${gap.skill} · ${gap.why}${gap.command ? ` · ${gap.command}` : ""}`);
  }
  const expected = catalog?.files.filter((f) => f.path.startsWith(skillFolder)) ?? [];
  const found = new Map(a?.skills.map((skill) => [skill.name, skill.hash]));
  const compared = expected.filter((f) => found.has(skillName(f.path)));
  const different = compared.filter((f) => f.sha !== found.get(skillName(f.path)));
  for (const f of different) {
    observations.push(`${skillName(f.path)} · Content differs`);
  }
  if (rule) {
    observations.push(`${rule.linked} linked by rig.`);
  }
  if (a) {
    observations.push(
      `${a.skills.length} local skills. ${compared.length} of ${expected.length} repository skills compared.`,
    );
  }
  const problems = rule?.blocked || rule?.not_linked?.length || different.length;
  const covered = rule
    ? !a || !catalog || compared.length >= rule.linked
    : compared.length > 0 && compared.length === expected.length;
  const skills = problems ? false : covered ? true : null;
  return { agent, files, skills, observations };
}

export function inspect(machine: Device, catalog?: Catalog) {
  const profiles = machine.agents.map((agent) => check(machine, agent, catalog));
  const differs = profiles.some((p) => p.skills === false);
  const files = profiles.some((p) => p.files === false);
  const unknown = !profiles.length || profiles.some((p) => p.skills === null || p.files === null);
  const failed = !!machine.host?.info?.inventoryError;
  const label = failed
    ? "Scan failed"
    : differs
      ? "Skills differ"
      : files
        ? "Files differ"
        : unknown
          ? "Partial data"
          : "In sync";
  return { machine, profiles, label, tone: failed || differs || files ? "amber" : unknown ? "muted" : "green" };
}
export type Inspection = ReturnType<typeof inspect>;
