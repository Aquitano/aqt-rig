import { rig } from "./.rig/aqt-rig.ts";
import { base } from "./base/rig.ts";
import { devbox } from "./devbox/rig.ts";
import { workstation } from "./workstation/rig.ts";

export default rig({
  profiles: {
    lin: { os: "linux", use: [base] },
    devbox: { os: "linux", use: [base, devbox] },
    workstation: { os: "linux", use: [base, workstation] },
    mac: { os: "mac", use: [base] },
    win: { os: "windows", use: [base] },
  },
  default: { linux: "lin", mac: "mac", windows: "win" },
  skills: {
    agents: { claude: {}, agents: {} },
  },
});
