import type { Machine } from "aqt-rig";
import { argus } from "../lib/argus/index.ts";

export function worker(m: Machine) {
  argus(m, {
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
          test: { command: ["cargo", "test", "--workspace", "--locked"] },
          typecheck: { command: ["cargo", "check", "--workspace", "--locked"] },
          build: { command: ["cargo", "build", "--locked", "-p", "aqt-rig"] },
        },
      },
    },
  });
}
