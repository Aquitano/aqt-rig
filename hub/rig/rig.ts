import { profile, rig } from "aqt-rig";
import { enrolled, pilot, worker } from "./modules/fleet.ts";

export default rig({
  profiles: {
    linuxWorker: profile("linux", worker),
    pilot: profile("linux", pilot),
    macbook: profile("mac", enrolled),
    desktop: profile("windows", enrolled),
  },
});
