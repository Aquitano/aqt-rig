import { profile, rig } from "aqt-rig";
import { base } from "./base/rig.ts";
import { agents, skillsFor, type AgentsOptions } from "./common/agents/rig.ts";

// The coding agents this repo sets up. Each reads common/agents/AGENTS.md as its own instructions and
// gets a link per skill in common/agents/skills; an agent's skills: { only, exclude } narrows them.
const coding: AgentsOptions = { instructions: "common/agents/AGENTS.md", agents: { claude: {}, codex: {} } };

// Each profile names an OS and sets up a machine of that OS by calling modules, in order.
export default rig({
  profiles: {
    lin: profile("linux", (m) => {
      base(m);
      agents(m, coding);
    }),
    mac: profile("mac", (m) => {
      base(m);
      agents(m, coding);
    }),
    win: profile("windows", (m) => {
      base(m, { bashTimeoutMs: 600_000 });
      agents(m, coding);
    }),
  },
  // The profile a machine uses until aqt-rig init --profile picks another.
  default: { linux: "lin", mac: "mac", windows: "win" },
  // The skills of coding's agents, the same for every profile. A skill that needs a command is
  // linked once it is on the tool path: { ...skillsFor(coding), requires: { "pdf-tools": "pdftotext" } }.
  skills: skillsFor(coding),
});
