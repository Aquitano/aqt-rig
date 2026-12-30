import type { AgentHosts, Catalog } from "../contract/index.ts";
import { agentsOf, folderLabel, type Device } from "./fleet.ts";

export const instructions = "common/agents/AGENTS.md";
export const skillFolder = "common/agents/skills/";
/** The folder that holds SKILL.md, also in a group folder. Rig links a skill under this name. */
export const skillName = (path: string) => path.split("/").at(-2) ?? path;
export const group = (path: string) =>
  path.startsWith(skillFolder) ? "Skills" : path === instructions ? "Instructions" : "Configs";
export type Category = ReturnType<typeof group>;

export type Alignment = {
  agent: string;
  files: boolean | null;
  skills: boolean | null;
  observations: Array<string>;
  /** The skills Rig left out because the machine lacks a command they need. */
  skipped: Array<string>;
};

/** What /api/agents says about one machine. */
export type AgentHost = AgentHosts["hosts"][number];

function check(agent: string, held?: AgentHost, catalog?: Catalog): Alignment {
  const a = held?.inventory?.find((a) => a.agent === agent);
  const rule = held?.skills?.find(
    (entry) => folderLabel(entry.name) === agent || agentsOf(entry.name).includes(agent),
  );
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
  const { skipped = [], gaps = [] } = Object.groupBy(rule?.not_linked ?? [], ({ why }) =>
    why === "command-missing" ? "skipped" : "gaps",
  );
  for (const gap of gaps) {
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
    observations.push(`${rule.linked} linked by Rig.`);
  }
  if (a) {
    observations.push(
      `${a.skills.length} local ${a.skills.length === 1 ? "skill" : "skills"}. ${compared.length} of ${expected.length} repository skills compared.`,
    );
  }
  const problems = rule?.blocked || gaps.length || different.length;
  const covered =
    !!catalog &&
    (rule ? !a || compared.length >= rule.linked : compared.length > 0 && compared.length === expected.length);
  const skills = problems ? false : covered ? true : null;
  return {
    agent,
    files,
    skills,
    observations,
    skipped: skipped.map(({ skill, command }) => (command ? `${skill} (${command})` : skill)),
  };
}

export function inspect(machine: Device, held?: AgentHost, catalog?: Catalog) {
  const profiles = machine.agents.map((agent) => check(agent, held, catalog));
  const differs = profiles.some((p) => p.skills === false);
  const files = profiles.some((p) => p.files === false);
  const unknown = !profiles.length || profiles.some((p) => p.skills === null || p.files === null);
  const failed = !!machine.host.info?.inventoryError;
  const scanned = !!held?.inventory?.length;
  const gap =
    failed || differs || files || !unknown
      ? null
      : !profiles.length
        ? "worker reports no agent folders"
        : !catalog
          ? "no config repo linked"
          : !scanned
            ? "worker sent no inventory yet"
            : "not every file and skill compared";
  const label = failed
    ? "Scan failed"
    : differs
      ? "Skills differ"
      : files
        ? "Files differ"
        : unknown
          ? "Partial data"
          : "In sync";
  return {
    machine,
    profiles,
    label,
    tone: failed || differs || files ? "amber" : unknown ? "muted" : "green",
    gap,
    scanned,
  };
}
export type Inspection = ReturnType<typeof inspect>;
