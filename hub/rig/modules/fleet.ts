import type { Machine } from "aqt-rig";
import { worker } from "./argus.ts";
import { gateway } from "./gateway.ts";
import { turnstash } from "./turnstash.ts";

export { worker };

export function enrolled(m: Machine) {
  worker(m);
  turnstash(m, { everyMinutes: 15 });
}

export function pilot(m: Machine) {
  enrolled(m);
  gateway(m, { url: "http://127.0.0.1:8317/v1", model: "rig-pilot" });
}
