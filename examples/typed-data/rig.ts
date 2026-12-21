import { profile, rig, type Machine } from "aqt-rig";
import plans from "./plans.toml";
import preferences from "./preferences.yaml";

const selected: keyof typeof plans = preferences.plan;

function subscription(m: Machine) {
  m.json("~/.rig-plan.json", plans[selected]);
}

export default rig({
  profiles: {
    lin: profile("linux", subscription),
    mac: profile("mac", subscription),
    win: profile("windows", subscription),
  },
  default: { linux: "lin", mac: "mac", windows: "win" },
});
