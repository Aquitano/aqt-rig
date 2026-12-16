import { exists, installer, pwsh, type Machine } from "aqt-rig";
import { tokenHelper, type Adapter } from "../adapter.ts";

export const claude: Adapter = {
  instructionsFile: "~/.claude/CLAUDE.md",
  skillsDir: "~/.claude/skills",
  subagentsDir: "~/.claude/agents",
  settingsFile: "~/.claude/settings.json",
  mcp(name, { url, token }) {
    return { file: "~/.claude.json", keys: { mcpServers: { [name]: { type: "http", url, ...(token && { headersHelper: tokenHelper(name) }) } } } };
  },
  gateway({ anthropic, key }) {
    if (!anthropic) return undefined;
    return { file: "~/.claude/settings.json", keys: { env: { ANTHROPIC_BASE_URL: anthropic, ...(key && { ANTHROPIC_AUTH_TOKEN: key }) } } };
  },
};

export function installClaude(m: Machine): void {
  if (m.os === "windows") m.step("claude-install", { check: exists("~/.local/bin/claude.exe"), run: pwsh`irm https://claude.ai/install.ps1 | iex` });
  else m.step("claude-install", { check: exists("~/.local/bin/claude"), run: installer("https://claude.ai/install.sh") });
}
