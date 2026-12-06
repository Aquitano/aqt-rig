import type { HomePath, Machine, RepoPath, Secret } from "aqt-rig";

export type Agent = "claude" | "codex" | "opencode";

export interface McpServer {
  /** The server's Streamable HTTP endpoint. */
  readonly url: `https://${string}` | `http://127.0.0.1${string}` | `http://localhost${string}`;
  /**
   * Sent as a bearer token. It goes to ~/.config/mcp-tokens/token-<name>, a file of its own that no agent
   * rewrites, and each agent reads it from there.
   */
  readonly token?: Secret<string>;
}

export interface AgentsOptions {
  /** One Markdown file of the repo, linked as each agent's own instructions. */
  readonly instructions: RepoPath;
  /** The agents this machine uses. Nothing is linked or written for any other. */
  readonly agents: readonly Agent[];
  /** MCP servers by name, set as one key in each agent's own config file. */
  readonly mcp?: { readonly [name: string]: McpServer };
}

const instructionsFile: { readonly [A in Agent]: HomePath } = {
  claude: "~/.claude/CLAUDE.md",
  codex: "~/.codex/AGENTS.md",
  opencode: "~/.config/opencode/AGENTS.md",
};

// Skills are not here: the skills block of rig() links them into each agent's folder.
export function agents(m: Machine, { instructions, agents, mcp = {} }: AgentsOptions) {
  for (const agent of agents) m.link(instructionsFile[agent], instructions);

  for (const [name, { url, token }] of Object.entries(mcp)) {
    // The name is a file name and a word of a shell command.
    if (!/^[A-Za-z0-9_-]+$/.test(name)) throw new Error(`agents(): the MCP server name ${JSON.stringify(name)} must be letters, digits, - and _`);
    // Codex runs the helper below with cmd.exe on Windows, which cannot run it.
    if (token && m.os === "windows" && agents.includes("codex")) throw new Error(`agents(): Codex on Windows cannot read the token of the MCP server ${name}; leave codex out of agents there, or the token`);
    const tokenFile = `~/.config/mcp-tokens/token-${name}` as const;
    // Claude and Codex run this with sh and HOME set, and send the JSON it prints as headers.
    const helper = `printf '{"Authorization":"Bearer %s"}' "$(cat "$HOME/.config/mcp-tokens/token-${name}")"`;
    if (token && agents.length > 0) m.text(tokenFile, token);
    if (agents.includes("claude")) {
      m.json("~/.claude.json", { mcpServers: { [name]: { type: "http", url, ...(token && { headersHelper: helper }) } } });
    }
    if (agents.includes("codex")) {
      m.toml("~/.codex/config.toml", { mcp_servers: { [name]: { url, ...(token && { http_headers_helper: helper }) } } });
    }
    if (agents.includes("opencode")) {
      const headers = token && { headers: { Authorization: `Bearer {file:${tokenFile}}` } };
      m.json("~/.config/opencode/opencode.json", { mcp: { servers: { [name]: { type: "remote", url, ...headers } } } });
    }
  }
}
