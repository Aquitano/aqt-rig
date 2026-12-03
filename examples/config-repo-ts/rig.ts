import { rig } from "./.rig/aqt-rig.ts";
import { base } from "./base/rig.ts";

// Each profile picks an OS and the modules it applies, in order.
export default rig({
  profiles: {
    lin: { os: "linux", use: [base] },
    mac: { os: "mac", use: [base] },
    win: { os: "windows", use: [base] },
  },
  // The profile a machine uses until aqt-rig init --profile picks another.
  default: { linux: "lin", mac: "mac", windows: "win" },
});
