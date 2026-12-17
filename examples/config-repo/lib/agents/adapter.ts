import type { HomePath, OS, Secret, TomlValue, Var } from "aqt-rig";

/** An address a token may be sent to: HTTPS, or HTTP on this machine. */
export type Url = `https://${string}` | `http://${"localhost" | "127.0.0.1" | "[::1]"}${"" | `:${number}`}${"" | `/${string}`}`;

export interface McpServer {
  /** The server's Streamable HTTP endpoint. */
  readonly url: Url;
  /**
   * Sent as a bearer token. It goes to ~/.config/mcp-tokens/token-<name>, a file of its own that no agent
   * rewrites, and each agent reads it from there.
   */
  readonly token?: Secret<string> | Var<string>;
}

export interface Gateway {
  /**
   * The address of a gateway that serves both APIs there, as CLIProxyAPI does, without a slash at the end. Short for
   * anthropic with this address and openai with it and /v1.
   */
  readonly url?: Url | Var<string>;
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

/** Keys of a file in the home folder, which agents() sets with m.toml for a .toml file and with m.json for any other. */
export interface FileKeys {
  readonly file: HomePath;
  readonly keys: Keys;
}

export type Keys = { readonly [key: string]: TomlValue | undefined };

/** Where one coding agent reads what agents() sets up. A part it leaves undefined is one the agent does not have. */
export interface Adapter {
  /** Where the agent reads the user's own instructions. */
  readonly instructionsFile: HomePath;
  /** The folder of skill links; undefined when the agent has none of its own. */
  readonly skillsDir?: HomePath;
  /** The folder of subagent files; undefined when the agent has none. */
  readonly subagentsDir?: HomePath;
  /** The file an agent's settings option is set in, key by key. */
  readonly settingsFile?: HomePath;
  /** The file and keys that declare one MCP server, in this agent's own format, on a machine of this OS. */
  mcp?(name: string, server: McpServer, os: OS): FileKeys;
  /** The file and keys that point the agent at a model gateway. */
  gateway?(gateway: Gateway): FileKeys | undefined;
}

/** The file an MCP server's token goes to. */
export function tokenFile(name: string): HomePath {
  return `~/.config/mcp-tokens/token-${name}`;
}

/** A command that prints the server's token as a header, which Claude and Codex run with sh and HOME set. */
export function tokenHelper(name: string): string {
  return `printf '{"Authorization":"Bearer %s"}' "$(cat "$HOME/.config/mcp-tokens/token-${name}")"`;
}
