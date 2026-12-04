import { module } from "../.rig/aqt-rig.ts";

export const workstation = module(import.meta, {
  link: { "~/.workstationrc": "workstationrc" },
});
