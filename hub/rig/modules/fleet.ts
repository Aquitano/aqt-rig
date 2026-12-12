import type { Machine } from "aqt-rig";
import { forge } from "./forge.ts";
import { gateway } from "./gateway.ts";
import { turnstash } from "./turnstash.ts";

export function worker(m: Machine) {
  forge(m, {
    url: "https://hub.example.org",
    slots: m.os === "mac" ? 1 : 2,
    configRepo: "~/.dotfiles",
    agents: {
      Codex: { instructions: "~/.codex/AGENTS.md", skills: "~/.agents/skills" },
      Claude: { instructions: "~/.claude/CLAUDE.md", skills: "~/.claude/skills" },
    },
    projects: {
      "aqt-rig": {
        repo: "~/code/aqt-rig",
        jobs: {
          test: { command: ["go", "test", "./..."] },
          typecheck: { command: ["go", "test", "-run", "^$", "./..."] },
          build: { command: ["go", "build", "./cmd/aqt-rig"] },
        },
      },
    },
  });
}

export function enrolled(m: Machine) {
  worker(m);
  turnstash(m, { everyMinutes: 15 });
}

export function pilot(m: Machine) {
  enrolled(m);
  gateway(m, { url: "http://127.0.0.1:8317/v1", model: "rig-pilot" });
}
