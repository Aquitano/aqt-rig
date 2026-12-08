import { tokenHelper, type Adapter } from "../adapter.ts";

export const codex: Adapter = {
  instructionsFile: "~/.codex/AGENTS.md",
  skillsDir: "~/.agents/skills",
  settingsFile: "~/.codex/config.toml",
  mcp(name, { url, token }, os) {
    // Codex runs the token helper with cmd.exe on Windows, which cannot run it.
    if (token && os === "windows") {
      throw new Error(`agents(): Codex on Windows cannot read the token of the MCP server ${name}; set mcp: false for codex there, or leave out the token`);
    }
    return { file: "~/.codex/config.toml", keys: { mcp_servers: { [name]: { url, ...(token && { http_headers_helper: tokenHelper(name) }) } } } };
  },
  gateway({ openai, key }) {
    if (!openai) return [];
    const auth = { ...(key && { experimental_bearer_token: key }), ...(!key && { requires_openai_auth: true }) };
    return [{ file: "~/.codex/config.toml", keys: { model_provider: "gateway", model_providers: { gateway: { name: "gateway", base_url: openai, ...auth } } } }];
  },
};
