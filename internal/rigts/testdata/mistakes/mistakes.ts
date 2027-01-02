// Mistakes the types refuse. tsc passes only while every @ts-expect-error line is an error. The
// test writes .rig/aqt-rig.ts for this folder, from its .env.schema, files and skills, first, and
// copies the library modules into lib/ with aqt-rig module add, which points the imports below at them.
import { auto, enforce, env, exists, fmt, hold, host, installer, isLink, jsonText, local, onPath, profile, pwsh, rig, script, shell, sync, type Linux, type Mac, type Machine, type Module, type Part, type ProfilePlan, type Windows } from "aqt-rig";
import { agents, type AgentsOptions, type KnownClaudeSettings, type KnownCodexSettings } from "aqt-rig/agents";
import { opencode } from "aqt-rig/agents/adapters/opencode";
import { gitIdentities } from "aqt-rig/git";
import { argus } from "aqt-rig/argus";
import { cliproxy } from "aqt-rig/cliproxy";
import { account, apt, aptRepository, browsers, docker, firewall, nvidia, passwordlessSudo, rustCache, securityUpdates, ssh, swap } from "aqt-rig/linux";
import { t3code } from "aqt-rig/t3code";

declare const any: Machine;
declare const mac: Mac;
declare const lin: Linux;
declare const win: Windows;

argus(win, { url: "https://hub.example", slots: 2 });
argus(win, { url: "https://hub.example", release: "path", managed: true });
argus(lin, { url: "https://hub.example", managed: true });
jsonText({ users: [lin.user, { email: env.GIT_EMAIL }] });
// @ts-expect-error a public JSON string cannot include a sensitive reference
jsonText({ users: [{ token: env.NPM_AUTH_TOKEN }] });
// @ts-expect-error a worker needs an origin using HTTPS outside localhost
argus(mac, { url: "http://hub.example" });
// @ts-expect-error a local job has a program and arguments
argus(lin, { url: "https://hub.example", projects: { example: { repo: "~/work", jobs: { test: { command: [] } } } } });

export const oneAddress: AgentsOptions["gateway"] = { url: "https://models.example.ts.net", key: env.NPM_AUTH_TOKEN };
cliproxy(lin, { key: env.NPM_AUTH_TOKEN, managementKey: env.NPM_AUTH_TOKEN });
// @ts-expect-error the proxy runs as a systemd service
cliproxy(mac, { key: env.NPM_AUTH_TOKEN });
// @ts-expect-error a key is a value of the machine, never a literal in the repo
cliproxy(lin, { key: "sk-123" });
t3code(any, { agents: ["claude", "opencode"], limits: { url: "https://models.example.ts.net", managementKey: env.NPM_AUTH_TOKEN } });
// @ts-expect-error T3 Code offers claude, codex and opencode
t3code(mac, { agents: ["cursor"] });

const claude = { cleanupPeriodDays: env.BASH_TIMEOUT_MS, includeGitInstructions: lin.wsl } satisfies KnownClaudeSettings;
const codex = { model: "gpt", model_context_window: local(8000) } satisfies KnownCodexSettings;
agents(any, { instructions: "base/editorconfig", for: { claude: { settings: claude }, codex: { settings: codex } }, skills: false });
// @ts-expect-error a misspelled top-level key
({ cleanupPeriodDayz: 5 } satisfies KnownClaudeSettings);
// @ts-expect-error a public machine variable still needs the right type
({ cleanupPeriodDays: env.GIT_EMAIL } satisfies KnownClaudeSettings);
// @ts-expect-error model is a string
({ model: 5 } satisfies KnownCodexSettings);
// @ts-expect-error a misspelled key beside a valid one
({ model: "gpt", model_providr: "local" } satisfies KnownCodexSettings);
const allowed = { permissions: { defaultMode: "plan", allow: ["Bash(ls)"] }, env: { TOKEN: env.NPM_AUTH_TOKEN } } satisfies KnownClaudeSettings;
const roles = {
  agents: { max_depth: 2, reviewer: { description: "Review changes" } },
  sandbox_mode: sync("read-only", ["read-only", "workspace-write"]),
  tui: { animations: enforce(true) },
} satisfies KnownCodexSettings;
agents(any, { instructions: "base/editorconfig", for: { claude: { settings: allowed }, codex: { settings: roles } }, skills: false });
// @ts-expect-error the schema lists the supported permission modes
({ permissions: { defaultMode: "plna" } } satisfies KnownClaudeSettings);
// @ts-expect-error the sandbox mode is an enum behind a reference
({ sandbox_mode: "anything" } satisfies KnownCodexSettings);
// @ts-expect-error a named role has its own schema
({ agents: { reviewer: { deskription: "Review changes" } } } satisfies KnownCodexSettings);
// @ts-expect-error named roles do not widen the reserved keys
({ agents: { max_depth: true } } satisfies KnownCodexSettings);
// @ts-expect-error a nested key takes a boolean
({ tui: { animations: "yes" } } satisfies KnownCodexSettings);
// @ts-expect-error Claude settings can take null only where the schema allows it
({ cleanupPeriodDays: null } satisfies KnownClaudeSettings);
// @ts-expect-error TOML has no null
({ model: null } satisfies KnownCodexSettings);
// @ts-expect-error modes apply to entire lists
({ permissions: { allow: [local("Bash(ls)")] } } satisfies KnownClaudeSettings);

type Expr = number | ["+", Expr, Expr];
type Row = [[string], ...[number, boolean][]];
interface AppSettings {
  model: string;
  theme?: "dark" | "light";
}

declare module "aqt-rig" {
  interface JsonFiles {
    "~/.build.json": { signing?: "openpgp" | "ssh"; target: readonly [arch: "amd64" | "arm64", wsl: boolean] };
    "~/.calc.json": { expr: Expr };
    "~/.table.json": { rows: Row[] };
    "~/.app.json": AppSettings;
  }

  interface TomlFiles {
    "~/.codex/config.toml": { model: number };
    "~/.calc.toml": { expr: Expr };
    "~/.table.toml": { rows: Row[] };
  }
}

export function targets() {
  // @ts-expect-error a target is under ~/
  any.link("/etc/hosts", "base/editorconfig");
  // @ts-expect-error a link's source is a file of the repo
  any.link("~/.editorconfig", "base/editorconfg");
  any.link("~/.skills", "common/agents/skills");
  any.link("~/.review", "common/agents/skills/review/SKILL.md");
  // @ts-expect-error a deep path still has to start with a known folder
  any.link("~/.review", "common/agents/skill/review/SKILL.md");
  // @ts-expect-error a file holds data, not a function
  any.json("~/.x.json", { run: () => 1 });
  // @ts-expect-error text is text
  any.text("~/.x", 5);
}

export function values() {
  // @ts-expect-error a misspelled value
  any.text("~/.name", env.GIT_EMIAL);
  any.text("~/.editor", env.EDITOR_PATH);
  any.text("~/.editor", env.EDITOR_PATH.or("vi"));
  any.text("~/.editor", fmt`${env.EDITOR_PATH} --wait`);
  any.step("editor", { env: { EDITOR: env.EDITOR_PATH }, check: onPath("vi"), run: shell`true` });
  any.tool("ripgrep", { command: "rg", install: { mise: "ripgrep@14", brew: "ripgrep", winget: "BurntSushi.ripgrep.MSVC" } });
  // @ts-expect-error a package manager m.tool does not know
  any.tool("ripgrep", { install: { apt: "ripgrep" } });
  // @ts-expect-error the build does not know a value of the machine, so === is never right
  if (env.GIT_SIGNING_FORMAT === "ssh") return;
  // @ts-expect-error the comparison knows the options
  any.when(env.GIT_SIGNING_FORMAT.is("gpg"), () => {});
  // @ts-expect-error a sensitive value cannot be compared, not even on the machine
  any.when(env.NPM_AUTH_TOKEN.is("hunter2"), () => {});
  // @ts-expect-error a number is not a text until String() or fmt makes it one
  any.text("~/.timeout", env.BASH_TIMEOUT_MS);
  // @ts-expect-error only Linux can run inside Windows
  any.when(mac.wsl.is(true), () => {});
  // @ts-expect-error a key is text the build knows, not a value of the machine
  any.json("~/.x.json", { [env.GIT_EMAIL]: 1 });
}

export function formats() {
  // @ts-expect-error TOML has no null
  any.toml("~/.x.toml", { a: null });
  // @ts-expect-error not inside a list either
  any.toml("~/.x.toml", { a: [1, null] });
  // @ts-expect-error INI holds sections of keys, nothing deeper
  any.ini("~/.npmrc", { a: { b: { c: "x" } } });
  // @ts-expect-error INI holds no lists
  any.ini("~/.npmrc", { a: ["x"] });
  // @ts-expect-error INI has no null
  any.ini("~/.npmrc", { a: null });
  // @ts-expect-error a git config variable is inside a section
  any.gitconfig("~/.gitconfig", { user: "me" });
  // @ts-expect-error a subsection holds variables, nothing deeper
  any.gitconfig("~/.gitconfig", { a: { b: { c: { d: "x" } } } });
  // @ts-expect-error a variable set several times is a list of values
  any.gitconfig("~/.gitconfig", { a: { b: [{ c: "x" }] } });
  // @ts-expect-error git config has no null
  any.gitconfig("~/.gitconfig", { a: { b: null } });
}

export function modes() {
  any.json("~/.x.json", { model: local(env.GIT_EMAIL), ui: local({ theme: "dark", telemetry: enforce(false) }), allow: enforce(["read"]), none: local(null) });
  any.json("~/.x.json", local({ model: "opus" }));
  const app: AppSettings = { model: "opus", theme: "dark" };
  any.json("~/.app.json", local(app));
  any.json("~/.app.json", { ...app, model: enforce(app.model) });
  any.toml("~/.x.toml", local({ a: 1, t: { b: enforce(true), list: [1, 2] } }));
  lin.json("~/.build.json", local({ signing: "ssh", target: ["amd64", false] }));
  lin.json("~/.build.json", { signing: local(env.GIT_SIGNING_FORMAT), target: enforce(["arm64", lin.wsl]) });
  // @ts-expect-error a list is one leaf, so nothing in it takes a mode
  any.json("~/.x.json", { allow: [local("read")] });
  // @ts-expect-error not deeper in a list either
  any.toml("~/.x.toml", { rules: [{ a: enforce(1) }] });
  // @ts-expect-error nor in a list of a typed file
  lin.json("~/.build.json", { target: [local("arm64"), false] });
  // @ts-expect-error a typed list keeps its type inside a mode
  lin.json("~/.build.json", { target: local(["arm64"]) });
  // @ts-expect-error TOML has no null, wrapped or not
  any.toml("~/.x.toml", { a: local(null) });
  // @ts-expect-error only m.json and m.toml take a mode
  any.ini("~/.npmrc", { color: local(true) });
  // @ts-expect-error a mode is for the data of a file, not its content
  any.text("~/.x", local("x"));
  any.json("~/.app.json", { model: "opus", theme: sync("dark", ["dark", "light"]) });
  any.json("~/.x.json", { ui: local({ voice: sync(true), theme: sync("dark", ["dark", "dim"]) }) });
  // @ts-expect-error sync() shares one value, so it takes no value of the machine
  any.json("~/.x.json", { theme: sync(env.GIT_EMAIL, ["a"]) });
  // @ts-expect-error a string needs the list of strings it may be
  any.json("~/.x.json", { theme: sync("dark") });
  // @ts-expect-error the starting value is one of the choices
  any.json("~/.x.json", { theme: sync("dim", ["dark", "light"]) });
  // @ts-expect-error sync() takes no number, list or object
  any.json("~/.x.json", { size: sync(12) });
  // @ts-expect-error a typed key keeps its type inside sync()
  any.json("~/.app.json", { model: "opus", theme: sync(true) });
}

export function steps() {
  // @ts-expect-error only a link takes sync
  any.json("~/.x.json", {}, { sync: true });
  // @ts-expect-error a link takes sync and nothing else
  any.link("~/.x", "base/editorconfig", { copy: true });
  // @ts-expect-error sync is true or false
  any.link("~/.x", "base/editorconfig", { sync: "yes" });
  // @ts-expect-error a value of the machine goes in env, not in a command's text
  any.step("note", { check: onPath("x"), run: shell`echo ${env.GIT_EMAIL}` });
  // @ts-expect-error a sensitive value never goes into a step's environment
  any.step("login", { env: { TOKEN: env.NPM_AUTH_TOKEN }, check: onPath("npm"), run: shell`npm login` });
  // @ts-expect-error a sensitive value never goes into a command
  any.step("login", { check: onPath("npm"), run: shell`npm login --token ${env.NPM_AUTH_TOKEN}` });
  // @ts-expect-error not even through fmt
  any.step("login", { check: onPath("npm"), run: shell`npm login --token ${fmt`${env.NPM_AUTH_TOKEN}`}` });
  // @ts-expect-error a check is typed, not a bare string
  any.step("git", { check: "command -v git", run: shell`true` });
  // @ts-expect-error a step says what it checks
  any.step("git", { run: shell`true` });
  // @ts-expect-error a check is not something to run
  any.step("git", { check: onPath("git"), run: exists("~/.gitconfig") });
  // @ts-expect-error a step has no after: calls run in the order written
  any.step("git", { after: ["links"], check: onPath("git"), run: shell`true` });
  // @ts-expect-error PowerShell runs on Windows only
  mac.step("icons", { check: onPath("pwsh"), run: pwsh`Install-PSResource Terminal-Icons` });
  // @ts-expect-error as a check too
  lin.step("icons", { check: pwsh`exit 0`, run: shell`true` });
  // @ts-expect-error a script is a file of the repo
  any.step("tools", { check: isLink("~/.x"), run: script("base/instal.sh") });
  // @ts-expect-error an installer comes over HTTPS
  any.step("tools", { check: onPath("x"), run: installer("http://example.com/install.sh") });
  // @ts-expect-error an undo's text is kept on the machine, so it is not a script of the repo
  any.step("tools", { check: onPath("x"), run: shell`true`, undo: script("base/install.sh") });
  // @ts-expect-error nor an installer
  any.step("tools", { check: onPath("x"), run: shell`true`, undo: installer("https://example.com/uninstall.sh") });
  // @ts-expect-error nor a check
  any.step("tools", { check: onPath("x"), run: shell`true`, undo: onPath("x") });
  // @ts-expect-error an undo in PowerShell runs on Windows only
  lin.step("tools", { check: onPath("x"), run: shell`true`, undo: pwsh`exit 0` });
}

export function ownFiles() {
  lin.json("~/.build.json", { signing: env.GIT_SIGNING_FORMAT, target: [lin.arch, lin.wsl] });
  // @ts-expect-error a string with no known choices cannot set the signing format
  lin.json("~/.build.json", { signing: lin.user, target: ["arm64", false] });
  // @ts-expect-error the architecture comes before the WSL flag
  lin.json("~/.build.json", { target: [true, "amd64"] });
  // @ts-expect-error the tuple needs both fields
  lin.json("~/.build.json", { target: ["amd64"] });
  // @ts-expect-error a repo's own type for a path is checked
  any.toml("~/.codex/config.toml", { model: "gpt" });
}

export function recursiveTuples() {
  lin.json("~/.other.json", { value: 1 });
  lin.toml("~/.other.toml", { value: 1 });
  lin.json("~/.calc.json", { expr: ["+", 1, ["+", 2, env.BASH_TIMEOUT_MS]] });
  lin.toml("~/.calc.toml", { expr: ["+", ["+", 1, 2], 3] });
  // @ts-expect-error a nested sum still needs two operands
  lin.json("~/.calc.json", { expr: ["+", 1, ["+", 2]] });
  // @ts-expect-error the only operator is +
  lin.toml("~/.calc.toml", { expr: ["+", ["-", 1, 2], 3] });
}

export function rows() {
  lin.json("~/.table.json", { rows: [[["header"], [1, true], [env.BASH_TIMEOUT_MS, lin.wsl]]] });
  lin.toml("~/.table.toml", { rows: [[["header"]]] });
  // @ts-expect-error only the first entry can be a header
  lin.json("~/.table.json", { rows: [[["header"], ["bad"]]] });
  // @ts-expect-error each entry after the header must be a pair
  lin.toml("~/.table.toml", { rows: [[["header"], [1, false], ["bad"]]] });
}

function macOnly(m: Mac) {
  m.link("~/.zshrc", "base/editorconfig");
}

const shared: Module = (m) => m.clean("~");
const wsl: Module<"linux"> = (m) => m.when(m.wsl.is(true), () => m.clean("~/.config"));

export function matching() {
  lin.match(lin.arch, { amd64: wsl, arm64: (m) => m.when(m.wsl.is(true), () => shared(m)) });
  any.match(env.GIT_SIGNING_FORMAT, { ssh: (m) => m.gitconfig("~/.gitconfig", { gpg: { format: "ssh" } }), openpgp: shared });
  // @ts-expect-error a case for arm64 is missing
  any.match(any.arch, { amd64: shared });
  // @ts-expect-error extra cases cannot widen the options Varlock gives the value
  any.match(env.GIT_SIGNING_FORMAT, { ssh: shared, openpgp: shared, x509: shared });
  // @ts-expect-error a secret cannot decide which module applies
  any.match(env.NPM_AUTH_TOKEN, { work: shared });
  // @ts-expect-error a Windows case cannot call a Linux-only module
  win.match(win.arch, { amd64: wsl, arm64: shared });
}

export const profiles = rig({
  profiles: {
    lin: profile("linux", shared, wsl, (m) => m.wsl.is(false)),
    mac: profile("mac", (m) => macOnly(m)),
    // @ts-expect-error a later module still has to accept a Mac
    work: profile("mac", shared, wsl),
    // @ts-expect-error a profile needs at least one module
    empty: profile("linux"),
    // @ts-expect-error a Mac module in a Windows profile
    win: profile("windows", (m) => macOnly(m)),
    // @ts-expect-error bsd is no OS
    bsd: profile("bsd", () => {}),
  },
  // @ts-expect-error the default for Windows is a Windows profile
  default: { windows: "mac" },
});

export function skills() {
  // @ts-expect-error a skill that does not exist
  any.skills("~/.claude/skills", "common/agents/skills", { requires: { reveiw: "git" } });
  // @ts-expect-error a skill of another folder
  any.skills("~/.claude/skills", "common/agents/skills", { exclude: ["xcode"] });
  // @ts-expect-error requires takes a skill's name, not its folder in a group
  any.skills("~/.claude/skills", "common/agents/skills", { requires: { "tstack/lint": "git" } });
  // @ts-expect-error a folder that holds no skill yet has no names
  any.skills("~/.claude/skills", "empty/skills", { exclude: ["review"] });
  // @ts-expect-error the folder of the skills comes second, since rig.yaml no longer names it
  any.skills("~/.claude/skills", { exclude: ["review"] });
  // @ts-expect-error rig() takes no skills
  rig({ profiles: {}, skills: {} });
}

// What must compile.
export function fine() {
  win.step("icons", { check: pwsh`if (Get-Module -ListAvailable Terminal-Icons) { exit 0 } else { exit 1 }`, run: pwsh`Install-PSResource Terminal-Icons` });
  win.step("tools", { env: { H: win.home, EMAIL: env.GIT_EMAIL, N: 3 }, check: onPath("x"), run: shell`echo "$H" ${"plain"} ${2}` });
  win.step("note", { env: { EMAIL: env.GIT_EMAIL }, check: onPath("x"), run: pwsh`Write-Output $env:EMAIL` });
  any.step("lazygit", { check: onPath("lazygit"), run: shell`brew install lazygit`, undo: shell`brew uninstall lazygit` });
  win.step("lazygit", { check: onPath("lazygit"), run: pwsh`winget install JesseDuffield.lazygit`, undo: pwsh`winget uninstall JesseDuffield.lazygit` });
  lin.when(lin.wsl.is(true), () => {});
  any.text("~/.timeout", String(5));
  any.text("~/.timeout", fmt`${env.BASH_TIMEOUT_MS}`);
  any.json("~/.x.json", { token: env.NPM_AUTH_TOKEN, nested: { list: [1, env.GIT_EMAIL, null] } });
  any.toml("~/.x.toml", { a: 1, t: { b: [true, env.GIT_EMAIL], c: [{ d: "x" }] } });
  any.ini("~/.npmrc", { "//registry.npmjs.org/:_authToken": env.NPM_AUTH_TOKEN, "@scope:registry": "https://r.example", sec: { k: 1 } });
  any.gitconfig("~/.gitconfig", { user: { email: env.GIT_EMAIL }, gpg: { format: "ssh", ssh: { allowedSignersFile: "~/.ssh/a" } }, credential: { helper: ["", "gh"] } });
  any.link("~/.editorconfig", "base/editorconfig", { sync: true });
  any.toml("~/.codex/config.toml", { model: 5 });
  any.json("~/.x.json", { retries: env.NPM_RETRIES, strict: env.NPM_STRICT });
  any.toml("~/.x.toml", { retries: env.NPM_RETRIES, strict: [env.NPM_STRICT] });
  any.ini("~/.npmrc", { retries: env.NPM_RETRIES, sec: { strict: env.NPM_STRICT } });
  any.skills("~/.agents/skills", "common/agents/skills", { only: ["review", "pdf-*"], exclude: ["re?iew", "[a-z]*"] });
  any.skills("~/.codex/skills", "common/agents/skills", { only: ["lint", "tstack/lint", "tstack/*"], requires: { lint: "git" } });
  any.skills("~/.cursor/skills", "mac/skills", { only: ["xcode"] });
  any.skills("~/.windsurf/skills", "empty/skills", { exclude: ["draft-*"] });
  // A key whose value is undefined is left out, as JSON.stringify leaves it out.
  const signing = any.os === "mac" ? { user: { email: env.GIT_EMAIL }, gpg: { format: "ssh" } } : { user: { email: env.GIT_EMAIL } };
  any.gitconfig("~/.gitconfig", signing);
  any.gitconfig("~/.gitconfig", { user: { email: undefined, signingkey: "k" }, url: { "git@x:": { insteadOf: undefined } } });
  any.ini("~/.npmrc", { a: undefined, sec: { k: undefined } });
  any.json("~/.x.json", { a: undefined, b: { c: undefined } });
  any.toml("~/.x.toml", { a: undefined, t: { b: undefined } });
}

export function stepNames(plan: ProfilePlan): string[] {
  return plan.calls.filter(call => call.kind === "step").map(step => {
    // @ts-expect-error a step has no link source
    step.source;
    return step.name;
  });
}

export function identities() {
  gitIdentities(any, { work: { under: ["~/work", "~/old work"], email: env.GIT_EMAIL, name: any.user } });
  // @ts-expect-error an identity needs a repository folder
  gitIdentities(any, { work: { under: [], email: env.GIT_EMAIL } });
  // @ts-expect-error Git matches a literal folder under the home directory
  gitIdentities(any, { work: { under: env.EDITOR_PATH, email: env.GIT_EMAIL } });
  // @ts-expect-error the email must be text
  gitIdentities(any, { work: { under: "~/work", email: env.BASH_TIMEOUT_MS } });
}

export function agentOptions() {
  // @ts-expect-error instructions is a file of the repo
  agents(any, { instructions: "AGENTS.md", for: { claude: {} }, skills: false });
  // @ts-expect-error OpenCode's format is v1 or v2
  agents(any, { instructions: "base/editorconfig", for: { opencode: { format: "v3" } }, skills: false });
  // @ts-expect-error skills is false or what an agent gets
  agents(any, { instructions: "base/editorconfig", for: { codex: { skills: true } }, skills: false });
  // @ts-expect-error skills names the folder of the shared skills, or is false
  agents(any, { instructions: "base/editorconfig", for: { claude: {} } });
  // @ts-expect-error a skill that is not in the folder from names
  agents(any, { instructions: "base/editorconfig", for: { claude: {} }, skills: { from: "common/agents/skills", exclude: ["xcode"] } });
  // @ts-expect-error a skill that is not in the folder from names, in requires
  agents(any, { instructions: "base/editorconfig", for: { claude: {} }, skills: { from: "common/agents/skills", requires: { reveiw: "gh" } } });
  // @ts-expect-error a skill that is in no folder, on one agent
  agents(any, { instructions: "base/editorconfig", for: { claude: { skills: { only: ["reveiw"] } } }, skills: { from: "common/agents/skills" } });
  agents(any, { instructions: "base/editorconfig", for: { claude: {}, opencode: { format: "v1" } }, skills: { from: "common/agents/skills", requires: { review: "gh" } } });
  agents(any, { instructions: "base/editorconfig", for: { claude: { skills: { only: ["xcode"] } }, codex: { skills: { exclude: ["x*"] } } }, skills: { from: "mac/skills", exclude: ["xcode"], requires: { xcode: "xcodebuild" } } });
  agents(any, { instructions: "base/editorconfig", for: { opencode: { format: "v2", skills: false } }, skills: { from: "common/agents/skills" } });
  agents(any, { instructions: "base/editorconfig", for: { claude: {} }, skills: { from: "empty/skills" } });
  agents(any, { instructions: "base/editorconfig", for: { opencode: { ...opencode, instructionsFile: "~/oc/AGENTS.md" } }, skills: false });
  agents(any, { instructions: "base/editorconfig", for: {}, skills: false, mcp: { a: { url: "https://docs.example.com/mcp" }, b: { url: "http://localhost:8080/mcp" }, c: { url: "http://127.0.0.1" }, d: { url: "http://[::1]:3000/mcp" } } });
  // @ts-expect-error a token goes over HTTP only to this machine, and localhost.example.com is another
  agents(any, { instructions: "base/editorconfig", for: {}, skills: false, mcp: { docs: { url: "http://localhost.example.com/mcp" } } });
  const annotated: AgentsOptions = { instructions: "base/editorconfig", for: { opencode: { format: "v1" }, claude: { settings: { model: "opus" } } }, skills: { from: "common/agents/skills" } };
  agents(any, annotated);
  // @ts-expect-error an annotation names an agent aqt-rig does not ship in its type argument
  const unnamed: AgentsOptions = { instructions: "base/editorconfig", for: { cursor: { instructionsFile: "~/.cursor/AGENTS.md" } }, skills: false };
  const named: AgentsOptions<"cursor"> = { instructions: "base/editorconfig", for: { cursor: { instructionsFile: "~/.cursor/AGENTS.md" } }, skills: false };
  agents(any, named);
  // An agent's settings suggest the keys of its app's schema and refuse none: a key the schema does not list, or another value, passes.
  agents(any, { instructions: "base/editorconfig", for: { claude: { settings: { model: "opus", advisorModel: undefined, includeGitInstructions: lin.wsl, cleanupPeriodDays: env.BASH_TIMEOUT_MS, permissions: { defaultMode: "an option the app added", future: 1 }, autoUpdatesChannel: env.NPM_AUTH_TOKEN, env: { TOKEN: env.NPM_AUTH_TOKEN, DEBUG: 1 }, unknown: { a: [null] } } } }, skills: false });
  agents(any, { instructions: "base/editorconfig", for: { claude: { settings: { attribution: false, spinnerTipsOverride: { tips: [{ id: "a", text: "b" }, "c"] }, includeGitInstructions: "yes" } }, codex: { settings: { model: 5, sandbox_mode: "an option the app added" } } }, skills: false });
  // A mode may wrap any key of an agent's settings, or all of them.
  agents(any, { instructions: "base/editorconfig", for: { claude: { settings: local({ model: env.EDITOR_PATH, teammateDefaultModel: null, permissions: { allow: enforce(["Bash(ls)"]) }, cleanupPeriodDays: enforce(30) }) }, codex: { settings: { model: local("gpt"), tui: local({ theme: "dark" }) } }, opencode: { settings: local({ theme: "dark" }) } }, skills: false });
  agents(any, { instructions: "base/editorconfig", for: { claude: { settings: { teammateDefaultModel: local(null), enabledPlugins: local({ "x@y": true }) } } }, skills: false });
  // @ts-expect-error a mode wraps a key of the settings, not an item of a list
  agents(any, { instructions: "base/editorconfig", for: { claude: { settings: { permissions: { allow: [local("Bash(ls)")] } } } }, skills: false });
}

export function systems() {
  const all: Module = (m) => m.link("~/.editorconfig", "base/editorconfig");
  const linux: Module<"linux"> = (m) => m.when(m.wsl.is(true), () => {});
  // One function may give what the home folder and the system need of one thing.
  const shells = (...names: string[]): Part => [apt(...names, { zsh: "5.9" }), [account({ shell: "/usr/bin/zsh" })], linux];
  const own = auto("own", (s) => {
    aptRepository(s, "own", { url: "https://own.example", components: ["main"], key: { url: "https://own.example/key", fingerprint: "" } });
    s.service("own.service", { user: true, text: s.home });
  });
  const server = profile("ubuntu", all, linux, (m) => m.link("~/.x", "base/editorconfig"), shells("git"), ssh, firewall({ allow: ["22/tcp"] }), [swap("8G"), (m) => m.clean("~")]);
  const debian = profile("debian", all, ssh, own, docker({ rootless: false }));
  rig({
    profiles: { server, debian, laptop: profile("mac", all) },
    hosts: {
      builder: host(server, { user: "me" }, auto(docker({ rootless: true })), nvidia("580-server"), (m) => m.link("~/.y", "base/editorconfig"), browsers, hold([securityUpdates, own])),
      bare: host("debian", { user: "me" }, rustCache({ size: "2G", memory: "512M" }), passwordlessSudo),
    },
    default: { linux: "server", mac: "laptop" },
  });
  // @ts-expect-error a Mac has no system modules
  profile("mac", all, ssh);
  // @ts-expect-error not every Linux has them
  profile("linux", all, firewall({ allow: ["22/tcp"] }));
  // @ts-expect-error not inside a list either
  profile("windows", [all, [swap("8G")]]);
  // @ts-expect-error the driver comes from Ubuntu
  profile("debian", nvidia("580-server"));
  // @ts-expect-error not on one machine either
  host(debian, { user: "me" }, nvidia("580-server"));
  // @ts-expect-error without a profile there is no home folder to add to
  host("debian", { user: "me" }, (m: Linux) => m.clean("~"));
  // @ts-expect-error the driver comes from Ubuntu, here too
  host("debian", { user: "me" }, nvidia("580-server"));
  // @ts-expect-error the system of a Mac is not set up
  host(profile("mac", all), { user: "me" });
  // @ts-expect-error a module for PowerShell
  profile("ubuntu", (m: Windows) => m.clean("~"));
  // @ts-expect-error a module that says nothing about what waits
  profile("ubuntu", { name: "own" });
  // @ts-expect-error the default of a Mac is a profile for it
  rig({ profiles: { server }, default: { mac: "server" } });
  hold("ubuntu-only", { on: "ubuntu" }, (s) => {
    // @ts-expect-error it never runs on Debian
    if (s.distro === "debian") s.apt("x");
  });
}
