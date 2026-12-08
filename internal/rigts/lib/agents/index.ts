import type { HomePath, Machine, RepoPath, SkillsOptions } from "aqt-rig";
import { tokenFile, type Adapter, type FileKeys, type Gateway, type Keys, type McpServer } from "./adapter.ts";
import { claude } from "./adapters/claude.ts";
import { codex } from "./adapters/codex.ts";
import { opencode, type OpencodeAdapter } from "./adapters/opencode.ts";

export type { Adapter, FileKeys, Gateway, Keys, McpServer, Url } from "./adapter.ts";

const shipped: { readonly [name: string]: Adapter | undefined } = { claude, codex, opencode };

/** One agent's options: any field of its adapter replaced, and a part it would get turned off with false. */
export interface AgentOptions extends Partial<Omit<Adapter, "mcp" | "gateway">> {
  /** The shared skills it gets: only those only matches, when it is given, and none that exclude matches. false for none. */
  readonly skills?: false | Pick<SkillsOptions, "only" | "exclude">;
  /** How it declares an MCP server, or false for no MCP servers. */
  readonly mcp?: Adapter["mcp"] | false;
  /** How it uses the gateway, or false to keep it off the gateway. */
  readonly gateway?: Adapter["gateway"] | false;
  /** Keys of its own settings, set in the adapter's settingsFile. */
  readonly settings?: Keys;
}

export interface AgentsOptions {
  /** One Markdown file of the repo, linked as each agent's own instructions. */
  readonly instructions: RepoPath;
  /** The agents to set up, by name, each with its own options. Nothing is linked or written for any other. */
  readonly for: {
    readonly claude?: AgentOptions;
    readonly codex?: AgentOptions;
    readonly opencode?: AgentOptions & Partial<Pick<OpencodeAdapter, "format">>;
    readonly [name: string]: AgentOptions | undefined;
  };
  /** Adapters of your own by agent name, used instead of the shipped one of that name. */
  readonly adapters?: { readonly [name: string]: Adapter };
  /** A folder of the repo, linked as the subagents folder of each agent that has one. */
  readonly subagents?: RepoPath;
  /** Shared skills that no agent gets, on top of each agent's own exclude, and the command a skill needs. */
  readonly skills?: Pick<SkillsOptions, "exclude" | "requires">;
  /** MCP servers by name, set as one key in each agent's own config file. */
  readonly mcp?: { readonly [name: string]: McpServer };
  /**
   * A model gateway, such as LiteLLM or a proxy of your own, that each agent sends its model requests to.
   * It writes only the gateway's address and the key you put into the repo's secrets: it never copies,
   * stores or moves an agent's subscription login.
   */
  readonly gateway?: Gateway;
}

type Agent = AgentOptions & { readonly name: string; readonly instructionsFile: HomePath };

/** Sets up each agent of options.for: its instructions, skills, subagents, settings, MCP servers and gateway. */
export function agents(m: Machine, options: AgentsOptions): void {
  const chosen = Object.entries(options.for).flatMap(([name, entry]) => (entry ? [agent(name, entry, options.adapters)] : []));
  const { exclude = [], requires } = options.skills ?? {};

  for (const a of chosen) m.link(a.instructionsFile, options.instructions);
  for (const a of chosen) {
    if (!a.skillsDir || a.skills === false) continue;
    const { only, exclude: own = [] } = a.skills ?? {};
    m.skills(a.skillsDir, { ...(only && { only }), exclude: [...exclude, ...own], ...(requires && { requires }) });
  }
  for (const a of chosen) if (options.subagents && a.subagentsDir) m.link(a.subagentsDir, options.subagents);
  for (const a of chosen) if (a.settings && a.settingsFile) write(m, { file: a.settingsFile, keys: a.settings });

  // Each agent gets the key in its own config file, so no helper command runs it and Windows works too.
  if (options.gateway) for (const a of chosen) for (const keys of (a.gateway && a.gateway(options.gateway)) || []) write(m, keys);

  for (const [name, server] of Object.entries(options.mcp ?? {})) {
    // The name is a file name and a word of a shell command.
    if (!/^[A-Za-z0-9_-]+$/.test(name)) throw new Error(`agents(): the MCP server name ${JSON.stringify(name)} must be letters, digits, - and _`);
    const using = chosen.filter((a) => a.mcp);
    if (server.token && using.length > 0) m.text(tokenFile(name), server.token);
    for (const a of using) if (a.mcp) write(m, a.mcp(name, server, m.os));
  }
}

function agent(name: string, entry: AgentOptions, own: AgentsOptions["adapters"] = {}): Agent {
  const merged = { ...(own[name] ?? shipped[name]), ...entry };
  const { instructionsFile } = merged;
  if (!instructionsFile) throw new Error(`agents(): aqt-rig knows no agent ${name}; give it instructionsFile, and skillsDir if it reads skills`);
  if (entry.skills && !merged.skillsDir) throw new Error(`agents(): ${name} has no skills folder; give it skillsDir, or leave out its skills`);
  if (entry.settings && !merged.settingsFile) throw new Error(`agents(): ${name} has no settings file; give it settingsFile, or leave out its settings`);
  return { ...merged, name, instructionsFile };
}

function write(m: Machine, { file, keys }: FileKeys) {
  if (file.endsWith(".toml")) m.toml(file, keys);
  else m.json(file, keys);
}
