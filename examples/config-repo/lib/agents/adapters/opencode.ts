import type { Var } from "aqt-rig";
import { tokenFile, type Adapter } from "../adapter.ts";

export interface OpencodeAdapter extends Adapter {
  /**
   * The keys opencode.json has: v1 keeps MCP servers under mcp.<name> and a gateway under provider.<name>.options,
   * v2 under mcp.servers.<name> and providers.<name>.settings. Set v1 for OpenCode 1. Apply then drops the
   * providers.<name>.settings entries an earlier run wrote, which OpenCode 1 rejects, and keeps other keys.
   */
  readonly format: "v1" | "v2";
}

const config = "~/.config/opencode/opencode.json";

export const opencode: OpencodeAdapter = {
  format: "v2",
  instructionsFile: "~/.config/opencode/AGENTS.md",
  skillsDir: "~/.agents/skills",
  subagentsDir: "~/.config/opencode/agent",
  settingsFile: config,
  mcp(name, { url, token }) {
    const server = { type: "remote", url, ...(token && { headers: { Authorization: `Bearer {file:${tokenFile(name)}}` } }) };
    return { file: config, keys: { mcp: this.format === "v1" ? { [name]: server } : { servers: { [name]: server } } } };
  },
  gateway({ anthropic, openai, key }) {
    if (!anthropic && !openai) return undefined;
    const provider = (baseURL: string | Var<string>) => {
      const options = { baseURL, ...(key && { apiKey: key }) };
      return this.format === "v1" ? { options } : { settings: options };
    };
    // OpenCode's Anthropic client adds only /messages to its base URL, where Claude adds /v1/messages.
    const providers = { ...(anthropic && { anthropic: provider(`${anthropic}/v1`) }), ...(openai && { openai: provider(openai) }) };
    return { file: config, keys: this.format === "v1" ? { provider: providers } : { providers } };
  },
};
