import type { AgentSchemas, Doc } from "aqt-rig";
import type { Schema as BundledClaude } from "./schemas/claude.ts";
import type { Schema as BundledCodex } from "./schemas/codex.ts";

// The editor can supply a newer schema. Older helpers and offline projects have the bundled pair.
declare module "aqt-rig" {
  interface AgentSchemas {}
}
type Claude = AgentSchemas extends { claude: infer S } ? S : BundledClaude;
type Codex = AgentSchemas extends { codex: infer S } ? S : BundledCodex;

type Json = string | number | boolean | null | Json[] | { [key: string]: Json | undefined };
type Toml = string | number | boolean | Toml[] | { [key: string]: Toml | undefined };

// A profile owns individual keys and can leave the rest of a required object to the app.
type Fields<P, Root, Rest> = { [K in keyof P]?: Value<P[K], Root, Rest> };

// Codex mixes reserved options and named roles in the same table. A TypeScript index
// signature has to accept the reserved values too.
type Table<S, Root, Rest> = S extends { properties: infer P }
  ? Fields<P, Root, Rest> & (S extends { additionalProperties: infer Extra extends object }
    ? Record<string, Value<Extra, Root, Rest> | Fields<P, Root, Rest>[keyof P]> : {})
  : Record<string, S extends { additionalProperties: infer Extra } ? Value<Extra, Root, Rest> : Rest>;

type Scalar<K, Rest> = K extends "string" ? string
  : K extends "integer" | "number" ? number
  : K extends "boolean" ? boolean
  : K extends "null" ? null & Rest
  : K extends (infer Kind)[] ? Scalar<Kind, Rest> : Rest;

type Value<S, Root, Rest, Seen = never> =
  S extends { $ref: `#/${infer Group}/${infer Key}` }
    ? S["$ref"] extends Seen ? Rest : Root extends Record<Group, Record<Key, infer V>> ? Value<V, Root, Rest, Seen | S["$ref"]> : Rest
  : S extends { const: infer V } ? V
  : S extends { enum: (infer V)[] } ? V
  : S extends { oneOf: (infer V)[] } | { anyOf: (infer V)[] } | { allOf: [infer V] } ? Value<V, Root, Rest, Seen>
  : S extends { type: "object" } ? Table<S, Root, Rest>
  : S extends { type: "array", items: infer V } ? Value<V, Root, Rest>[]
  : S extends { type: infer Kind } ? Scalar<Kind, Rest>
  : S extends { not: Record<string, never> } | false ? never
  : Rest;

type ClaudeSettings = Fields<Claude["properties"], Claude, Json>;
type CodexConfig = Fields<Codex["properties"], Codex, Toml>;

// Keep literal suggestions while allowing newer agents to accept other settings.
type Hints<T, Other> = { [K in keyof T]: T[K] | Other | (string & {}) } & Record<string, string | Other | undefined>;

/** Settings for ~/.claude/settings.json. */
export type ClaudeKeys = Doc<Hints<ClaudeSettings, Exclude<Json, string>>>;

/** Settings for ~/.codex/config.toml. */
export type CodexKeys = Doc<Hints<CodexConfig, Exclude<Toml, string>>>;

type Checked<Shape, Input> = Doc<Shape> & Record<Exclude<keyof Input, keyof Shape>, never>;

/** Check a Claude literal, or pass typeof settings to check the keys of an imported object too. */
export type KnownClaudeSettings<Input = unknown> = Checked<ClaudeSettings, Input>;

/** Check a Codex literal, or pass typeof settings to check the keys of an imported object too. */
export type KnownCodexSettings<Input = unknown> = Checked<CodexConfig, Input>;
