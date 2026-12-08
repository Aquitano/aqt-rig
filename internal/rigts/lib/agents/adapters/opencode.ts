import type { Var } from "aqt-rig";
import { tokenFile, type Adapter, type FileKeys } from "../adapter.ts";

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
    const provider = (baseURL: string | Var<string>) => ({ settings: { baseURL, ...(key && { apiKey: key }) } });
    const files: FileKeys[] = [];
    // OpenCode's Anthropic client adds only /messages to its base URL, where Claude adds /v1/messages.
    if (anthropic) files.push({ file: config, keys: { providers: { anthropic: provider(`${anthropic}/v1`) } } });
    if (openai) files.push({ file: config, keys: { providers: { openai: provider(openai) } } });
    return files;
  },
};
