import type { Var } from "aqt-rig";
import { tokenFile, type Adapter } from "../adapter.ts";

export interface OpencodeAdapter extends Adapter {
  /** Where opencode.json keeps MCP servers: v1 under mcp.<name>, v2 under mcp.servers.<name>. */
  readonly format: "v1" | "v2";
}

const config = "~/.config/opencode/opencode.json";

export const opencode: OpencodeAdapter = {
  format: "v2",
  instructionsFile: "~/.config/opencode/AGENTS.md",
  skillsDir: "~/.config/opencode/skills",
  subagentsDir: "~/.config/opencode/agent",
  settingsFile: config,
  mcp(name, { url, token }) {
    const server = { type: "remote", url, ...(token && { headers: { Authorization: `Bearer {file:${tokenFile(name)}}` } }) };
    return { file: config, keys: { mcp: this.format === "v1" ? { [name]: server } : { servers: { [name]: server } } } };
  },
  gateway({ anthropic, openai, key }) {
    if (!anthropic && !openai) return undefined;
    const provider = (baseURL: string | Var<string>) => ({ settings: { baseURL, ...(key && { apiKey: key }) } });
    // OpenCode's Anthropic client adds only /messages to its base URL, where Claude adds /v1/messages.
    return { file: config, keys: { providers: { ...(anthropic && { anthropic: provider(`${anthropic}/v1`) }), ...(openai && { openai: provider(openai) }) } } };
  },
};
