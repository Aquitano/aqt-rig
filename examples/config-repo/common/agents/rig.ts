import type { HomePath, Machine, RepoPath, Secret, SkillAgent, Skills, Var } from "aqt-rig";

export type Agent = "claude" | "codex" | "opencode";

type Url = `https://${string}` | `http://127.0.0.1${string}` | `http://localhost${string}`;

export interface McpServer {
  /** The server's Streamable HTTP endpoint. */
  readonly url: Url;
  /**
   * Sent as a bearer token. It goes to ~/.config/mcp-tokens/token-<name>, a file of its own that no agent
   * rewrites, and each agent reads it from there.
   */
  readonly token?: Secret<string> | Var<string>;
}

export interface AgentOptions {
  /** The shared skills this agent gets: only those only matches, when it is given, and none that exclude matches. */
  readonly skills?: Pick<SkillAgent, "only" | "exclude">;
}

export interface AgentsOptions {
  /** One Markdown file of the repo, linked as each agent's own instructions. */
  readonly instructions: RepoPath;
  /** The agents to set up, each with its own options. Nothing is linked or written for any other. */
  readonly agents: { readonly [A in Agent]?: AgentOptions };
  /** Shared skills that no agent gets, on top of each agent's own exclude. */
  readonly skills?: Pick<SkillAgent, "exclude">;
  /** MCP servers by name, set as one key in each agent's own config file. */
  readonly mcp?: { readonly [name: string]: McpServer };
  /**
   * A model gateway, such as LiteLLM or a proxy of your own, that each agent sends its model requests to.
   * It writes only the gateway's address and the key you put into the repo's secrets: it never copies,
   * stores or moves an agent's subscription login.
   */
  readonly gateway?: Gateway;
}

export interface Gateway {
  /**
   * The root of the gateway's Anthropic Messages API, without /v1 and without a slash at the end, since a value of the
   * machine cannot be changed here and OpenCode would get //v1. Claude and OpenCode's anthropic provider use it.
   */
  readonly anthropic?: Url | Var<string>;
  /** The gateway's OpenAI Responses API, ending in /v1. Codex and OpenCode's openai provider use it. */
  readonly openai?: Url | Var<string>;
  /**
   * The key the gateway issued, sent as a bearer token, and as x-api-key by OpenCode's anthropic provider.
   * Without it each agent sends its own login through the gateway.
   */
  readonly key?: Secret<string> | Var<string>;
}

const instructionsFile: { readonly [A in Agent]: HomePath } = {
  claude: "~/.claude/CLAUDE.md",
  codex: "~/.codex/AGENTS.md",
  opencode: "~/.config/opencode/AGENTS.md",
};

/** The value for rig({ skills }): the chosen agents, each with the shared exclude and its own skills options. */
export function skillsFor({ agents, skills: shared = {} }: AgentsOptions): Skills {
  const entries = Object.entries(agents).map(([agent, options]): [string, SkillAgent] => {
    const { only, exclude = [] } = options?.skills ?? {};
    return [agent, { ...(only && { only }), exclude: [...(shared.exclude ?? []), ...exclude] }];
  });
  return { agents: Object.fromEntries(entries) };
}

// Skills are not linked here: rig({ skills: skillsFor(options) }) links them, the same for every profile.
export function agents(m: Machine, { instructions, agents, mcp = {}, gateway = {} }: AgentsOptions) {
  for (const [agent, file] of Object.entries(instructionsFile)) {
    if (agent in agents) m.link(file, instructions);
  }

  // Each agent gets the key in its own config file, so no helper command runs it and Windows works too.
  const { anthropic, openai, key } = gateway;
  if (anthropic && "claude" in agents) {
    m.json("~/.claude/settings.json", { env: { ANTHROPIC_BASE_URL: anthropic, ...(key && { ANTHROPIC_AUTH_TOKEN: key }) } });
  }
  if (openai && "codex" in agents) {
    const auth = { ...(key && { experimental_bearer_token: key }), ...(!key && { requires_openai_auth: true }) };
    m.toml("~/.codex/config.toml", { model_provider: "gateway", model_providers: { gateway: { name: "gateway", base_url: openai, ...auth } } });
  }
  if ("opencode" in agents) {
    const provider = (baseURL: string | Var<string>) => ({ settings: { baseURL, ...(key && { apiKey: key }) } });
    // OpenCode's Anthropic client adds only /messages to its base URL, where Claude adds /v1/messages.
    if (anthropic) m.json("~/.config/opencode/opencode.json", { providers: { anthropic: provider(`${anthropic}/v1`) } });
    if (openai) m.json("~/.config/opencode/opencode.json", { providers: { openai: provider(openai) } });
  }

  for (const [name, { url, token }] of Object.entries(mcp)) {
    // The name is a file name and a word of a shell command.
    if (!/^[A-Za-z0-9_-]+$/.test(name)) throw new Error(`agents(): the MCP server name ${JSON.stringify(name)} must be letters, digits, - and _`);
    // Codex runs the helper below with cmd.exe on Windows, which cannot run it.
    if (token && m.os === "windows" && "codex" in agents) throw new Error(`agents(): Codex on Windows cannot read the token of the MCP server ${name}; leave codex out of agents there, or the token`);
    const tokenFile = `~/.config/mcp-tokens/token-${name}` as const;
    // Claude and Codex run this with sh and HOME set, and send the JSON it prints as headers.
    const helper = `printf '{"Authorization":"Bearer %s"}' "$(cat "$HOME/.config/mcp-tokens/token-${name}")"`;
    if (token && Object.keys(agents).length > 0) m.text(tokenFile, token);
    if ("claude" in agents) {
      m.json("~/.claude.json", { mcpServers: { [name]: { type: "http", url, ...(token && { headersHelper: helper }) } } });
    }
    if ("codex" in agents) {
      m.toml("~/.codex/config.toml", { mcp_servers: { [name]: { url, ...(token && { http_headers_helper: helper }) } } });
    }
    if ("opencode" in agents) {
      const headers = token && { headers: { Authorization: `Bearer {file:${tokenFile}}` } };
      m.json("~/.config/opencode/opencode.json", { mcp: { servers: { [name]: { type: "remote", url, ...headers } } } });
    }
  }
}
