import type { Machine, Val } from "aqt-rig";

type Project = {
  repo: string;
  fetch?: boolean;
  jobs: Record<string, { command: readonly [string, ...Array<string>]; timeout?: number }>;
};

type Worker = {
  url: `https://${string}` | `http://${"localhost" | "127.0.0.1"}:${number}`;
  tokenFile?: string;
  slots?: number;
  reserveGiB?: number;
  onBattery?: boolean;
  volume?: string;
  configRepo?: string;
  turnstashId?: Val<string>;
  agents?: Record<string, { instructions: string; skills: string }>;
  projects?: Record<string, Project>;
};

export function forge(m: Machine, worker: Worker) {
  m.json("~/.config/rig-hub/worker.json", {
    tokenFile: "worker.token",
    onBattery: false,
    reserveGiB: 20,
    slots: 1,
    ...worker,
  });
}
