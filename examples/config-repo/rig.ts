import { profile, rig } from "aqt-rig";
import { base } from "./base/rig.ts";
import { agents } from "./common/agents/rig.ts";

// The coding agents this repo sets up. Each reads common/agents/AGENTS.md as its own instructions.
const coding = { instructions: "common/agents/AGENTS.md", agents: ["claude", "codex"] } as const;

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
  // Each agent gets a link per skill in common/agents/skills, in ~/.<agent>/skills unless dir
  // says otherwise. exclude leaves skills out by pattern; requires names a command a skill needs.
  skills: {
    agents: { claude: {}, agents: {} },
  },
});
