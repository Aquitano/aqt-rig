import { module } from "../.rig/aqt-rig.ts";

export const devbox = module(import.meta, {
  link: { "~/.devboxrc": "devboxrc" },
});
