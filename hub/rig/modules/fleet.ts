import type { Machine } from "aqt-rig";
import { turnstash } from "../lib/turnstash/index.ts";
import { worker } from "./argus.ts";
import { gateway } from "./gateway.ts";

export { worker };

export function enrolled(m: Machine) {
  worker(m);
  turnstash(m);
}

export function pilot(m: Machine) {
  enrolled(m);
  gateway(m, { url: "http://127.0.0.1:8317/v1", model: "rig-pilot" });
}
