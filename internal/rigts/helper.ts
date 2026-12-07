/** The operating system a profile is for. */
export type OS = "linux" | "mac" | "windows";

/** A path in the home folder, such as ~/.gitconfig. */
export type HomePath = `~/${string}`;

declare const holds: unique symbol;
declare const sensitivity: unique symbol;

/** A value aqt-rig fills in on the machine when it applies. The build never sees it. */
export interface Ref<T, S extends "public" | "secret"> {
  readonly [holds]: T;
  readonly [sensitivity]: S;
}

/** A value of this machine that may be shown: from .env.schema, .env.local, or a fact such as m.home. */
export interface Var<T> extends Ref<T, "public"> {
  /** Holds on a machine whose value is `value`. m.when decides it at apply. */
  is(value: T): Condition;
}

/** A value .env.schema lets a machine leave unset. Give it a fallback before it goes into a file. */
export interface OptionalVar<T> {
  or(fallback: Val<T>): Var<T>;
  is(value: T): Condition;
}

/** A sensitive value. It goes into the content of a file and nowhere else: not a command, not a comparison. */
export type Secret<T = string> = Ref<T, "secret">;

/** A literal, or a public value of the machine. */
export type Val<T> = T | Var<T>;

declare const conditionBrand: unique symbol;

/** Something only the machine can decide, such as vars.GIT_SIGNING_FORMAT.is("ssh"). */
export interface Condition {
  readonly [conditionBrand]: true;
}

declare const checkBrand: unique symbol;
declare const shellBrand: unique symbol;

/** What a step asks before it runs. The step runs when the check fails. */
export interface Check<Sh extends "sh" | "pwsh" = "sh" | "pwsh"> {
  readonly [checkBrand]: true;
  readonly [shellBrand]: Sh;
}

/** A command. As a check it passes when it exits 0. */
export interface Command<Sh extends "sh" | "pwsh" = "sh" | "pwsh"> extends Check<Sh> {
  readonly command: true;
}

/** A command whose text rig.ts holds, `shell` or `pwsh`, so aqt-rig can keep it on the machine. */
export interface Inline<Sh extends "sh" | "pwsh" = "sh" | "pwsh"> extends Command<Sh> {
  readonly inline: true;
}

/** The step a profile runs when `check` fails. */
export interface Step<O extends OS> {
  /** Public values of the machine its check and command get in their environment, as "$NAME" in bash and $env:NAME in PowerShell. */
  readonly env?: { readonly [name: string]: Val<string | number | boolean> };
  readonly check: Check<ShellOf<O>>;
  readonly run: Command<ShellOf<O>>;
  /** Removes what `run` installed, once the step is no longer declared for the machine. It runs only when aqt-rig ran `run` here. */
  readonly undo?: Inline<ShellOf<O>>;
}

type ShellOf<O extends OS> = O extends "windows" ? "sh" | "pwsh" : "sh";

/** What a file aqt-rig writes may hold: literals, and values of the machine. A key whose value is undefined is left out, as JSON.stringify leaves it out. */
export type DocValue =
  | Val<string>
  | Val<number>
  | Val<boolean>
  | Secret<string | number | boolean>
  | null
  | readonly DocValue[]
  | { readonly [key: string]: DocValue | undefined };

/** T, with a value of the machine allowed wherever T has a string, a number or a boolean. */
export type Doc<T> = T extends string | number | boolean
  ? Val<T> | Secret<T>
  : T extends null | undefined
    ? T
    : T extends readonly (infer E)[]
      ? readonly Doc<E>[]
      : T extends object
        ? { readonly [K in keyof T]: Doc<T[K]> }
        : never;

/**
 * The type of a JSON file by its path. A repo adds its own, which wins over the one aqt-rig knows:
 * declare module "aqt-rig" { interface JsonFiles { "~/.config/app/settings.json": AppSettings } }
 */
export interface JsonFiles {}

/** The type of a TOML file by its path, as JsonFiles. */
export interface TomlFiles {}

/** A value of a file that holds only text, INI and git config. A number or a boolean is written as its text. */
type Scalar = Val<string> | Val<number> | Val<boolean> | Secret<string | number | boolean>;

/** What a TOML file may hold: what JSON may, but null. A list, a list of tables included, is one value. */
export type TomlValue = Scalar | readonly TomlValue[] | { readonly [key: string]: TomlValue | undefined };

/** An INI file in the shape of .npmrc: keys at the top, and [section]s of keys. */
export type IniDoc = { readonly [key: string]: Scalar | undefined | { readonly [key: string]: Scalar | undefined } };

/** A git config variable: a value, or a list for a variable set once per item. An empty list writes no variable. */
export type GitVariable = Scalar | readonly Scalar[];

/** A git config file: [section]s that hold variables, and [section "subsection"]s that hold variables. */
export type GitConfigDoc = {
  readonly [section: string]: { readonly [name: string]: GitVariable | undefined | { readonly [name: string]: GitVariable | undefined } } | undefined;
};

type FileDoc<P, Own, Known, Rest> = P extends keyof Own ? Doc<Own[P]> : P extends keyof Known ? Doc<Known[P]> : Rest;

/** A link whose source sync commits by itself when it changes. */
export interface LinkOptions {
  readonly sync?: boolean;
}

interface Common<O extends OS> {
  /** The OS of the profile. A plain value: rig.ts may branch on it. */
  readonly os: O;
  /** The home folder on the machine, as an absolute path. */
  readonly home: Var<string>;
  /** The name of the user aqt-rig runs as. */
  readonly user: Var<string>;
  readonly hostname: Var<string>;
  readonly arch: Var<"amd64" | "arm64">;

  /** Makes `target` a link to a file or folder of the repo, so an edit of either is an edit of the repo. */
  link(target: HomePath, source: RepoPath, options?: LinkOptions): void;
  /** Removes dead links into the repo from these folders. */
  clean(...folders: ("~" | HomePath)[]): void;
  /** Sets these keys in a JSON file. aqt-rig owns the keys a profile sets; the app keeps every other key. */
  json<P extends HomePath>(target: P, doc: FileDoc<P, JsonFiles, KnownJsonFiles, { readonly [key: string]: DocValue | undefined }>): void;
  /** Sets these keys in a TOML file, keeping its comments and layout. The app keeps every other key. */
  toml<P extends HomePath>(target: P, doc: FileDoc<P, TomlFiles, KnownTomlFiles, { readonly [key: string]: TomlValue | undefined }>): void;
  /** Writes a whole INI file such as ~/.npmrc from these keys. aqt-rig owns the file, as with m.text. */
  ini(target: HomePath, doc: IniDoc): void;
  /** Writes a whole git config file from these variables. aqt-rig owns the file, as with m.text; include it from a hand-written one. */
  gitconfig(target: HomePath, doc: GitConfigDoc): void;
  /** Writes a whole file. For a format aqt-rig cannot write key by key. */
  text(target: HomePath, content: Val<string> | Secret<string>): void;
  /** Runs a command when its check fails. A name is used once in a profile. */
  step(name: string, step: Step<O>): void;
  /** Makes the calls of `body` hold only on a machine where `condition` does. Decided at apply. */
  when(condition: Condition, body: () => void): void;
}

export interface Linux extends Common<"linux"> {
  /** Whether this Linux runs inside Windows, as WSL. */
  readonly wsl: Var<boolean>;
}
export interface Mac extends Common<"mac"> {}
export interface Windows extends Common<"windows"> {}

/** The machine a module sets up. Take Mac, Windows or Linux instead to use what only that OS has. */
export type Machine = Linux | Mac | Windows;

declare const profileBrand: unique symbol;

/** A profile made by profile(). */
export interface Profile<O extends OS> {
  readonly [profileBrand]: O;
}

/** A skill, or a glob pattern of skill names. */
export type SkillPattern = SkillName | `${string}*${string}` | `${string}?${string}` | `${string}[${string}`;

/** An agent that gets the shared skills, one link per skill in its folder. */
export interface SkillAgent {
  /** Its skills folder. aqt-rig knows those of claude, codex and opencode; any other agent's is ~/.<name>/skills. */
  readonly dir?: HomePath;
  /** The skills it gets; every skill when left out or empty. */
  readonly only?: readonly SkillPattern[];
  /** The skills it leaves out, also when only names them. */
  readonly exclude?: readonly SkillPattern[];
}

/** Which agent gets which shared skill, and the command a skill needs. Where the skills are is skills.source in rig.yaml. */
export interface Skills {
  /** The agents by program, such as claude, codex or opencode. */
  readonly agents?: { readonly [name: string]: SkillAgent };
  /** A skill, and the command that must be on the tool path before any agent gets it. */
  readonly requires?: { readonly [skill in SkillName]?: string };
}

/** A check or a command of a step as a plugin sees it: what it is, and its text, path, name or URL. */
export interface PlannedAction {
  readonly kind: "isLink" | "exists" | "onPath" | "unchanged" | "shell" | "pwsh" | "script" | "installer";
  readonly text: string;
}

interface Planned {
  /** Where rig.ts made the call, as file:line:column. */
  readonly at: string;
  /** The plugin whose profile hook made the call, when one did. */
  readonly plugin?: string;
}

export interface PlannedLink extends Planned {
  readonly target: string;
  readonly source: string;
  readonly sync: boolean;
}

/** One m.json, m.toml, m.ini, m.gitconfig or m.text call. A file several calls set comes once per call. */
export interface PlannedFile extends Planned {
  readonly target: string;
  readonly format: "json" | "toml" | "ini" | "gitconfig" | "text";
}

export interface PlannedStep extends Planned {
  readonly name: string;
  readonly check: PlannedAction;
  readonly run: PlannedAction;
  readonly undo?: PlannedAction;
}

export interface PlannedClean extends Planned {
  readonly folders: readonly string[];
}

/** What every hook of a plugin gets last: the profile it runs for, and where it reports a problem. */
export interface PluginPlan {
  readonly profile: string;
  readonly os: OS;
  /** Reports a problem with what the hook looks at. validate lists it with the line, and nothing is applied while it stands. */
  problem(message: string): void;
}

/**
 * Experimental: hooks into the plan of every profile, which may change in any release.
 * The profile hook runs after a profile's own function and adds calls as a module does. Then every
 * call of the profile, whoever made it, goes once to the hook named like its kind, which may report
 * a problem. A hook changes or removes no call.
 */
export interface Plugin {
  /** Names the plugin in a problem it reports and in aqt-rig why. */
  readonly name: string;
  // Properties and not methods, so that a hook which takes less than it gets, such as a Linux, is a type error.
  readonly profile?: (m: Machine, plan: PluginPlan) => void;
  readonly link?: (link: PlannedLink, plan: PluginPlan) => void;
  readonly file?: (file: PlannedFile, plan: PluginPlan) => void;
  readonly step?: (step: PlannedStep, plan: PluginPlan) => void;
  readonly clean?: (clean: PlannedClean, plan: PluginPlan) => void;
}

declare const rigBrand: unique symbol;

/** What rig.ts exports by default. */
export interface Rig {
  readonly [rigBrand]: true;
}

// ---- What runs. Everything above is types, which the build removes. ----

type Encoded = string | number | boolean | null | Encoded[] | { [key: string]: Encoded };

interface RefData {
  readonly sensitive: boolean;
  readonly encoded: { [key: string]: Encoded };
}

const REF = Symbol("aqt-rig.ref");
const CONDITION = Symbol("aqt-rig.condition");
const CHECK = Symbol("aqt-rig.check");
const PROFILE = Symbol("aqt-rig.profile");
const RIG = Symbol.for("aqt-rig.rig");

// A public value that lands in a plain string, as in `${vars.EDITOR_PATH} --wait`, leaves a mark
// there, which encode() turns back into the value. The marks are private-use characters.
const OPEN = "";
const CLOSE = "";
const marked: RefData[] = [];

function fail(message: string): never {
  throw new Error(`aqt-rig: ${message}`);
}

function refOf(value: unknown): RefData | undefined {
  return typeof value === "object" && value !== null ? (value as { [REF]?: RefData })[REF] : undefined;
}

function makeRef(what: string, sensitive: boolean, encoded: { [key: string]: Encoded }, more: object = {}): object {
  const data: RefData = { sensitive, encoded };
  const asText = sensitive
    ? () => fail(`${what} is a secret, so it cannot become part of a plain string; write fmt\`...\${${what}}\` where a file's content takes it`)
    : () => {
        marked.push(data);
        return `${OPEN}${marked.length - 1}${CLOSE}`;
      };
  return Object.freeze({
    [REF]: data,
    toString: asText,
    toJSON: () => fail(`${what} is known only on the machine, so JSON.stringify cannot read it`),
    ...more,
  });
}

function isCondition(what: string, encoded: { [key: string]: Encoded }) {
  return (value: unknown) => {
    if (typeof value !== "string" && typeof value !== "number" && typeof value !== "boolean") {
      fail(`${what}.is() compares with a string, a number or a boolean`);
    }
    return Object.freeze({ [CONDITION]: { is: [{ $rig: encoded }, value] } });
  };
}

function publicRef(what: string, encoded: { [key: string]: Encoded }): object {
  return makeRef(what, false, encoded, { is: isCondition(what, encoded) });
}

function named(kind: "var" | "secret", make: (name: string) => object): object {
  const made = new Map<string, object>();
  return new Proxy(Object.create(null), {
    get(_, name) {
      if (typeof name !== "string") return undefined;
      if (!made.has(name)) made.set(name, make(name));
      return made.get(name);
    },
    set: () => fail(`${kind === "var" ? "vars" : "secret"} is read only: .env.schema declares the values, and .env.local sets them`),
  });
}

/** The public values .env.schema declares, by name. */
export const vars = named("var", (name) => {
  const what = `vars.${name}`;
  return makeRef(what, false, { var: name }, {
    is: isCondition(what, { var: name }),
    or: (fallback: unknown) => publicRef(`${what}.or(...)`, { var: name, or: encode(fallback, `the fallback of ${what}`, false) }),
  });
}) as { readonly [K in keyof Vars]-?: undefined extends Vars[K] ? OptionalVar<NonNullable<Vars[K]>> : Var<Vars[K]> };

/** The sensitive values .env.schema declares, by name. */
export const secret = named("secret", (name) => makeRef(`secret.${name}`, true, { secret: name })) as {
  readonly [K in keyof Secrets]-?: Secret<NonNullable<Secrets[K]>>;
};

function template(strings: readonly string[], values: readonly unknown[], where: string, secrets: boolean) {
  let sensitive = false;
  const parts: Encoded[] = [];
  strings.forEach((text, i) => {
    for (const part of splitMarks(text, where)) parts.push(part);
    if (i < values.length) {
      const value = values[i];
      if (refOf(value)?.sensitive) sensitive = true;
      if (typeof value !== "string" && typeof value !== "number" && !refOf(value)) {
        fail(`${where} takes a string, a number or a value of the machine between its texts`);
      }
      parts.push(encode(value, where, secrets));
    }
  });
  return { sensitive, parts };
}

/**
 * Text with values of the machine in it. With a secret in it the whole text is a secret.
 * fmt`Bearer ${secret.TOKEN}`
 */
export function fmt(strings: TemplateStringsArray, ...values: Val<string | number>[]): Var<string>;
export function fmt(strings: TemplateStringsArray, ...values: (Val<string | number> | Secret<string | number>)[]): Secret<string>;
export function fmt(strings: TemplateStringsArray, ...values: unknown[]): unknown {
  const { sensitive, parts } = template(strings, values, "fmt`...`", true);
  return sensitive ? makeRef("fmt`...`", true, { fmt: parts }) : publicRef("fmt`...`", { fmt: parts });
}

function check(encoded: { [key: string]: Encoded }): object {
  return Object.freeze({ [CHECK]: encoded });
}

function command(kind: "shell" | "pwsh") {
  // The text as written, but for \${ and \`, whose backslash only TypeScript needs.
  const written = (raw: string | undefined) => (raw ?? "").replace(/\\(`|\$\{)/g, "$1");
  return (strings: TemplateStringsArray, ...values: unknown[]) => {
    const where = `${kind}\`...\``;
    let text = written(strings.raw[0]);
    for (let i = 0; i < values.length; i++) {
      const value = values[i];
      if (refOf(value)) fail(`${where} cannot hold a value of the machine, which only apply knows: name it in the step's env, as env: { NAME: vars.NAME }, and read "$NAME"`);
      if (typeof value !== "string" && (typeof value !== "number" || !Number.isFinite(value))) fail(`${where} takes a string or a number between its texts`);
      text += String(value) + written(strings.raw[i + 1]);
    }
    if (text.includes(OPEN) || text.includes(CLOSE)) fail(`${where} holds a value of the machine in a string, which only apply knows: name it in the step's env, and read "$NAME"`);
    return check({ [kind]: text });
  };
}

/** A command for bash. On Windows it runs in Git Bash. A string or a number of rig.ts becomes its text; a value of the machine goes in the step's env. */
export const shell = command("shell") as (strings: TemplateStringsArray, ...values: (string | number)[]) => Inline<"sh">;
/** A command for PowerShell. A Windows profile's steps take it. */
export const pwsh = command("pwsh") as (strings: TemplateStringsArray, ...values: (string | number)[]) => Inline<"pwsh">;

/** A script of the repo, run with bash from the repo root. */
export function script(path: RepoPath): Command<"sh"> {
  return check({ script: text(path, "script()") }) as Command<"sh">;
}

/** An installer from the web, downloaded over HTTPS and run with bash. */
export function installer(url: `https://${string}`): Command<"sh"> {
  if (!text(url, "installer()").startsWith("https://")) fail(`installer() takes an https:// URL, not ${url}`);
  return check({ installer: url }) as Command<"sh">;
}

/** Passes when `path` is a link. */
export function isLink(path: HomePath): Check<"sh"> {
  return check({ isLink: text(path, "isLink()") }) as Check<"sh">;
}

/** Passes when `path` exists. */
export function exists(path: HomePath): Check<"sh"> {
  return check({ exists: text(path, "exists()") }) as Check<"sh">;
}

/** Passes when `command` is on the tool path. */
export function onPath(command: string): Check<"sh"> {
  return check({ onPath: text(command, "onPath()") }) as Check<"sh">;
}

/** Passes while this file or folder of the repo is as it was when the step last succeeded. */
export function unchanged(path: RepoPath): Check<"sh"> {
  return check({ unchanged: text(path, "unchanged()") }) as Check<"sh">;
}

function text(value: unknown, where: string): string {
  if (typeof value !== "string" || value === "") fail(`${where} takes a text that is not empty`);
  if (value.includes(OPEN) || value.includes(CLOSE)) fail(`${where} takes a text the build knows, not a value of the machine`);
  return value;
}

function splitMarks(value: string, where: string): Encoded[] {
  const parts: Encoded[] = [];
  let rest = value;
  for (;;) {
    const open = rest.indexOf(OPEN);
    if (open < 0) break;
    const close = rest.indexOf(CLOSE, open);
    const data = close < 0 ? undefined : marked[Number(rest.slice(open + 1, close))];
    if (!data || !/^\d+$/.test(rest.slice(open + 1, close))) {
      fail(`${where} holds a value of the machine that was changed as text; only \`\${...}\` and fmt can place one`);
    }
    if (open > 0) parts.push(rest.slice(0, open));
    parts.push({ $rig: data.encoded });
    rest = rest.slice(close + 1);
  }
  if (rest.includes(CLOSE)) fail(`${where} holds a value of the machine that was changed as text; only \`\${...}\` and fmt can place one`);
  if (rest !== "" || parts.length === 0) parts.push(rest);
  return parts;
}

// encode turns what rig.ts passed into what the plan holds: JSON, with {"$rig": ...} for a value
// of the machine.
function encode(value: unknown, where: string, secrets: boolean): Encoded {
  const ref = refOf(value);
  if (ref) {
    if (ref.sensitive && !secrets) fail(`${where} cannot take a secret`);
    return { $rig: ref.encoded };
  }
  switch (typeof value) {
    case "string": {
      const parts = splitMarks(value, where);
      return parts.length === 1 && typeof parts[0] === "string" ? parts[0] : { $rig: { fmt: parts } };
    }
    case "number":
      if (!Number.isFinite(value)) fail(`${where} holds ${value}, which no file can hold`);
      return value;
    case "boolean":
      return value;
    case "object": {
      if (value === null) return null;
      if (Array.isArray(value)) return value.map((item, i) => encode(item, `${where}[${i}]`, secrets));
      const proto = Object.getPrototypeOf(value);
      if (proto !== Object.prototype && proto !== null) fail(`${where} holds an object that is not plain data`);
      const out: { [key: string]: Encoded } = Object.create(null);
      for (const [key, item] of Object.entries(value)) {
        if (key === "$rig") fail(`${where} has a key named $rig, which aqt-rig keeps for itself`);
        if (key.includes(OPEN) || key.includes(CLOSE)) fail(`${where} has a key that holds a value of the machine, which only apply knows; a key is text the build knows`);
        if (item === undefined) continue;
        out[key] = encode(item, `${where}.${key}`, secrets);
      }
      return out;
    }
  }
  return fail(`${where} holds a ${typeof value}, which no file can hold`);
}

type Call = { [key: string]: Encoded };

interface Recorder {
  readonly os: OS;
  readonly calls: Call[];
  readonly conditions: Encoded[];
  open: boolean;
  /** The plugin whose profile hook runs, which marks every call recorded meanwhile. */
  plugin?: string;
}

// sites() names where rig.ts stands, innermost call first, as file:line:column in the repo, without
// the frames of this file. The engine sets it before rig.ts runs, so profile() can record its own.
// The helper takes it off globalThis, so rig.ts has only the globals of the language.
const engine = globalThis as { [key: symbol]: unknown };
let sites: () => string[] = (engine[Symbol.for("aqt-rig.sites")] as (() => string[]) | undefined) ?? (() => []);
delete engine[Symbol.for("aqt-rig.sites")];

// late is the first call made after its profile was read. A promise would swallow the error such a
// call throws, so the plan reports it once the promises have run.
let late: string | undefined;

function record(recorder: Recorder, id: string, call: Call) {
  const [at = "", ...via] = sites();
  const entry: Call = { id, at, via, ...call };
  if (recorder.conditions.length > 0) entry.when = [...recorder.conditions];
  if (recorder.plugin !== undefined) entry.plugin = recorder.plugin;
  recorder.calls.push(entry);
}

function homePath(value: unknown, where: string, allowHome = false): string {
  const path = text(value, where);
  if (path !== "~" || !allowHome) {
    if (!path.startsWith("~/") || path === "~/") fail(`${where} takes a path under ~/, not ${path}`);
  }
  return path;
}

function checkOf(value: unknown, where: string, os: OS): { [key: string]: Encoded } {
  const encoded = typeof value === "object" && value !== null ? (value as { [CHECK]?: { [key: string]: Encoded } })[CHECK] : undefined;
  if (!encoded) fail(`${where} takes isLink(), exists(), onPath(), unchanged(), shell\`...\`, script() and their like, not a bare ${typeof value}`);
  if ("pwsh" in encoded && os !== "windows") fail(`${where} is PowerShell, which only a Windows profile's steps run`);
  return encoded;
}

function envOf(env: unknown, where: string): { [name: string]: Encoded } {
  if (typeof env !== "object" || env === null || Array.isArray(env)) fail(`${where}: env is an object of names and values`);
  const out: { [name: string]: Encoded } = Object.create(null);
  for (const [name, value] of Object.entries(env)) {
    if (value === undefined) continue;
    if (typeof value === "object" && !refOf(value)) fail(`${where}: env.${name} is a string, a number, a boolean or a public value of the machine`);
    out[name] = encode(value, `${where}: env.${name}`, false);
  }
  return out;
}

function machine(recorder: Recorder): Machine {
  const fact = (name: string) => publicRef(`m.${name}`, { fact: name });
  const file = (format: string) => (target: unknown, doc: unknown) => {
    const where = `m.${format}()`;
    const path = homePath(target, where);
    record(recorder, `file:${path}`, { kind: "file", format, target: path, doc: encode(doc, path, true) });
  };
  const m = {
    os: recorder.os,
    home: fact("home"),
    user: fact("user"),
    hostname: fact("hostname"),
    arch: fact("arch"),
    ...(recorder.os === "linux" && { wsl: fact("wsl") }),
    link(target: unknown, source: unknown, options?: unknown) {
      const path = homePath(target, "m.link()");
      const call: Call = { kind: "link", target: path, source: text(source, "m.link()") };
      if (options !== undefined) {
        const sync = syncOf(options);
        if (sync !== undefined) call.sync = sync;
      }
      record(recorder, `link:${path}`, call);
    },
    clean(...folders: unknown[]) {
      record(recorder, `clean:${recorder.calls.length}`, {
        kind: "clean",
        folders: folders.map((folder) => homePath(folder, "m.clean()", true)),
      });
    },
    json: file("json"),
    toml: file("toml"),
    ini: file("ini"),
    gitconfig: file("gitconfig"),
    text: file("text"),
    step(name: unknown, step: { env?: unknown; check?: unknown; run?: unknown; undo?: unknown }) {
      const where = `m.step(${JSON.stringify(name)})`;
      for (const key of typeof step === "object" && step !== null ? Object.keys(step) : []) {
        if (key !== "env" && key !== "check" && key !== "run" && key !== "undo") fail(`${where} takes env, check, run and undo, not ${key}`);
      }
      const run = checkOf(step?.run, `${where}: run`, recorder.os);
      if ("isLink" in run || "exists" in run || "onPath" in run || "unchanged" in run) fail(`${where}: run takes a command, not a check`);
      const undo = step.undo === undefined ? undefined : checkOf(step.undo, `${where}: undo`, recorder.os);
      if (undo && !("shell" in undo) && !("pwsh" in undo)) fail(`${where}: undo takes shell\`...\` or pwsh\`...\`, whose text aqt-rig keeps on the machine, not ${Object.keys(undo)[0]}()`);
      record(recorder, `step:${text(name, "m.step()")}`, {
        kind: "step",
        name: name as string,
        ...(step.env !== undefined && { env: envOf(step.env, where) }),
        check: checkOf(step.check, `${where}: check`, recorder.os),
        run,
        ...(undo && { undo }),
      });
    },
    when(condition: unknown, body: unknown) {
      const encoded = typeof condition === "object" && condition !== null ? (condition as { [CONDITION]?: Encoded })[CONDITION] : undefined;
      if (!encoded) fail("m.when() takes a condition such as vars.NAME.is(value)");
      if (typeof body !== "function") fail("m.when() takes a function as its second argument");
      recorder.conditions.push(encoded);
      try {
        notAsync(body(), "m.when()");
      } finally {
        recorder.conditions.pop();
      }
    },
  };
  // The build does not check types, and JavaScript drops an argument a function does not take.
  for (const [key, call] of Object.entries(m)) {
    if (typeof call !== "function") continue;
    (m as { [key: string]: unknown })[key] = (...args: unknown[]) => {
      if (!recorder.open) {
        const message = `m.${key}() was called after its profile was read; a profile's calls happen while its function runs`;
        late ??= `${message} at ${sites()[0] ?? ""}`;
        fail(message);
      }
      if (key !== "clean" && args.length > call.length) fail(`m.${key}() takes ${call.length} arguments, not ${args.length}`);
      return call(...args);
    };
  }
  return Object.freeze(m) as unknown as Machine;
}

function syncOf(options: unknown): boolean | undefined {
  if (typeof options !== "object" || options === null || Array.isArray(options)) fail("m.link() takes its options as an object");
  let sync: boolean | undefined;
  for (const [key, value] of Object.entries(options)) {
    if (key !== "sync") fail(`m.link() takes sync as its one option, not ${key}`);
    if (value !== undefined && typeof value !== "boolean") fail("m.link(): sync is true or false");
    sync = value;
  }
  return sync;
}

function notAsync(result: unknown, what: string) {
  if (typeof result === "object" && result !== null && typeof (result as { then?: unknown }).then === "function") {
    fail(`${what} got an async function; its calls must all happen before it returns`);
  }
}

/** Declares a profile: the OS it is for, and a function that sets up a machine of that OS by calling modules. */
export function profile<O extends OS>(os: O, body: (m: Extract<Machine, { readonly os: O }>) => void): Profile<O> {
  if (os !== "linux" && os !== "mac" && os !== "windows") fail(`profile(): os: ${String(os)} is none of linux, mac, windows`);
  if (typeof body !== "function") fail("profile() takes a function as its second argument");
  const [at = ""] = sites();
  return Object.freeze({ [PROFILE]: { os, body, at } }) as unknown as Profile<O>;
}

const HOOKS: readonly string[] = ["profile", "link", "file", "step", "clean"];

/** Checks a plugin where it is defined, and gives its hooks their types. rig({ plugins }) takes what this returns, or the object itself. Experimental. */
export function plugin(hooks: Plugin): Plugin {
  const name: unknown = hooks?.name;
  if (typeof name !== "string" || !/^[A-Za-z0-9][A-Za-z0-9._-]*$/.test(name)) {
    fail(`a plugin takes a name of letters, digits, dots, dashes and underscores that starts with a letter or a digit, as in plugin({ name: "no-curl", step(step, plan) { ... } })`);
  }
  // A method of a class is no property of the object, so a misspelt one would go unseen.
  if (Object.getPrototypeOf(hooks) !== Object.prototype) fail(`plugin ${name} is a plain object of hooks, as in plugin({ name, step(step, plan) { ... } }), not an object of a class`);
  const made: { [key: string]: unknown } = { name };
  for (const [key, hook] of Object.entries(hooks)) {
    if (key === "name") continue;
    if (!HOOKS.includes(key)) fail(`plugin ${name} takes the hooks ${HOOKS.join(", ")}, not ${key}`);
    if (hook === undefined) continue;
    if (typeof hook !== "function") fail(`plugin ${name}: ${key} is a function`);
    made[key] = hook;
  }
  return Object.freeze(made) as unknown as Plugin;
}

function pluginsOf(listed: unknown): readonly Plugin[] {
  if (listed === undefined) return [];
  if (!Array.isArray(listed)) fail("rig(): plugins is a list, as in plugins: [noCurl]");
  const plugins = (listed as Plugin[]).map(plugin);
  const names = new Set<string>();
  for (const { name } of plugins) {
    if (names.has(name)) fail(`rig(): plugin ${name} is listed twice`);
    names.add(name);
  }
  return plugins;
}

// oneSpelling is a target as the plan loader spells it: with no empty name and no "." in it.
function oneSpelling(target: Encoded | undefined): string {
  return "~/" + String(target).slice(2).split("/").filter((name) => name !== "" && name !== ".").join("/");
}

function action(encoded: Encoded | undefined): PlannedAction {
  const [[kind, text] = []] = Object.entries(encoded as { [kind: string]: string });
  return Object.freeze({ kind, text }) as PlannedAction;
}

// What a hook sees of a call, by the call's kind. Each is made new from texts, so a hook that
// writes to one changes nothing of the plan.
const PLANNED = {
  link: (call: Call) => ({ target: oneSpelling(call.target), source: call.source, sync: call.sync === true }),
  file: (call: Call) => ({ target: oneSpelling(call.target), format: call.format }),
  step: (call: Call) => ({ name: call.name, check: action(call.check), run: action(call.run), ...(call.undo !== undefined && { undo: action(call.undo) }) }),
  clean: (call: Call) => ({ folders: Object.freeze([...(call.folders as string[])]) }),
};

// runPlugins gives a profile whose own function has run to the plugins. Every profile hook adds
// its calls first, so a hook for a kind of call sees the calls of all of them, wherever its plugin
// is listed. It returns the problems the profile hooks reported; a problem with a call goes on the call.
function runPlugins(plugins: readonly Plugin[], name: string, recorder: Recorder, m: Machine): Encoded[] {
  const ofProfile: Encoded[] = [];
  let found: Encoded[] | undefined;
  const plans = plugins.map((one): PluginPlan =>
    Object.freeze({
      profile: name,
      os: recorder.os,
      problem(message: string) {
        const where = `plugin ${one.name}: plan.problem()`;
        if (!found) {
          late ??= `${where} was called after its hook returned at ${sites()[0] ?? ""}`;
          fail(`${where} was called after its hook returned`);
        }
        found.push({ plugin: one.name, message: text(message, where) });
      },
    }),
  );
  try {
    found = ofProfile;
    plugins.forEach((one, i) => {
      if (!one.profile) return;
      recorder.plugin = one.name;
      notAsync(one.profile(m, plans[i]!), `plugin ${one.name}: profile`);
    });
    recorder.plugin = undefined;
    recorder.open = false;
    for (const call of recorder.calls) {
      const kind = call.kind as keyof typeof PLANNED;
      let seen: Planned | undefined;
      found = [];
      plugins.forEach((one, i) => {
        const hook = one[kind] as ((seen: Planned, plan: PluginPlan) => unknown) | undefined;
        if (!hook) return;
        seen ??= Object.freeze({ ...PLANNED[kind](call), at: call.at, ...(call.plugin !== undefined && { plugin: call.plugin }) }) as Planned;
        notAsync(hook.call(one, seen, plans[i]!), `plugin ${one.name}: ${kind}`);
      });
      if (found.length > 0) call.problems = found;
    }
  } finally {
    recorder.plugin = undefined;
    found = undefined;
  }
  return ofProfile;
}

/** Declares the profiles, and the one each OS uses until aqt-rig init --profile picks another. */
export function rig<const P extends { readonly [name: string]: Profile<OS> }>(spec: {
  readonly profiles: P;
  readonly default?: { readonly [S in OS]?: { [K in keyof P]: P[K] extends Profile<S> ? K : never }[keyof P] };
  readonly skills?: Skills;
  /** Experimental: the plugins, in the order their hooks run. */
  readonly plugins?: readonly Plugin[];
}): Rig {
  for (const key of Object.keys(spec)) {
    if (key !== "profiles" && key !== "default" && key !== "skills" && key !== "plugins") fail(`rig() takes profiles, default, skills and plugins, not ${key}`);
  }
  const [at = ""] = sites();
  // Taken now, so that no hook and no code that runs later can change them.
  const defaults = encode(spec.default ?? {}, "rig(): default", false);
  const skills = spec.skills ? encode(spec.skills, "rig(): skills", false) : undefined;
  // The engine calls this once rig.ts has run, with what names the place of a call, and calls what
  // it returns for the plan once the promises the profiles queued have run.
  const describe = (engineSites: () => string[]) => {
    sites = engineSites;
    const profiles: { [name: string]: Encoded } = Object.create(null);
    const plugins = pluginsOf(spec.plugins);
    for (const [name, declared] of Object.entries(spec.profiles ?? {})) {
      const made = (declared as { [PROFILE]?: { os: OS; body: (m: Machine) => unknown; at: string } } | null)?.[PROFILE];
      if (!made) fail(`profile ${name} is not a profile(os, (m) => { ... })`);
      const recorder: Recorder = { os: made.os, calls: [], conditions: [], open: true };
      let problems: Encoded[] = [];
      try {
        const m = machine(recorder);
        notAsync(made.body(m), `profile ${name}`);
        if (plugins.length > 0) problems = runPlugins(plugins, name, recorder, m);
      } finally {
        recorder.open = false;
      }
      profiles[name] = { os: made.os, at: made.at, calls: recorder.calls, ...(problems.length > 0 && { problems }) };
    }
    const result: { [key: string]: Encoded } = { at, profiles, default: defaults };
    if (skills !== undefined) result.skills = skills;
    return () => {
      if (late) fail(late);
      return result;
    };
  };
  return Object.freeze({ [RIG]: describe }) as unknown as Rig;
}

/** The command whose run an extension follows. */
export type Event = "sync" | "apply" | "upgrade";

// Declared here rather than taken from @types/node, which a config repo need not install.
declare const process: {
  readonly env: { readonly [name: string]: string | undefined };
  readonly stdin: AsyncIterable<Uint8Array>;
};

/** What aqt-rig gives an extension: the command that just ran, and what aqt-rig status --json printed after it. */
export async function readEvent(): Promise<{ event: Event; status: Status }> {
  const event = process.env.AQT_RIG_EVENT;
  if (event !== "sync" && event !== "apply" && event !== "upgrade") {
    throw new Error("aqt-rig: readEvent() reads what aqt-rig gives an extension after sync, apply and upgrade, and AQT_RIG_EVENT is not set");
  }
  const decoder = new TextDecoder();
  let text = "";
  for await (const chunk of process.stdin) text += decoder.decode(chunk, { stream: true });
  text += decoder.decode();
  return { event, status: JSON.parse(text) as Status };
}
