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

Start typing in `for.claude.settings` or `for.codex.settings`. TypeScript suggests keys and values from [SchemaStore's community schema for Claude Code](https://json.schemastore.org/claude-code-settings.json) and [OpenAI's Codex schema](https://developers.openai.com/codex/config-schema.json). You can use settings you have never set locally. An agent can ship a feature before its schema lists it, so the module accepts new keys and values by default.

For stricter checks in `modules/agents.ts`, add `satisfies` and pass the results as `for.claude.settings` and `for.codex.settings`.

```ts
import type { KnownClaudeSettings, KnownCodexSettings } from "../lib/agents/index.ts";

const claude = { permissions: { defaultMode: "plan" } } satisfies KnownClaudeSettings;
const codex = { agents: { max_depth: 2 } } satisfies KnownCodexSettings;
```

Try `"plna"` or `max_depth: true`. TypeScript flags both. For [imported data](../typed-data.md), pass the inferred type to catch extra top-level keys even beside a valid one.

```ts
import settings from "./config.toml";
import type { KnownCodexSettings } from "../lib/agents/index.ts";

settings satisfies KnownCodexSettings<typeof settings>;
```

These are checks for partial settings. TypeScript checks names, nested shapes, value types and many enumerated choices. You can leave required fields to the agent. Numeric limits, patterns and rules that depend on other fields still need the agent's own validation. Tables that mix named roles and reserved keys can accept extra scalar values.

### Keeping suggestions up to date

The module includes both schemas for immediate offline use. With the [TypeScript mapper enabled](../typed-data.md#enable-the-mapper-in-an-existing-config-repo), the editor or `tsc --runExternalCode --watch` checks for a missing or day-old copy in the background 10 seconds after the project opens and hourly while open. It fetches only the [Claude schema](https://www.schemastore.org/claude-code-settings.json) and [Codex schema](https://learn.chatgpt.com/docs/config-schema.json). The requests send no repo contents or settings.

TypeScript watches `~/.local/state/aqt-rig/schemas/` for changes. A failed download leaves the last good copy in place. No build or repo edit is needed. `validate` uses the cache when available and never downloads schemas. The schemas have no effect on the plan or the files aqt-rig writes for the agents.

Set `AQT_RIG_AGENT_SCHEMAS=pinned` before starting the editor or running `validate` to use only the copies in `lib/agents/schemas/`. This happens automatically when `CI` is nonempty. A setting that just appeared upstream can pass a strict local check and fail in CI until you update the bundled copies.

## Change what it does

1. Set an option on one agent: `for: { opencode: { skills: false, mcp: false } }` turns parts off, and `claude: { instructionsFile: "~/work/CLAUDE.md" }` moves one.
2. Add an agent the module does not know: `for: { cursor: { instructionsFile: "~/.cursor/AGENTS.md", skillsDir: "~/.cursor/skills" } }`.
3. Edit the copy in `lib/agents/`. It is yours, and `aqt-rig module update` then shows a diff instead of replacing it.
