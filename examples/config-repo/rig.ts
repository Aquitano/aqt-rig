import { profile, rig } from "aqt-rig";
import { base } from "./modules/base.ts";
import { codingAgents } from "./modules/agents.ts";

// Each profile names an OS and sets up a machine of that OS by calling modules, in order.
export default rig({
  profiles: {
    lin: profile("linux", (m) => {
      base(m);
      codingAgents(m);
    }),
    mac: profile("mac", (m) => {
      base(m);
      codingAgents(m);
    }),
    win: profile("windows", (m) => {
      base(m, { bashTimeoutMs: 600_000 });
      codingAgents(m);
    }),
  },
  // The profile a machine uses until aqt-rig init --profile picks another.
  default: { linux: "lin", mac: "mac", windows: "win" },
});
