import { appendFileSync } from "node:fs";
import { join } from "node:path";
import { readEvent } from "../../.rig/aqt-rig.ts";

const { event, status } = await readEvent();
const changed = (status.upgrade.managers ?? []).flatMap((m) => (m.changed ?? []).map((c) => `${m.manager} ${c.tool} ${c.from} -> ${c.to}`));
const line = [new Date().toISOString(), event, `sync=${status.sync.state}`, `apply=${status.apply.state}`, `profile=${status.machine.profile}`];
if (event === "upgrade") line.push(`changed=[${changed.join(", ")}]`);
appendFileSync(join(process.env.HOME!, "aqt-rig-changelog.log"), line.join(" ") + "\n");
