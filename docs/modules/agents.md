# The `agents` module

`agents()` sets up your coding agents in one call: instructions, skills, subagents, MCP servers, model gateway and settings. `aqt-rig new` writes it into `lib/agents/`, and `aqt-rig module add agents` adds it to an older repo.

```ts
agents(m, {
  instructions: "common/agents/AGENTS.md",
  skills: { from: "common/agents/skills", exclude: ["drafts-*"], requires: { "pdf-tools": "pdftotext" } },
  for: { claude: { settings: { model: "opus" } }, codex: {}, opencode: {} },
  mcp: { docs: { url: "https://mcp.example.com/docs", token: env.DOCS_TOKEN } },
  gateway: { url: "https://models.example.ts.net", key: env.MODELS_KEY },
});
```

You install the agents yourself. `lib/agents/adapters/` has one file per agent, which shows the paths and keys it gets.

- `for` names the agents. One that is left out gets nothing.
- `skills` is required, so a forgotten line never unlinks your skills. `false` links none.
- Claude reads `~/.claude/skills`. Codex and OpenCode share `~/.agents/skills`, so both need the same selection, and the build fails when they differ. OpenCode also reads Claude's folder, so a skill you exclude only for OpenCode can still reach it.
- `mcp` writes a token only into `~/.config/mcp-tokens/`. Codex on Windows cannot read it from there, so the build refuses that.
- `gateway` writes an address and a key, and never stores or copies an agent's login. Without `key`, each agent sends its own login to that address. `{ url, key }` is for a gateway that serves both APIs at one address, as [CLIProxyAPI](cliproxy.md) does. `{ anthropic, openai, key }` sets each address on its own, the OpenAI one with `/v1`.
- `settings` sets keys of the agent's own settings file. Put `local()` around a key the agent changes itself, such as the model.

## Check settings while editing

By default the module accepts keys that a newer agent may have added. To catch spelling and value mistakes in a settings literal, use the types exported by the current module in `modules/agents.ts`.

```ts
import type { KnownClaudeSettings, KnownCodexSettings } from "../lib/agents/index.ts";

const claude = { cleanupPeriodDays: 30 } satisfies KnownClaudeSettings;
const codex = { model_context_window: 8000 } satisfies KnownCodexSettings;
```

Pass these as `for.claude.settings` and `for.codex.settings`. TypeScript catches `cleanupPeriodDayz` here. This checks known top-level keys on fresh object literals. Nested options can still allow new keys, and an object imported from a file can carry extra properties.

## Change what it does

1. Set an option on one agent: `for: { opencode: { skills: false, mcp: false } }` turns parts off, and `claude: { instructionsFile: "~/work/CLAUDE.md" }` moves one.
2. Add an agent the module does not know: `for: { cursor: { instructionsFile: "~/.cursor/AGENTS.md", skillsDir: "~/.cursor/skills" } }`.
3. Edit the copy in `lib/agents/`. It is yours, and `aqt-rig module update` then shows a diff instead of replacing it.
