import { profile, rig } from "aqt-rig";
import { base } from "./base/rig.ts";

// Each profile names an OS and sets up a machine of that OS by calling modules, in order.
export default rig({
  profiles: {
    lin: profile("linux", (m) => {
      base(m);
    }),
    mac: profile("mac", (m) => {
      base(m);
    }),
    win: profile("windows", (m) => {
      base(m, { bashTimeoutMs: 600_000 });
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
