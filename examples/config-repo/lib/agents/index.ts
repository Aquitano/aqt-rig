import { shell, type HomePath, type Machine, type RepoPath, type Setting, type SkillSource, type SkillsOptions } from "aqt-rig";
import { tokenFile, type Adapter, type Gateway, type Keys, type McpServer, type Url } from "./adapter.ts";
import { claude } from "./adapters/claude.ts";
import { codex } from "./adapters/codex.ts";
import { opencode, type OpencodeAdapter } from "./adapters/opencode.ts";
import type { ClaudeKeys, CodexKeys } from "./settings.ts";

export type { Adapter, FileKeys, Gateway, Keys, McpServer, Url } from "./adapter.ts";
export type { ClaudeKeys, CodexKeys, KnownClaudeSettings, KnownCodexSettings } from "./settings.ts";

const shipped: { readonly [name: string]: Adapter | undefined } = { claude, codex, opencode };

/** One agent's options: any field of its adapter replaced, and a part it would get turned off with false. */
export interface AgentOptions<Settings = Keys | Setting<Keys>> extends Partial<Omit<Adapter, "mcp" | "gateway">> {
  /** Agents sharing a folder must agree on only and exclude. false skips this agent's request for links. */
  readonly skills?: false | Pick<SkillsOptions, "only" | "exclude">;
  /** How it declares an MCP server, or false to write none; servers an earlier run wrote stay. */
  readonly mcp?: Adapter["mcp"] | false;
  /** How it uses the gateway, or false to write no gateway keys; keys an earlier run wrote stay. */
  readonly gateway?: Adapter["gateway"] | false;
  /** Keys of its own settings, set in the adapter's settingsFile. local() or enforce() may wrap any of them, or all of them. */
  readonly settings?: Settings;
}

/** The options of each agent aqt-rig ships an adapter for, with its settings typed from its app's schema. */
export interface ShippedOptions {
  readonly claude: AgentOptions<ClaudeKeys>;
  readonly codex: AgentOptions<CodexKeys>;
  readonly opencode: AgentOptions & Partial<Pick<OpencodeAdapter, "format">>;
}

/**
 * The shared skills of agents(): from, the folder of the repo whose folders with a SKILL.md are the shared skills, such
 * as common/agents/skills, and exclude and requires, which name skills of that folder.
 */
export type SharedSkills = { readonly [F in SkillSource]: { readonly from: F } & Pick<SkillsOptions<F>, "exclude" | "requires"> }[SkillSource];

/** The options of agents(). An annotation without Name covers the agents aqt-rig ships; AgentsOptions<"cursor"> also takes another. */
export interface AgentsOptions<Name extends string = keyof ShippedOptions> {
  /** One Markdown file of the repo, linked as each agent's own instructions. */
  readonly instructions: RepoPath;
  /** The agents to set up, by name, each with its own options. Nothing is linked or written for any other. */
  readonly for: { readonly [N in Name]?: N extends keyof ShippedOptions ? ShippedOptions[N] : AgentOptions };
  /** A folder of the repo, linked as the subagents folder of each agent that has one. */
  readonly subagents?: RepoPath;
  /**
   * Where the shared skills are, the skills no agent gets, on top of each agent's own exclude, and the command a skill
   * needs. Each agent with a skills folder gets the skills in from, which an agent's own skills option narrows. false
   * links no shared skill.
   */
  readonly skills: SharedSkills | false;
  /** MCP servers by name, set as one key in each agent's own config file. */
  readonly mcp?: { readonly [name: string]: McpServer };
  /**
   * A model gateway, such as LiteLLM or a proxy of your own, that each agent sends its model requests to.
   * It writes only the gateway's address and the key you put into the repo's secrets: it never copies,
   * stores or moves an agent's subscription login.
   */
  readonly gateway?: Gateway;
}

// A profile can call agents() separately for agents with different instructions.
type SkillRequest = { agent: string; selection: string; options: SkillsOptions };
const skillFolders = new WeakMap<Machine, Map<HomePath, SkillRequest>>();

function linkSkills(m: Machine, agent: string, dir: HomePath, from: SkillSource, options: SkillsOptions) {
  const folders = skillFolders.get(m) ?? new Map<HomePath, SkillRequest>();
  const patterns = (list: readonly string[] = []) => [...new Set(list)].sort();
  const requires = Object.entries(options.requires ?? {}).sort();
  const selection = JSON.stringify([from, patterns(options.only), patterns(options.exclude), requires]);
  const previous = folders.get(dir);
  if (previous && previous.selection !== selection) {
    throw new Error(`agents(): ${previous.agent} and ${agent} share ${dir} but request different skills. Use the same from, only, exclude and requires or set skills: false on one agent.`);
  }
  const request = previous ?? { agent, selection, options };
  m.skills(dir, from, request.options);
  folders.set(dir, request);
  skillFolders.set(m, folders);
}

/** Sets up each agent of options.for: its instructions, skills, subagents, settings, MCP servers and gateway. */
export function agents<Name extends keyof ShippedOptions | (string & {})>(m: Machine, options: AgentsOptions<Name>): void {
  const shared = options.skills;
  if (shared !== false && typeof shared?.from !== "string") {
    throw new Error('agents(): skills names the folder of the repo that holds the shared skills, as in skills: { from: "common/agents/skills" }, or is false for none');
  }
  const { exclude = [], requires } = shared || {};
  const { url, ...apis } = options.gateway ?? {};
  const gatewayOfAll: Gateway = { ...(url && { anthropic: url, openai: `${url}/v1` as Url }), ...apis };
  const mcpWriters: NonNullable<Adapter["mcp"]>[] = [];
  const entries: { readonly [name: string]: ShippedOptions[keyof ShippedOptions] | AgentOptions | undefined } = options.for;
  for (const [name, entry] of Object.entries(entries)) {
    if (!entry) continue;
    const a = { ...shipped[name], ...entry };
    if (!a.instructionsFile) throw new Error(`agents(): aqt-rig knows no agent ${name}; give it instructionsFile, and skillsDir if it reads skills`);
    if (entry.skills && !a.skillsDir) throw new Error(`agents(): ${name} has no skills folder; give it skillsDir, or leave out its skills`);
    if (entry.settings && !a.settingsFile) throw new Error(`agents(): ${name} has no settings file; give it settingsFile, or leave out its settings`);

    m.link(a.instructionsFile, options.instructions);
    if (shared && a.skillsDir && a.skills !== false) {
      const { only, exclude: own = [] } = a.skills ?? {};
      linkSkills(m, name, a.skillsDir, shared.from, { ...(only && { only }), exclude: [...exclude, ...own], ...(requires && { requires }) });
    }
    if (options.subagents && a.subagentsDir) m.link(a.subagentsDir, options.subagents);
    if (a.settings && a.settingsFile) write(m, { file: a.settingsFile, keys: a.settings });
    const gateway = options.gateway && a.gateway && a.gateway(gatewayOfAll);
    if (gateway) write(m, gateway);
    // OpenCode 1 rejects a leftover providers key. Format v1 writes provider instead, and a JSON
    // key stays when Rig stops managing it, so this step takes the old gateway entries with it.
    if (gateway && name === "opencode" && (a as Partial<OpencodeAdapter>).format === "v1") {
      m.step("opencode-v1-providers", {
        check: shell`sh lib/agents/drop-stale-providers.sh check`,
        run: shell`sh lib/agents/drop-stale-providers.sh`,
      });
    }
    if (a.mcp) mcpWriters.push(a.mcp.bind(a));
  }

  for (const [name, server] of Object.entries(options.mcp ?? {})) {
    // The name is a file name and a word of a shell command.
    if (!/^[A-Za-z0-9_-]+$/.test(name)) throw new Error(`agents(): the MCP server name ${JSON.stringify(name)} must be letters, digits, - and _`);
    if (server.token && mcpWriters.length > 0) m.text(tokenFile(name), server.token);
    for (const mcp of mcpWriters) write(m, mcp(name, server, m.os));
  }
}

function write(m: Machine, { file, keys }: { readonly file: HomePath; readonly keys: Keys | Setting<Keys> | ClaudeKeys }) {
  // Claude's settings may hold null, which aqt-rig refuses in a TOML file with an error of its own.
  if (file.endsWith(".toml")) m.toml(file, keys as Keys | Setting<Keys>);
  else m.json(file, keys);
}
