import type { Machine } from "aqt-rig";
import { agents } from "../lib/agents/index.ts";

// The coding agents this repo sets up. Each reads common/agents/AGENTS.md as its own instructions and
// gets a link per skill in common/agents/skills, or in a group folder there; an agent's skills: { only, exclude }
// narrows them, by name or by group, as in exclude: ["pstack/*"]. A
// skill that needs a command is linked once it is on the tool path: skills: { from, requires: { "pdf-tools": "pdftotext" } }.
export function codingAgents(m: Machine) {
  agents(m, { instructions: "common/agents/AGENTS.md", for: { claude: {}, codex: {} }, skills: { from: "common/agents/skills" } });
}
