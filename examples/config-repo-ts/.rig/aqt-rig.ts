// Written by aqt-rig build from aqt-rig's own types and .env.schema. Do not edit.

/** The operating system a profile is for. */
export type OS = "linux" | "mac" | "windows";

/** A path in the home folder, such as ~/.gitconfig. */
export type HomePath = "~" | `~/${string}`;

/** A shell command that runs when its check fails. Without a check, `command -v <name>` is the check. */
export interface Step {
  readonly name: string;
  readonly run: string;
  readonly check?: string;
}

/** What a module asks of a machine. Paths on the right are relative to the folder of the file that calls module(). */
export interface ModuleSpec {
  /** Modules this one builds on. They apply first, and a profile applies each module once. */
  readonly use?: readonly Module[];
  /** Steps that run before linking. */
  readonly install?: readonly Step[];
  /** Links in the home folder to files in the repo. */
  readonly link?: { readonly [target: `~/${string}`]: string };
  /** Files in the home folder rendered from templates in the repo. */
  readonly generate?: { readonly [target: `~/${string}`]: string };
  /** Folders whose dead links into the repo are removed. */
  readonly clean?: readonly HomePath[];
  /** Steps that run after linking. */
  readonly afterLink?: readonly Step[];
}

declare const moduleBrand: unique symbol;

/** A module made by module(). Export it, so it is named after its export in rig.lock.yaml. */
export interface Module {
  readonly [moduleBrand]: true;
}

/** A profile: the OS it is for, the modules it applies in order, and values for templates. */
export interface Profile {
  readonly os: OS;
  readonly use: readonly Module[];
  readonly vars?: Vars;
}

/** An agent that gets the shared skills, one link per skill in its folder. */
export interface SkillAgent {
  /** Its skills folder; ~/.<name>/skills when left out. */
  readonly dir?: `~/${string}`;
  /** Glob patterns of skill names it leaves out. */
  readonly exclude?: readonly string[];
}

/** Where the shared skills are, which agent gets which, and the command a skill needs. */
export interface Skills {
  /** A folder of the repo whose folders with a SKILL.md are the skills; common/agents/skills when left out. */
  readonly source?: string;
  readonly agents?: { readonly [name: string]: SkillAgent };
  /** A skill, and the command that must be on the tool path before any agent gets it. */
  readonly requires?: { readonly [skill in SkillName]?: string };
}

declare const rigBrand: unique symbol;

/** What rig.ts exports by default. */
export interface Rig {
  readonly [rigBrand]: true;
}

const MODULE = Symbol.for("aqt-rig.module");
const RIG = Symbol.for("aqt-rig.rig");
const counts = new Map<string, number>();

/** Declares a module. Pass import.meta, so its paths are relative to this file's folder. */
export function module(meta: ImportMeta, spec: ModuleSpec): Module {
  const index = (counts.get(meta.url) ?? 0) + 1;
  counts.set(meta.url, index);
  return { [MODULE]: { url: meta.url, index, spec } } as unknown as Module;
}

/** Declares the profiles, and the one each OS uses until aqt-rig init --profile picks another. */
export function rig<const O extends Record<string, OS>>(spec: {
  readonly profiles: { readonly [K in keyof O]: Profile & { readonly os: O[K] } };
  readonly default?: { readonly [S in OS]?: { [K in keyof O]: O[K] extends S ? K : never }[keyof O] };
  readonly skills?: Skills;
}): Rig {
  return { [RIG]: true, ...spec } as unknown as Rig;
}

/** Values for templates. A profile's vars win over .env.local on its machines. */
export interface Vars {
  /** Your email for git commits */
  readonly GIT_EMAIL?: string;
}

/** The skills in the repo's sync.commit folders and common/agents/skills. */
export type SkillName = "pdf-tools" | "review";
