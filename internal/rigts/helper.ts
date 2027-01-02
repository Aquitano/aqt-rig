/** The operating system a profile is for. */
export type OS = ProfilePlan["os"];

/** A Linux whose packages and services aqt-rig can set up as root. */
export type Distro = "ubuntu" | "debian";

/** What a profile can be for. A profile for a distribution is a Linux profile that also takes system modules. */
export type Platform = OS | Distro;
type OSOf<P extends Platform> = P extends Distro ? "linux" : P;

type PathIn<Folder extends string> = `${Folder}/${string}`;

/** The paths of files and folders in this checkout. */
export type RepoPath = Repository["limited"] extends true ? string
  : Repository["paths"][number] | PathIn<Repository["folders"][number]>;

/** A path in the home folder, such as ~/.gitconfig. */
export type HomePath = PathIn<"~">;

declare const holds: unique symbol;
declare const sensitivity: unique symbol;

/** A value aqt-rig fills in on the machine when it applies. The build never sees it. */
export interface Ref<T, S extends "public" | "secret"> {
  readonly [holds]: T;
  readonly [sensitivity]: S;
}

/** A value of this machine that may be shown: one .env.schema declares public, or a fact such as m.home. */
export interface Var<T> extends Ref<T, "public"> {
  /** Holds on a machine whose value is `value`. m.when decides it at apply. */
  is(value: T): Condition;
}

/** A value .env.schema lets a machine leave unset. A call that reads it waits where it is unset, and apply asks for it at a terminal; or() gives a fallback instead. */
export interface OptionalVar<T> extends Var<T> {
  or(fallback: Val<T>): Var<T>;
}

/** A value .env.schema declares sensitive. It goes into the content of a file and nowhere else: not a step's env, not a comparison. */
export type Secret<T = string> = Ref<T, "secret">;

/** A literal, or a public value of the machine. */
export type Val<T> = T | Var<T>;

// Varlock emits Record<string, never> when every value is sensitive.
type PublicNames<T> = string extends keyof T ? never : keyof T;

/** The values of a schema by name, as Varlock types them: a public one is a Var, or an OptionalVar when a machine may leave it unset, and any other a Secret. */
type EnvOf<Schema, Public> = {
  readonly [K in keyof Schema]-?: K extends PublicNames<Public>
    ? undefined extends Schema[K]
      ? OptionalVar<NonNullable<Schema[K]>>
      : Var<Schema[K]>
    : Secret<NonNullable<Schema[K]>>;
};

declare const conditionBrand: unique symbol;

/** Something only the machine can decide, such as env.GIT_SIGNING_FORMAT.is("ssh"). */
export interface Condition {
  readonly [conditionBrand]: true;
}

type Shell = "sh" | "pwsh";

declare const checkBrand: unique symbol;
declare const shellBrand: unique symbol;

/** What a step asks before it runs. The step runs when the check fails. */
export interface Check<Sh extends Shell = Shell> {
  readonly [checkBrand]: true;
  readonly [shellBrand]: Sh;
}

/** A command. As a check it passes when it exits 0. */
export interface Command<Sh extends Shell = Shell> extends Check<Sh> {
  readonly command: true;
}

/** A command whose text rig.ts holds, `shell` or `pwsh`, so aqt-rig can keep it on the machine. */
export interface Inline<Sh extends Shell = Shell> extends Command<Sh> {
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
  /** Keep the last successful install's undo and environment until another install succeeds. Only a successful undo confirms removal. */
  readonly strictUndo?: boolean;
}

/** A command-line tool, and its package for each manager that may install it. */
export interface Tool {
  /** The command that is on the tool path once the tool is installed. The name of the call when left out. */
  readonly command?: string;
  /** The first of these managers that a machine has installs the tool. mise and brew serve Linux and macOS, mise and winget Windows. mise takes a version, as in "lazygit@0.44.1". */
  readonly install: { readonly [name in Manager]?: string };
}

type Manager = "mise" | "brew" | "winget";

type ShellOf<O extends OS> = O extends "windows" ? Shell : "sh";

declare const setting: unique symbol;

/** A value of m.json or m.toml that local(), enforce() or sync() wrapped: each leaf below it follows that mode, unless a nearer one says otherwise. */
export interface Setting<T> {
  readonly [setting]: T;
}

type Scalar = Val<string> | Val<number> | Val<boolean> | Secret<string | number | boolean>;

/** What a file aqt-rig writes may hold: literals, and values of the machine. A key whose value is undefined is left out, as JSON.stringify leaves it out. local() and enforce() may wrap any value but an item of a list. */
export type DocValue = Scalar | null | readonly ListItem[] | { readonly [key: string]: DocValue | undefined } | Setting<DocValue>;

/** What a list in a file may hold: a list is one leaf, so nothing in it takes local() or enforce(). */
type ListItem = Scalar | null | readonly ListItem[] | { readonly [key: string]: ListItem | undefined };

/** T, with a value of the machine allowed wherever T has a string, a number or a boolean, and local() or enforce() around any value but an item of a list. */
export type Doc<T> = Wrappable<T> | Setting<Wrappable<Exclude<T, undefined>>>;

type Wrappable<T> = T extends string | number | boolean
  ? Val<T> | Secret<T>
  : T extends null | undefined
    ? T
    : T extends readonly unknown[]
      ? DocArray<T>
      : T extends object ? { readonly [K in keyof T]: Doc<T[K]> } : never;

/** T as an item of a list holds it: as Doc, without local() and enforce(). */
type Plain<T> = T extends string | number | boolean
  ? Val<T> | Secret<T>
  : T extends null | undefined
    ? T
    : T extends readonly unknown[]
      ? DocArray<T>
      : T extends object ? { readonly [K in keyof T]: Plain<T[K]> } : never;

type DocArray<T extends readonly unknown[], Parents = T> = {
  readonly [K in keyof T]: DocItem<T[K], Parents>;
};

type DocItem<T, Parents> = T extends readonly (infer E)[]
  ? E[] extends T ? readonly Plain<E>[]
    : T extends Parents ? RecursiveTuple<T> : DocArray<T, Parents | T>
  : Plain<T>;

// TypeScript expands mapped tuples eagerly. Defer the named indices only when a tuple recurs,
// so ordinary rest elements keep their positions. The optional index gives array literals tuple context.
type RecursiveTuple<T extends readonly unknown[]> = readonly Plain<T[number]>[]
  & { readonly 0?: Plain<T[number]> }
  & { readonly [K in keyof T]: TupleSlot<T[K]> }
  & { readonly [K in keyof T as K extends `${number}` ? K : never]: Plain<T[K]> };

type TupleSlot<T> = T extends readonly (infer E)[] ? readonly Plain<E>[] : Plain<T>;

/**
 * The type of a JSON file by its path. A repo adds its own:
 * declare module "aqt-rig" { interface JsonFiles { "~/.config/app/settings.json": AppSettings } }
 */
export interface JsonFiles {}

/** The type of a TOML file by its path, as JsonFiles. */
export interface TomlFiles {}

/** What a TOML file may hold: what JSON may, but null. A list, a list of tables included, is one value. */
export type TomlValue = Scalar | readonly TomlItem[] | { readonly [key: string]: TomlValue | undefined } | Setting<TomlValue>;

type TomlItem = Scalar | readonly TomlItem[] | { readonly [key: string]: TomlItem | undefined };

/** An INI file in the shape of .npmrc: keys at the top, and [section]s of keys. */
export type IniDoc = { readonly [key: string]: Scalar | undefined | { readonly [key: string]: Scalar | undefined } };

/** A git config variable: a value, or a list for a variable set once per item. An empty list writes no variable. */
export type GitVariable = Scalar | readonly Scalar[];

/** A git config file: [section]s that hold variables, and [section "subsection"]s that hold variables. */
export type GitConfigDoc = {
  readonly [section: string]: { readonly [name: string]: GitVariable | undefined | { readonly [name: string]: GitVariable | undefined } } | undefined;
};

type FileDoc<P, Own, Rest> = P extends keyof Own ? Doc<Own[P]> : Rest | Setting<Rest>;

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
  /** Links each skill in `from`, a folder of the repo, into `dir`, one link per skill, and leaves every other entry of `dir` alone. */
  skills<F extends SkillSource>(dir: HomePath, from: F, options?: SkillsOptions<F>): void;
  /** Sets these keys in a JSON file. aqt-rig owns the keys a profile sets and puts each back after an app changes it, but a list and what local() wraps; the app keeps every other key. */
  json<P extends HomePath>(target: P, doc: FileDoc<P, JsonFiles, { readonly [key: string]: DocValue | undefined }>): void;
  /** Sets these keys in a TOML file, keeping its comments and layout, as m.json sets them in a JSON file. The app keeps every other key. */
  toml<P extends HomePath>(target: P, doc: FileDoc<P, TomlFiles, { readonly [key: string]: TomlValue | undefined }>): void;
  /** Writes a whole INI file such as ~/.npmrc from these keys. aqt-rig owns the file, as with m.text. */
  ini(target: HomePath, doc: IniDoc): void;
  /** Writes a whole git config file, such as ~/.gitconfig, from these variables. aqt-rig owns the file, as with m.text. Keep hand-written settings in a file linked elsewhere and include it with include: { path }. */
  gitconfig(target: HomePath, doc: GitConfigDoc): void;
  /** Writes a whole file. For a format aqt-rig cannot write key by key. */
  text(target: HomePath, content: Val<string> | Secret<string>): void;
  /** Runs a command when its check fails. A name is used once in a profile. */
  step(name: string, step: Step<O>): void;
  /** Installs a tool with a package manager the machine has, unless its command is there. It is a step of that name without an undo, so the tool stays when the call goes. */
  tool(name: string, tool: Tool): void;
  /** Makes the calls of `body` hold only on a machine where `condition` does. Decided at apply. */
  when(condition: Condition, body: () => void): void;
  /** Declare a module for each possible value of a public string, such as m.arch. Only the matching case applies. */
  match<T extends string>(value: Var<T>, cases: Readonly<Record<NoInfer<T>, (m: this) => void>>): void;
}

export interface Linux extends Common<"linux"> {
  /** Whether this Linux runs inside Windows, as WSL. */
  readonly wsl: Var<boolean>;
}
export interface Mac extends Common<"mac"> {}
export interface Windows extends Common<"windows"> {}

/** The machine a module sets up. Take Mac, Windows or Linux instead to use what only that OS has. */
export type Machine = Linux | Mac | Windows;
interface MachineOf {
  linux: Linux;
  mac: Mac;
  windows: Windows;
}

/** A function shared by profiles. Use Module<"linux"> for one that needs m.wsl. */
export type Module<O extends OS = OS> = (m: MachineOf[O]) => void;

declare const supports: unique symbol;
/** A part of the system that root sets up, on each of the platforms P. auto() and hold() make one. */
export interface SystemModule<P extends Platform = Distro> {
  readonly [supports]: (platform: P) => void;
}

/** What profile() and host() take: a module of the home folder, a module of the system, or a list of both, so that one function can give all that belongs together. */
export type Part<P extends Platform = Distro> = Module<OSOf<P>> | SystemModule<P> | readonly Part<P>[];

type PlanDetails = {
  link: Required<Pick<PlanFields, "target" | "source">> & Pick<PlanFields, "sync">;
  file: Required<Pick<PlanFields, "target" | "format">>;
  step: Required<Pick<PlanFields, "name">>;
  clean: Pick<PlanFields, "folders">;
  skills: Required<Pick<PlanFields, "target">>;
};

type Declaration = {
  [K in PlanFields["kind"]]: { readonly kind: K } & PlanDetails[K];
}[PlanFields["kind"]];

/** One declaration in a profile plan. Narrow by kind to read the fields for that call. */
export type PlannedCall = Declaration & Pick<PlanFields, "id" | "at" | "via" | "call" | "env" | "when">;

declare const profileBrand: unique symbol;

/** A profile made by profile(). */
export interface Profile<P extends Platform = Platform> {
  readonly [profileBrand]: P;
}

type Directories = Repository["skills"];
type SkillDirectories = keyof Directories extends never ? { readonly [folder: string]: string }
  : { readonly [F in keyof Directories]: Directories[F][number] };

type SkillName<Path> = Path extends `${string}/${infer Name}` ? Name : Path;

/** Each source folder with its skill names and the paths of grouped skills. */
export type SkillFolders = {
  readonly [F in keyof SkillDirectories]: SkillDirectories[F] | SkillName<SkillDirectories[F]>;
};

/** A folder of the repo to take skills from: one that holds skills, folders with a SKILL.md directly in it or in a group there, or another, such as a new one. */
export type SkillSource = (keyof SkillFolders & string) | (string & {});

/** The names of the skills in the folder F and the folders of those in a group, and none for a folder that holds no skill yet. */
type SkillPaths<F extends SkillSource> = F extends keyof SkillFolders ? SkillFolders[F] : never;

/** The names of the skills in the folder F. */
export type SkillNames<F extends SkillSource> = F extends keyof SkillDirectories ? SkillName<SkillDirectories[F]> : never;

/** A skill of the folder F, by name or by folder, or a glob pattern of either. */
export type SkillPattern<F extends SkillSource = SkillSource> = SkillPaths<F> | `${string}*${string}` | `${string}?${string}` | `${string}[${string}`;

/** Which of the skills in the folder F a skills folder gets, and the command a skill needs. */
export interface SkillsOptions<F extends SkillSource = SkillSource> {
  /** The skills it gets, by name or by folder, as group/* for a whole group; every skill when left out or empty. */
  readonly only?: readonly SkillPattern<F>[];
  /** The skills it leaves out, by name or by folder, as group/* for a whole group, also when only names them. */
  readonly exclude?: readonly SkillPattern<F>[];
  /** A skill, and the command that must be on the tool path before the folder gets it; none for a folder that holds no skill yet. */
  readonly requires?: [SkillNames<F>] extends [never] ? { readonly [skill: string]: never } : { readonly [skill in SkillNames<F>]?: string };
}

declare const rigBrand: unique symbol;

/** What rig.ts exports by default. */
export interface Rig<Name extends string = string> {
  readonly [rigBrand]: Name;
}

type DeclaredRig<P> = Rig<`${keyof P & (string | number)}`>;

// ---- What runs. Everything above is types, which the build removes. ----

type Encoded = string | number | boolean | null | readonly Encoded[] | EncodedObject;
type EncodedObject = { [key: string]: Encoded };
type EncodedRef = { env: string; or?: Encoded } | { fact: string } | { fmt: readonly Encoded[] };

const REF = Symbol("aqt-rig.ref");
const SETTING = Symbol("aqt-rig.setting");
const CONDITION = Symbol("aqt-rig.condition");
const CHECK = Symbol("aqt-rig.check");
const PROFILE = Symbol("aqt-rig.profile");
const RIG = Symbol.for("aqt-rig.rig");

// A value that lands in a plain string, as in `${env.EDITOR_PATH} --wait`, leaves a mark there,
// which encode() turns back into the value. The marks are private-use characters.
const OPEN = "";
const CLOSE = "";
const marked: EncodedRef[] = [];

function fail(message: string): never {
  throw new Error(`aqt-rig: ${message}`);
}

type Mode = "local" | "enforce" | "sync";
type Wrapped = { mode: Mode; value: unknown; choices?: readonly string[] };

// wrappers are the objects local() and enforce() returned, so a copy of one, made by a spread,
// fails instead of keeping only the wrapped value.
const wrappers = new WeakSet<object>();

function settingOf(value: unknown, where: string): Wrapped | undefined {
  if (typeof value !== "object" || value === null) return undefined;
  const setting = (value as { [SETTING]?: Wrapped })[SETTING];
  if (setting && !wrappers.has(value)) fail(`${where} spreads ${setting.mode}() into an object, which would keep only the wrapped value; wrap the whole object instead`);
  return setting;
}

function refOf(value: unknown): EncodedRef | undefined {
  return typeof value === "object" && value !== null ? (value as { [REF]?: EncodedRef })[REF] : undefined;
}

function isCondition(what: string, encoded: EncodedRef) {
  return (value: unknown) => {
    if (typeof value !== "string" && typeof value !== "number" && typeof value !== "boolean") {
      fail(`${what}.is() compares with a string, a number or a boolean`);
    }
    return Object.freeze({ [CONDITION]: { is: [{ $rig: encoded }, value] } });
  };
}

// makeRef is a value of the machine. Whether it is sensitive is Varlock's to say at apply, so the
// build treats every value alike.
function makeRef(what: string, encoded: EncodedRef, more: object = {}): object {
  return Object.freeze({
    [REF]: encoded,
    toString: () => {
      marked.push(encoded);
      return `${OPEN}${marked.length - 1}${CLOSE}`;
    },
    toJSON: () => fail(`${what} is known only on the machine, so JSON.stringify cannot read it`),
    is: isCondition(what, encoded),
    ...more,
  });
}

/** Every value .env.schema declares, by name. Varlock decides which are sensitive; a sensitive one goes only into a file's content. */
export const env = (() => {
  const made = new Map<string, object>();
  return new Proxy(Object.create(null), {
    get(_, name) {
      if (typeof name !== "string") return undefined;
      if (!made.has(name)) {
        const what = `env.${name}`;
        made.set(name, makeRef(what, { env: name }, {
          or: (fallback: unknown) => makeRef(`${what}.or(...)`, { env: name, or: encode(fallback, `the fallback of ${what}`) }),
        }));
      }
      return made.get(name);
    },
    set: () => fail("env is read only: .env.schema declares the values, and .env.local sets them"),
  });
})() as Env;

/**
 * Text with values of the machine in it. With a sensitive value in it the whole text is sensitive.
 * fmt`Bearer ${env.TOKEN}`
 */
export function fmt(strings: TemplateStringsArray, ...values: Val<string | number>[]): Var<string>;
export function fmt(strings: TemplateStringsArray, ...values: (Val<string | number> | Secret<string | number>)[]): Secret<string>;
export function fmt(strings: TemplateStringsArray, ...values: unknown[]): unknown {
  const where = "fmt`...`";
  const parts: Encoded[] = [];
  const append = (part: Encoded) => {
    if (part === "") return;
    const last = parts.at(-1);
    if (typeof last === "string" && typeof part === "string") {
      parts[parts.length - 1] = last + part;
    } else {
      parts.push(part);
    }
  };
  strings.forEach((text, i) => {
    for (const part of splitMarks(text, where)) append(part);
    if (i < values.length) {
      const value = values[i];
      if (typeof value !== "string" && typeof value !== "number" && !refOf(value)) {
        fail(`${where} takes a string, a number or a value of the machine between its texts`);
      }
      append(encode(value, where));
    }
  });
  return makeRef(where, { fmt: parts });
}

type PublicJson = Val<string | number | boolean> | null | readonly PublicJson[] | { readonly [name: string]: PublicJson | undefined };

/** Render a whole JSON object after resolving public machine values, including their JSON escaping. */
export function jsonText(value: { readonly [name: string]: PublicJson | undefined }): Var<string> {
  if (!value || typeof value !== "object" || Array.isArray(value) || refOf(value)) fail("jsonText() takes an object");
  return makeRef("jsonText()", { fmt: [encode(value, "jsonText()")] }) as Var<string>;
}

/** Keeps an app's change to each leaf of value on this machine and reports it, and writes a change of the profile only while the leaf still holds what aqt-rig wrote. Only m.json and m.toml take it, and not inside a list. */
export function local<const T>(value: T): Setting<T> {
  return wrap("local", value);
}

/** @deprecated The earlier name of local(), which a repo written for 0.9 still calls. */
export const track = local;

/** Writes the declared value of each leaf of value back once an app changes it. A leaf without a mode is enforced, but for a list, so it matters inside local() and around a list. Only m.json and m.toml take it, and not inside a list. */
export function enforce<const T>(value: T): Setting<T> {
  return wrap("enforce", value);
}

/**
 * Shares an app's change to this key with every machine: sync commits it to the repo and pushes it, and the other machines take it in. value is where every machine starts: a boolean, or a string that choices lists. Only m.json and m.toml take it, and not inside a list.
 * sync("dark", ["dark", "light"])
 */
export function sync(value: boolean): Setting<boolean>;
export function sync<const C extends readonly [string, ...string[]]>(value: C[number], choices: C): Setting<C[number]>;
export function sync(value: unknown, choices?: unknown): unknown {
  if (refOf(value)) fail("sync() takes a literal, not a value of the machine: every machine shares one value, which the repo holds");
  if (typeof value === "boolean") {
    if (choices !== undefined) fail("sync() takes choices only for a string");
    return wrap("sync", value);
  }
  if (typeof value !== "string") {
    const what = Array.isArray(value) ? "a list" : value === null ? "null" : typeof value === "object" ? "an object" : `a ${typeof value}`;
    fail(`sync() takes a boolean, or a string and the strings it may be, not ${what}`);
  }
  if (!Array.isArray(choices) || choices.length === 0 || !choices.every((choice) => typeof choice === "string")) {
    fail(`sync(${JSON.stringify(value)}) takes the list of strings it may be, as in sync("dark", ["dark", "light"])`);
  }
  for (const text of [value, ...choices]) {
    if (splitMarks(text, "sync()").some((part) => typeof part !== "string")) fail("sync() takes a literal, not a value of the machine: every machine shares one value, which the repo holds");
  }
  if (!choices.includes(value)) fail(`sync(${JSON.stringify(value)}) is not one of its choices ${JSON.stringify(choices)}`);
  return wrap("sync", value, [...choices]);
}

function wrap<T>(mode: Mode, value: T, choices?: readonly string[]): Setting<T> {
  const wrapper = Object.freeze({ [SETTING]: { mode, value, choices } });
  wrappers.add(wrapper);
  return wrapper as unknown as Setting<T>;
}

function check(encoded: EncodedObject): object {
  return Object.freeze({ [CHECK]: encoded });
}

function command<K extends "shell" | "pwsh">(kind: K) {
  // The text as written, but for \${ and \`, whose backslash only TypeScript needs.
  const written = (raw: string | undefined) => (raw ?? "").replace(/\\(`|\$\{)/g, "$1");
  return (strings: TemplateStringsArray, ...values: (string | number)[]) => {
    const where = `${kind}\`...\``;
    let text = written(strings.raw[0]);
    for (const [i, value] of values.entries()) {
      if (refOf(value)) fail(`${where} cannot hold a value of the machine, which only apply knows: name it in the step's env, as env: { NAME: env.NAME }, and read "$NAME"`);
      if (typeof value !== "string" && (typeof value !== "number" || !Number.isFinite(value))) fail(`${where} takes a string or a number between its texts`);
      text += String(value) + written(strings.raw[i + 1]);
    }
    if (text.includes(OPEN) || text.includes(CLOSE)) fail(`${where} holds a value of the machine in a string, which only apply knows: name it in the step's env, and read "$NAME"`);
    return check({ [kind]: text }) as Inline<K extends "shell" ? "sh" : "pwsh">;
  };
}

/** A command for bash. On Windows it runs in Git Bash. A string or a number of rig.ts becomes its text; a value of the machine goes in the step's env. */
export const shell = command("shell");
/** A command for PowerShell. A Windows profile's steps take it. */
export const pwsh = command("pwsh");

/** A script of the repo, run with bash from the repo root. */
export function script(path: RepoPath): Command<"sh"> {
  return check({ script: text(path, "script()") }) as Command<"sh">;
}

/** An installer from the web, downloaded over HTTPS and run with bash. */
export function installer(url: `https://${string}`): Command<"sh"> {
  if (!text(url, "installer()").startsWith("https://")) fail(`installer() takes an https:// URL, not ${url}`);
  return check({ installer: url }) as Command<"sh">;
}

/** As a check, verify the local file. As a run, install one file over HTTPS after checking its SHA-256. */
export function download(file: {
  readonly url: `https://${string}`;
  readonly sha256: string;
  readonly target: HomePath;
  readonly executable?: boolean;
}): Command<"sh"> {
  const { url, sha256, target, executable = false } = file;
  return check({ download: {
    url: text(url, "download().url"),
    sha256: text(sha256, "download().sha256").toLowerCase(),
    target: homePath(target, "download().target"),
    executable,
  } }) as Command<"sh">;
}

const predicates = ["isLink", "exists", "onPath", "unchanged"] as const;

function predicate<Arg extends string>(kind: typeof predicates[number]) {
  return (value: Arg) => check({ [kind]: text(value, `${kind}()`) }) as Check<"sh">;
}

/** Passes when `path` is a link. */
export const isLink = predicate<HomePath>("isLink");

/** Passes when `path` exists. */
export const exists = predicate<HomePath>("exists");

/** Passes when `command` is on the tool path. */
export const onPath = predicate<string>("onPath");

/** Passes while this file or folder of the repo is as it was when the step last succeeded. */
export const unchanged = predicate<RepoPath>("unchanged");

function text(value: unknown, where: string): string {
  if (typeof value !== "string" || value === "") fail(`${where} takes a text that is not empty`);
  return knownText(value, where);
}

function knownText(value: string, where: string): string {
  if (value.includes(OPEN) || value.includes(CLOSE)) fail(`${where} takes a text the build knows, not a value of the machine`);
  return value;
}

const MARK = new RegExp(`${OPEN}(\\d+)${CLOSE}`);

function splitMarks(value: string, where: string): Encoded[] {
  const parts = value.split(MARK).map((part, i) => {
    if (i % 2 === 0 && !part.includes(OPEN) && !part.includes(CLOSE)) return part;
    const data = i % 2 ? marked[Number(part)] : undefined;
    if (!data) fail(`${where} holds a value of the machine that was changed as text; only \`\${...}\` and fmt can place one`);
    return { $rig: data };
  }).filter((part) => part !== "");
  return parts.length > 0 ? parts : [""];
}

// encode turns what rig.ts passed into what the plan holds: JSON, with {"$rig": ...} for a value
// of the machine and for a mode with the value it wraps. Modes says where local() and enforce()
// may stand: in the data of m.json and m.toml, but not in a list there.
function encode(value: unknown, where: string, modes: "taken" | "in-list" | "refused" = "refused"): Encoded {
  const wrapped = settingOf(value, where);
  if (wrapped) {
    if (modes === "refused") fail(`${where} holds ${wrapped.mode}(), which only m.json and m.toml take`);
    if (modes === "in-list") fail(`${where} holds ${wrapped.mode}() inside a list, which is one value; wrap the whole list instead`);
    if (wrapped.mode === "sync") return { $rig: { mode: "sync", value: wrapped.value as boolean | string, choices: wrapped.choices ?? [] } };
    return { $rig: { mode: wrapped.mode, value: encode(wrapped.value, where, modes) } };
  }
  const ref = refOf(value);
  if (ref) return { $rig: ref };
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
    case "undefined":
      return fail(`${where} is undefined, which no file can hold`);
    case "object": {
      if (value === null) return null;
      if (Array.isArray(value)) return value.map((item, i) => encode(item, `${where}[${i}]`, modes === "taken" ? "in-list" : modes));
      const proto = Object.getPrototypeOf(value);
      if (proto !== Object.prototype && proto !== null) fail(`${where} holds an object that is not plain data`);
      const out: EncodedObject = Object.create(null);
      for (const [key, item] of Object.entries(value)) {
        if (key === "$rig") fail(`${where} has a key named $rig, which aqt-rig keeps for itself`);
        if (key.includes(OPEN) || key.includes(CLOSE)) fail(`${where} has a key that holds a value of the machine, which only apply knows; a key is text the build knows`);
        if (item === undefined) continue;
        out[key] = encode(item, `${where}.${key}`, modes);
      }
      return out;
    }
  }
  return fail(`${where} holds a ${typeof value}, which no file can hold`);
}

interface Recorder {
  readonly os: OS;
  readonly calls: EncodedObject[];
  readonly skills: EncodedObject[];
  readonly conditions: Encoded[];
  open: boolean;
}

// sites() names where rig.ts stands, innermost call first, as file:line:column in the repo, without
// the frames of this file. The engine sets it before rig.ts runs, so profile() can record its own.
// The helper takes it off globalThis, so rig.ts has only the globals of the language.
const engine = globalThis as { [key: symbol]: unknown };
const sites: () => string[] = (engine[Symbol.for("aqt-rig.sites")] as (() => string[]) | undefined) ?? (() => []);
delete engine[Symbol.for("aqt-rig.sites")];

// late is the first call made after its profile was read. A promise would swallow the error such a
// call throws, so the plan reports it once the promises have run.
let late: string | undefined;

function record(recorder: Recorder, id: string, call: EncodedObject & Declaration) {
  const [at = "", ...via] = sites();
  const entry: EncodedObject = { id, at, via, ...call };
  if (recorder.conditions.length > 0) entry.when = [...recorder.conditions];
  recorder.calls.push(entry);
}

function homePath(value: unknown, where: string, allowHome = false): string {
  const path = text(value, where);
  if (!(allowHome && path === "~") && (!path.startsWith("~/") || path === "~/")) fail(`${where} takes a path under ~/, not ${path}`);
  return path;
}

function checkOf(value: unknown, where: string, os: OS): EncodedObject {
  const encoded = typeof value === "object" && value !== null ? (value as { [CHECK]?: EncodedObject })[CHECK] : undefined;
  if (!encoded) fail(`${where} takes isLink(), exists(), onPath(), unchanged(), shell\`...\`, script() and their like, not a bare ${typeof value}`);
  if ("pwsh" in encoded && os !== "windows") fail(`${where} is PowerShell, which only a Windows profile's steps run`);
  return encoded;
}

function envOf(env: unknown, where: string): EncodedObject {
  if (typeof env !== "object" || env === null || Array.isArray(env)) fail(`${where}: env is an object of names and values`);
  const out: EncodedObject = Object.create(null);
  for (const [name, value] of Object.entries(env)) {
    if (value === undefined) continue;
    if (typeof value === "object" && !refOf(value)) fail(`${where}: env.${name} is a string, a number, a boolean or a value of the machine`);
    out[name] = encode(value, `${where}: env.${name}`);
  }
  return out;
}

// How each manager installs the package that follows without a question.
const managers: { readonly [name in Manager]: { readonly on: readonly OS[]; readonly run: string } } = {
  mise: { on: ["linux", "mac", "windows"], run: "mise use --global --yes" },
  brew: { on: ["linux", "mac"], run: "brew install" },
  winget: { on: ["windows"], run: "winget install --exact --source winget --accept-source-agreements --accept-package-agreements --id" },
};

/** The command that installs a tool with the first of its managers that is there. It fails when the tool's command is missing afterwards, or the step would install the tool again on every run. */
function installWith(install: unknown, command: string, os: OS, where: string): object {
  if (typeof install !== "object" || install === null || Array.isArray(install)) fail(`${where}: install is an object of package managers and packages, as in { mise: "lazygit@0.44.1", brew: "lazygit" }`);
  const windows = os === "windows";
  const quote = (item: string) => windows
    ? `'${item.replace(/['‘’‚‛]/g, "$&$&")}'`
    : `'${item.replaceAll("'", "'\\''")}'`;
  const names: string[] = [];
  const cases: string[] = [];
  for (const [name, value] of Object.entries(install)) {
    if (!Object.hasOwn(managers, name)) fail(`${where}: install takes ${Object.keys(managers).join(", ")}, not ${name}; use m.step for another one`);
    if (value === undefined) continue;
    const item = text(value, `${where}: install.${name}`);
    if (item.startsWith("-")) fail(`${where}: install.${name} is a package, not an option`);
    const { on, run } = managers[name as Manager];
    if (!on.includes(os)) continue;
    names.push(name);
    cases.push(windows
      ? `if (Get-Command ${name} -CommandType Application -ErrorAction Ignore) { ${run} ${quote(item)} }`
      : `if command -v ${name} >/dev/null 2>&1; then ${run} ${quote(item)}`);
  }
  if (names.length === 0) fail(`${where}: install names no package manager for a ${os} profile, which has ${Object.entries(managers).filter(([, { on }]) => on.includes(os)).map(([name]) => name).join(" and ")}`);
  const none = quote(`this machine has none of the package managers it names: ${names.join(", ")}`);
  const missing = quote(`the package is installed, but the command ${command} is not on the path; name the command it has as command in m.tool`);
  // A manager can make the folder of its commands, or name it to Windows, only now.
  return windows
    ? check({ pwsh: [
      ...cases.map((line, i) => i === 0 ? line : `else${line}`),
      `else { [Console]::Error.WriteLine(${none}); exit 1 }`,
      "if ($LASTEXITCODE) { exit $LASTEXITCODE }",
      `$env:Path = @($env:Path; 'Machine', 'User' | ForEach-Object { [Environment]::GetEnvironmentVariable('Path', $_) }; "$env:LOCALAPPDATA\\mise\\shims"; "$env:LOCALAPPDATA\\Microsoft\\WinGet\\Links") -join ';'`,
      `if (!(Get-Command ${quote(command)} -CommandType Application -ErrorAction Ignore)) { [Console]::Error.WriteLine(${missing}); exit 1 }`,
    ].join("\n") })
    : check({ shell: [
      ...cases.map((line, i) => i === 0 ? line : `el${line}`),
      `else echo ${none} >&2; exit 1`,
      "fi || exit",
      "hash -r",
      `PATH="$PATH:$HOME/.local/share/mise/shims"`,
      `command -v ${quote(command)} >/dev/null 2>&1 || { echo ${missing} >&2; exit 1; }`,
    ].join("\n") });
}

function machine(recorder: Recorder): Machine {
  const { os } = recorder;
  const fact = <T>(name: string) => makeRef(`m.${name}`, { fact: name }) as Var<T>;
  const file = (format: PlanDetails["file"]["format"]) => (target: unknown, doc: unknown) => {
    const where = `m.${format}()`;
    const path = homePath(target, where);
    record(recorder, `file:${path}`, { kind: "file", format, target: path, doc: encode(doc, path, format === "json" || format === "toml" ? "taken" : "refused") });
  };
  const m = {
    ...(os === "linux" ? { os, wsl: fact("wsl") } : { os }),
    home: fact("home"),
    user: fact("user"),
    hostname: fact("hostname"),
    arch: fact("arch"),
    link(target: unknown, source: unknown, options?: unknown) {
      const path = homePath(target, "m.link()");
      const from = text(source, "m.link()");
      const sync = options === undefined ? undefined : syncOf(options);
      record(recorder, `link:${path}`, { kind: "link", target: path, source: from, ...(sync !== undefined && { sync }) });
    },
    skills(dir: unknown, from: unknown, options?: unknown) {
      const path = homePath(dir, "m.skills()");
      if (typeof from !== "string") {
        fail(`m.skills() takes the folder of the repo that holds the skills second, as in m.skills("${path}", "common/agents/skills", { exclude }), since rig.yaml no longer names it; when the call is in a copy of agents(), add skills: { from: "common/agents/skills" } to each agents() call, then run aqt-rig module update agents`);
      }
      const source = text(from, "m.skills()");
      if (recorder.conditions.length > 0) {
        fail("m.skills() cannot be inside m.when(), since which skills a folder gets is decided when rig.ts runs; agents() calls it for each agent with a skills folder, so call agents() outside m.when, or set skills: false on each agent there");
      }
      const [at = ""] = sites();
      const declared = { dir: path, from: source, ...(options !== undefined && { options: encode(options, "m.skills()") }) };
      // agents() repeats the call for agents that share a folder. Dropping it only after the m.when check keeps that check on every call.
      if (recorder.skills.some(({ at: _, ...earlier }) => JSON.stringify(earlier) === JSON.stringify(declared))) return;
      recorder.skills.push({ at, ...declared });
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
    step(name: unknown, step: { env?: unknown; check?: unknown; run?: unknown; undo?: unknown; strictUndo?: unknown }) {
      const where = `m.step(${JSON.stringify(name)})`;
      for (const key of typeof step === "object" && step !== null ? Object.keys(step) : []) {
        if (!["env", "check", "run", "undo", "strictUndo"].includes(key)) fail(`${where} takes env, check, run, undo and strictUndo, not ${key}`);
      }
      const run = checkOf(step?.run, `${where}: run`, os);
      if (predicates.some((kind) => kind in run)) fail(`${where}: run takes a command, not a check`);
      const undo = step.undo === undefined ? undefined : checkOf(step.undo, `${where}: undo`, os);
      if (step.strictUndo !== undefined && (typeof step.strictUndo !== "boolean" || !undo)) fail(`${where}: strictUndo needs a boolean and an undo command`);
      if (undo && !("shell" in undo) && !("pwsh" in undo)) fail(`${where}: undo takes shell\`...\` or pwsh\`...\`, whose text aqt-rig keeps on the machine, not ${Object.keys(undo)[0]}()`);
      const key = text(name, "m.step()");
      record(recorder, `step:${key}`, {
        kind: "step",
        name: key,
        ...(step.env !== undefined && { env: envOf(step.env, where) }),
        check: checkOf(step.check, `${where}: check`, os),
        run,
        ...(undo && { undo }),
        ...(step.strictUndo && { strictUndo: true }),
      });
    },
    tool(name: unknown, tool: { command?: unknown; install?: unknown }) {
      const where = `m.tool(${JSON.stringify(name)})`;
      const key = text(name, "m.tool()");
      if (typeof tool !== "object" || tool === null) fail(`${where} takes an object with install, as in { install: { mise: "lazygit@0.44.1", brew: "lazygit" } }`);
      for (const option of Object.keys(tool)) {
        if (option !== "command" && option !== "install") fail(`${where} takes command and install, not ${option}`);
      }
      const command = tool.command === undefined ? key : text(tool.command, `${where}: command`);
      m.step(key, { check: onPath(command), run: installWith(tool.install, command, os, where) });
    },
    when(condition: unknown, body: unknown) {
      const encoded = typeof condition === "object" && condition !== null ? (condition as { [CONDITION]?: Encoded })[CONDITION] : undefined;
      if (!encoded) fail("m.when() takes a condition such as env.NAME.is(value)");
      if (typeof body !== "function") fail("m.when() takes a function as its second argument");
      recorder.conditions.push(encoded);
      try {
        notAsync(body(), "m.when()");
      } finally {
        recorder.conditions.pop();
      }
    },
    match(value: unknown, cases: unknown) {
      const ref = refOf(value);
      if (!ref) fail("m.match() takes a public string reference such as m.arch");
      if (!cases || typeof cases !== "object" || Array.isArray(cases)) fail("m.match() takes an object of cases");
      const is = isCondition("m.match()", ref);
      const entries: [string, unknown][] = Object.entries(cases);
      for (const [key, body] of entries) {
        if (typeof body !== "function") fail(`m.match(): the case for ${key} must be a function`);
        m.when(is(knownText(key, "m.match()")), () => body(m));
      }
    },
  } satisfies Machine;
  // The build does not check types, and JavaScript drops an argument a function does not take.
  for (const [key, call] of Object.entries<unknown>(m)) {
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
  return Object.freeze(m);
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

const SYSTEM = Symbol.for("aqt-rig.system");
const HOST = Symbol.for("aqt-rig.host");

type Changes = "auto" | "hold";
interface MadeSystem { readonly name: string; readonly changes: Changes; readonly on: readonly Distro[]; readonly body: (s: System<Distro>) => void }
interface Parts { readonly home: readonly Module[]; readonly system: readonly MadeSystem[] }
interface MadeProfile extends Parts { readonly platform: Platform; readonly at: string }
interface MadeHost extends Parts { readonly base: Profile | Distro; readonly user: string; readonly at: string }

const distros: readonly string[] = ["ubuntu", "debian"] satisfies Distro[];
const isDistro = (platform: unknown): platform is Distro => distros.includes(platform as string);
const osOf = (platform: Platform): OS => isDistro(platform) ? "linux" : platform;
const madeSystem = (value: unknown) => (value as { [SYSTEM]?: MadeSystem } | null | undefined)?.[SYSTEM];

/** Sorts the parts of a profile or a host by who applies them, each in the order given. */
function partsOf(given: readonly unknown[], platform: Platform, where: string): Parts {
  const home: Module[] = [];
  const system: MadeSystem[] = [];
  for (const part of given.flat(Infinity)) {
    const made = madeSystem(part);
    if (typeof part === "function") {
      home.push(part as Module);
    } else if (!made) {
      fail(`${where} takes modules: functions such as (m) => { ... }, what auto() and hold() make, and lists of both`);
    } else if (!made.on.includes(platform as Distro)) {
      fail(`${where}: ${made.name} sets up the system of ${made.on.join(" or ")}, and this is for ${platform}`);
    } else if (!addsUp(made) && system.some(({ name }) => name === made.name)) {
      fail(`${where} has two system modules named ${made.name}`);
    } else {
      system.push(made);
    }
  }
  return { home, system };
}

/** Every apt() is the same module, and a machine gets the packages of all of them. */
const addsUp = ({ name }: MadeSystem) => name === "apt";

/** The modules of a profile with those of a host, which replace the ones of the same name where they are. */
function combined(profile: readonly MadeSystem[], host: readonly MadeSystem[]): MadeSystem[] {
  const all = [...profile];
  for (const made of host) {
    const at = addsUp(made) ? -1 : all.findIndex(({ name }) => name === made.name);
    all.splice(at < 0 ? all.length : at, at < 0 ? 0 : 1, made);
  }
  return all;
}

/** Sets up machines of this platform with these parts, in order. Pass a function such as (m) => base(m, options) to supply options. */
export function profile<P extends Platform>(platform: P, ...parts: [Part<NoInfer<P>>, ...Part<NoInfer<P>>[]]): Profile<P> {
  if (platform !== "linux" && platform !== "mac" && platform !== "windows" && !isDistro(platform)) fail(`profile(): ${String(platform)} is none of linux, ubuntu, debian, mac, windows`);
  if (!parts.length) fail("profile() takes a platform followed by one or more modules");
  const [at = ""] = sites();
  return Object.freeze({ [PROFILE]: { platform, at, ...partsOf(parts, platform, "profile()") } }) as unknown as Profile<P>;
}

declare const hostBrand: unique symbol;
/** One machine, made by host(). */
export interface Host {
  readonly [hostBrand]: true;
}

/** A system module, or a list of them. */
type SystemPart<P extends Distro> = SystemModule<P> | readonly SystemPart<P>[];
/** What host() takes on top of B: without a profile there is no home folder to add to. */
type PartOf<B> = B extends Distro ? SystemPart<B> : B extends Profile<infer P extends Distro> ? Part<P> : never;

/** One machine, whose system aqt-rig sets up as root: all of a profile, and more parts for this machine alone. A system module replaces the one of the same name in the profile, and apt() adds to it. Name a distribution in place of the profile for a machine whose home folder aqt-rig leaves alone. */
export function host<B extends Profile<Distro> | Distro>(base: B, options: {
  /** The account that `~/` and `user: true` of its system modules mean. */
  readonly user: string;
}, ...parts: PartOf<NoInfer<B>>[]): Host {
  const platform = isDistro(base) ? base : madeProfile(base)?.platform;
  if (!isDistro(platform)) fail(`host() takes a profile for ${distros.join(" or ")} first, or one of these names`);
  const user = options?.user;
  if (typeof user !== "string" || !/^[a-z_][a-z0-9_-]*$/.test(user) || user === "root") fail("host() takes the name of an account other than root second, as in host(server, { user: \"me\" }, ...)");
  const [at = ""] = sites();
  return Object.freeze({ [HOST]: { base, user, at, ...partsOf(parts, platform, "host()") } }) as unknown as Host;
}

const madeProfile = (value: unknown) => (value as { [PROFILE]?: MadeProfile } | null | undefined)?.[PROFILE];

/** The plan of a home folder. */
function homePlan({ platform, at }: MadeProfile, modules: readonly Module[], where: string): EncodedObject {
  const recorder: Recorder = { os: osOf(platform), calls: [], skills: [], conditions: [], open: true };
  try {
    const m = machine(recorder);
    for (const module of modules) notAsync((module as (m: Machine) => void)(m), where);
  } finally {
    recorder.open = false;
  }
  return { os: recorder.os, at, ...(isDistro(platform) && { distro: platform }), calls: recorder.calls, ...(recorder.skills.length > 0 && { skills: recorder.skills }) };
}

type ProfilesOf<O extends OS> = Profile<O | (O extends "linux" ? Distro : never)>;

/** Declares the profiles, the one each OS uses until aqt-rig init --profile picks another, and the machines whose system aqt-rig sets up, by hostname. */
export function rig<const P extends { readonly [name: string]: Profile }>(spec: {
  readonly profiles: P;
  readonly hosts?: { readonly [hostname: string]: Host };
  readonly default?: { readonly [S in OS]?: { [K in keyof P]: P[K] extends ProfilesOf<S> ? K : never }[keyof P] };
}): DeclaredRig<P> {
  for (const key of Object.keys(spec)) {
    if (key !== "profiles" && key !== "hosts" && key !== "default" && key !== "skills") fail(`rig() takes profiles, hosts and default, not ${key}`);
  }
  const [at = ""] = sites();
  // Taken now, so that no code that runs later can change them.
  const defaults = encode(spec.default ?? {}, "rig(): default");
  const oldSkillsBlock = (spec as { skills?: unknown }).skills !== undefined;
  // The engine calls this once rig.ts has run, and calls what it returns for the plan once the
  // promises the profiles queued have run.
  const describe = () => {
    const profiles: EncodedObject = Object.create(null);
    const names = new Map<MadeProfile, string[]>();
    for (const [name, declared] of Object.entries(spec.profiles ?? {})) {
      const made = madeProfile(declared);
      if (!made) fail(`profile ${name} is not a profile(platform, (m) => { ... })`);
      names.set(made, [...names.get(made) ?? [], name]);
      const system = made.system.map((module) => module.name);
      profiles[name] = { ...homePlan(made, made.home, `profile ${name}`), ...(system.length > 0 && { system: [...new Set(system)] }) };
    }
    const hosts: EncodedObject = Object.create(null);
    // On its own, since a system module may name a home folder by its whole path and nothing else may.
    const systems: EncodedObject = Object.create(null);
    for (const [name, declared] of Object.entries(spec.hosts ?? {})) [hosts[name], systems[name]] = hostPlan(name, declared, names);
    const result: EncodedObject = { at, profiles, hosts, systems, default: defaults };
    if (oldSkillsBlock) result.skills = true;
    return () => {
      if (late) fail(late);
      return result;
    };
  };
  return Object.freeze({ [RIG]: describe }) as unknown as DeclaredRig<P>;
}

function hostPlan(name: string, declared: unknown, names: ReadonlyMap<MadeProfile, readonly string[]>): [EncodedObject, EncodedObject[]] {
  const made = (declared as { [HOST]?: MadeHost } | null)?.[HOST];
  if (!made) fail(`host ${name} is not a host(profile, { user }, ...)`);
  if (!/^[a-z0-9][a-z0-9-]*$/.test(name)) fail(`host ${name} is no hostname: write it in lowercase and without the domain, as hostname -s prints it`);
  const { base, user, at, home, system: own } = made;
  const from = madeProfile(base);
  const distro = (from?.platform ?? base) as Distro;
  const [profile, second] = from && names.get(from) || [];
  if (from && profile === undefined) fail(`host ${name} builds on a profile that is not under profiles of rig()`);
  if (second !== undefined) fail(`host ${name} builds on a profile with two names, ${profile} and ${second}`);
  if (!from && home.length > 0) fail(`host ${name} has modules for the home folder, so it takes a profile in place of ${distro}`);
  const seen = new Map<string, { readonly module: string; readonly value: unknown }>();
  const modules = combined(from?.system ?? [], own).map(({ name: module, changes, body }) => {
    const where = `host ${name}, system module ${module}`;
    const calls: EncodedObject[] = [];
    notAsync(body(system(user, distro, calls)), where);
    for (const { kind, path, name: step, user: isOwn, packages } of calls) {
      if (kind !== "packages") {
        const what = kind === "file" ? `the file ${path}` : `the${isOwn ? " user" : ""} step ${step}`;
        const other = seen.get(what);
        if (other) fail(`${where} declares ${what}, as module ${other.module} does`);
        seen.set(what, { module, value: null });
        continue;
      }
      for (const [item, version] of Object.entries(packages as EncodedObject)) {
        const other = seen.get(`package ${item}`);
        if (version === null) continue;
        if (other && other.value !== version) fail(`${where} wants ${item} at ${version}, and module ${other.module} at ${other.value}`);
        seen.set(`package ${item}`, { module, value: version });
      }
    }
    return { name: module, changes, calls };
  });
  // The first module that installs a package installs the version another one wants.
  for (const { packages } of modules.flatMap(({ calls }) => calls)) {
    for (const item of Object.keys(packages ?? {})) (packages as EncodedObject)[item] = (seen.get(`package ${item}`)?.value ?? null) as Encoded;
  }
  return [{
    at, user, distro,
    ...(profile !== undefined && { profile }),
    ...(from && home.length > 0 && { home: homePlan(from, [...from.home, ...home], `host ${name}`) }),
  }, modules];
}

/** The content of a file: text, or a file of the repo in which {{name}} stands for the value `name`. */
export type Content =
  | { readonly text: string }
  | { readonly from: RepoPath; readonly values?: { readonly [name: string]: string | number } };

/** What a system module can do to a machine. A path under ~/ and `user: true` mean the user of the machine, and everything else is root's. */
export interface System<D extends Distro = Distro> {
  /** The distribution of the machine. A plain value: a module may branch on it. */
  readonly distro: D;
  readonly user: string;
  /** The home folder of that user, /home/<user>. */
  readonly home: string;
  /** Installs packages with apt, { name: version } at exactly that version. They stay when the line goes. */
  apt(...names: (string | { readonly [name: string]: string })[]): void;
  /** Writes a whole file. `check` tests the new file, whose path is %s, before it replaces the old one. `then` runs after each change, also when an earlier run stopped before it got there, and after the file went with its line. */
  file(path: `/${string}` | HomePath, file: Content & { readonly mode?: string; readonly check?: string; readonly then?: string }): void;
  /** Keeps a systemd unit enabled and running, and restarts it when its content changes. Without content it is a unit the machine already has. With start: false it only installs the unit, as for a service that a timer starts. */
  service(unit: string, service?: (Content | { readonly text?: undefined; readonly from?: undefined }) & { readonly user?: boolean; readonly start?: boolean }): void;
  /** Adds settings to a unit that something else installs. They hold once that unit starts again, or at once with restart: true. */
  dropIn(unit: string, name: string, dropIn: Content & { readonly user?: boolean; readonly restart?: boolean }): void;
  /** Writes kernel settings and loads them. */
  sysctl(name: string, settings: { readonly [name: string]: string | number }): void;
  /** Anything else: runs `run` while `check` fails. `undo` runs once the step is no longer declared. */
  step(name: string, step: { readonly check: Inline<"sh">; readonly run: Inline<"sh">; readonly undo?: Inline<"sh">; readonly user?: boolean }): void;
}

function changing(changes: Changes) {
  const again = (part: unknown): unknown => {
    if (Array.isArray(part)) return part.map(again);
    const made = madeSystem(part);
    return made ? Object.freeze({ [SYSTEM]: { ...made, changes } }) : part;
  };
  return (first: unknown, second?: unknown, third?: unknown): never => {
    const where = `${changes}()`;
    if (typeof first !== "string") {
      if (!Array.isArray(first) && !madeSystem(first)) fail(`${where} takes a name and a function, as in ${changes}("name", (s) => { ... }), or a system module`);
      return again(first) as never;
    }
    const [options, body] = third === undefined ? [{}, second] : [second as { on?: Distro | readonly Distro[] }, third];
    if (!/^[a-z0-9][a-z0-9-]*$/.test(first)) fail(`${where} takes a name of lowercase letters, digits and dashes, not ${JSON.stringify(first)}`);
    if (typeof body !== "function") fail(`${where} takes a function after the name ${first}`);
    const on = [options.on ?? distros].flat() as Distro[];
    if (on.length === 0 || !on.every(isDistro)) fail(`${where}: on takes ${distros.join(" and ")}, not ${on.join(", ")}`);
    return Object.freeze({ [SYSTEM]: { name: first, changes, on, body: body as MadeSystem["body"] } satisfies MadeSystem }) as never;
  };
}

interface Changing {
  /** A system module of this name, for Ubuntu and Debian. */
  (name: string, body: (s: System) => void): SystemModule;
  /** A system module for these distributions alone. */
  <const D extends Distro>(name: string, options: { readonly on: D | readonly D[] }, body: (s: System<D>) => void): SystemModule<D>;
  /** These system modules, whatever they chose themselves. */
  <M extends SystemModule<never> | readonly Part<never>[]>(modules: M): M;
}

/** The machine applies changes of this module by itself. */
export const auto: Changing = changing("auto");
/** Changes of this module wait until someone runs `sudo aqt-rig host apply <module>` on the machine. For what can lock you out or stops running programs. */
export const hold: Changing = changing("hold");

function system(user: string, distro: Distro, calls: EncodedObject[]): System {
  const home = `/home/${user}`;
  const options = (value: unknown, allowed: readonly string[], where: string) => {
    if (typeof value !== "object" || value === null) fail(`${where} takes an object`);
    for (const key of Object.keys(value)) if (!allowed.includes(key)) fail(`${where} takes ${allowed.join(", ")}, not ${key}`);
  };
  const content = (value: { text?: unknown; from?: unknown; values?: unknown }, where: string): EncodedObject => {
    if ((value.text === undefined) === (value.from === undefined)) fail(`${where} takes either text or from`);
    if (value.text !== undefined) {
      if (typeof value.text !== "string") fail(`${where}: text is a string`);
      return { text: knownText(value.text, where) };
    }
    return { from: text(value.from, `${where}: from`), values: encode(value.values ?? {}, `${where}: values`) };
  };
  const inline = (value: unknown, where: string): string => {
    const command = typeof value === "object" && value !== null ? (value as { [CHECK]?: EncodedObject })[CHECK]?.shell : undefined;
    if (typeof command !== "string") fail(`${where} takes shell\`...\``);
    return command;
  };
  const plain = (value: unknown, where: string): string => {
    const name = text(value, where);
    if (!/^[A-Za-z0-9][A-Za-z0-9@._:-]*$/.test(name)) fail(`${where} takes a plain name, not ${JSON.stringify(name)}`);
    return name;
  };
  const unitName = (value: unknown, where: string): string => {
    const name = plain(value, where);
    if (!/\.(service|timer|path|socket|slice|mount)$/.test(name)) fail(`${where} takes a whole unit name, such as ${name}.service`);
    return name;
  };
  const folder = (own: unknown) => own ? "~/.config/systemd/user" : "/etc/systemd/system";
  const control = (own: unknown) => own ? "systemctl --user" : "systemctl";
  // A unit that is not running takes the change when it starts.
  const restarted = (ctl: string, unit: string) => `${ctl} daemon-reload\nif ${ctl} is-active -q ${unit}; then ${ctl} restart ${unit}; fi`;
  const step = (name: string, own: unknown, check: string, run: string, undo?: string) =>
    calls.push({ kind: "step", name, user: !!own, check, run, ...(undo !== undefined && { undo }) });
  const file = (path: string, source: EncodedObject, more: { mode?: string; check?: string; then?: string }) =>
    calls.push({ kind: "file", path, mode: "644", ...source, ...encode(more, path) as EncodedObject });
  return Object.freeze<System>({
    distro,
    user,
    home,
    apt(...names) {
      const wanted: EncodedObject = Object.create(null);
      for (const item of names) {
        const pairs: [string, string | null][] = typeof item === "string" ? [[item, null]] : Object.entries(item);
        for (const [name, version] of pairs) {
          if (!/^[a-z0-9][a-z0-9+.-]+$/.test(name)) fail(`s.apt() takes names of packages, not ${JSON.stringify(name)}`);
          if (version !== null && !/^[0-9][A-Za-z0-9.+:~-]*$/.test(version)) fail(`s.apt(): ${version} is not a version of ${name}`);
          if (wanted[name] && version && wanted[name] !== version) fail(`s.apt() wants ${name} at ${wanted[name]} and at ${version}`);
          wanted[name] ??= version;
        }
      }
      if (Object.keys(wanted).length > 0) calls.push({ kind: "packages", packages: wanted });
    },
    file(path, value) {
      const where = `s.file(${JSON.stringify(path)})`;
      options(value, ["text", "from", "values", "mode", "check", "then"], where);
      if (!/^(~\/|\/)/.test(text(path, "s.file()")) || /\/(\.{0,2}\/|\.{0,2}$)/.test(path)) fail(`${where} takes a whole path from / or ~/`);
      const { mode, check, then } = value;
      if (mode !== undefined && !/^[0-7]{3}$/.test(mode)) fail(`${where}: mode is three digits, such as "755"`);
      if (check !== undefined && !text(check, `${where}: check`).includes("%s")) fail(`${where}: check names the new file as %s`);
      file(path, content(value, where), { mode, check, then });
    },
    service(unit, value = {}) {
      const where = `s.service(${JSON.stringify(unit)})`;
      options(value, ["text", "from", "values", "user", "start"], where);
      const name = unitName(unit, where);
      const { user: own, start = true, ...source } = value as { user?: boolean; start?: boolean; text?: string; from?: string };
      const ctl = control(own);
      const has = source.text !== undefined || source.from !== undefined;
      if (!has && !start) fail(`${where} has neither content nor anything to start`);
      if (has) file(`${folder(own)}/${name}`, content(source, where), { then: start ? restarted(ctl, name) : `${ctl} daemon-reload` });
      if (start) {
        step(`run ${name}`, own, `${ctl} is-enabled -q ${name} && ${ctl} is-active -q ${name}`,
          `${ctl} reset-failed ${name} 2>/dev/null || true\n${ctl} enable --now ${name}`,
          // A unit the machine had before stays as it is.
          has ? `${ctl} disable --now ${name}` : undefined);
      }
    },
    dropIn(unit, name, value) {
      const where = `s.dropIn(${JSON.stringify(unit)})`;
      options(value, ["text", "from", "values", "user", "restart"], where);
      const ctl = control(value.user);
      const target = unitName(unit, where);
      file(`${folder(value.user)}/${target}.d/${plain(name, where)}.conf`, content(value, where),
        { then: value.restart ? restarted(ctl, target) : `${ctl} daemon-reload` });
    },
    sysctl(name, settings) {
      const path = `/etc/sysctl.d/60-${plain(name, "s.sysctl()")}.conf`;
      const lines = Object.entries(settings).map(([key, value]) => {
        if (!/^[a-z0-9_./-]+$/.test(key) || !/^[^\n]+$/.test(String(value))) fail(`s.sysctl() takes the names and values of kernel settings, not ${key}`);
        return `${key} = ${value}\n`;
      });
      file(path, { text: lines.join("") }, { then: `if [ -e ${path} ]; then sysctl -q -p ${path}; fi` });
    },
    step(name, value) {
      const where = `s.step(${JSON.stringify(name)})`;
      options(value, ["check", "run", "undo", "user"], where);
      step(text(name, "s.step()"), value.user, inline(value.check, `${where}: check`), inline(value.run, `${where}: run`),
        value.undo === undefined ? undefined : inline(value.undo, `${where}: undo`));
    },
  });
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
