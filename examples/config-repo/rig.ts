import { profile, rig } from "aqt-rig";
import { base } from "./modules/base.ts";
import { codingAgents } from "./modules/agents.ts";

export default rig({
  profiles: {
    lin: profile("linux", base, codingAgents),
    mac: profile("mac", base, codingAgents),
    win: profile("windows", (m) => base(m, { bashTimeoutMs: 600_000 }), codingAgents),
  },
  // The profile a machine uses until aqt-rig init --profile picks another.
  default: { linux: "lin", mac: "mac", windows: "win" },
});
