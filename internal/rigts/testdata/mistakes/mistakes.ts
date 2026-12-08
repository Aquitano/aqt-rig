// Mistakes the types refuse. tsc passes only while every @ts-expect-error line is an error. The
// test writes .rig/aqt-rig.ts for this folder, from its .env.schema, files and skills, first.
import { exists, fmt, installer, isLink, onPath, plugin, profile, pwsh, rig, script, secret, shell, vars, type Linux, type Mac, type Machine, type Windows } from "aqt-rig";

declare const any: Machine;
declare const mac: Mac;
declare const lin: Linux;
declare const win: Windows;

declare module "aqt-rig" {
  interface TomlFiles {
    "~/.codex/config.toml": { model: number };
  }
}

export function targets() {
  // @ts-expect-error a target is under ~/
  any.link("/etc/hosts", "base/editorconfig");
  // @ts-expect-error a link's source is a file of the repo
  any.link("~/.editorconfig", "base/editorconfg");
  // @ts-expect-error a file holds data, not a function
  any.json("~/.x.json", { run: () => 1 });
  // @ts-expect-error text is text
  any.text("~/.x", 5);
}

export function values() {
  // @ts-expect-error a misspelled value
  any.text("~/.name", vars.GIT_EMIAL);
  // @ts-expect-error a value only some profiles require may be unset, so it takes a fallback first
  any.text("~/.note", vars.DEVBOX_NOTE);
  // @ts-expect-error a secret is not among the public values
  any.text("~/.token", vars.NPM_AUTH_TOKEN);
  // @ts-expect-error a value that may be unset needs a fallback first
  any.text("~/.editor", vars.EDITOR_PATH);
  // @ts-expect-error the build does not know a value of the machine, so === is never right
  if (vars.GIT_SIGNING_FORMAT === "ssh") return;
  // @ts-expect-error the comparison knows the options
  any.when(vars.GIT_SIGNING_FORMAT.is("gpg"), () => {});
  // @ts-expect-error a secret cannot be compared, not even on the machine
  any.when(secret.NPM_AUTH_TOKEN.is("hunter2"), () => {});
  // @ts-expect-error a number is not a text until String() or fmt makes it one
  any.text("~/.timeout", vars.BASH_TIMEOUT_MS);
  // @ts-expect-error only Linux can run inside Windows
  any.when(mac.wsl.is(true), () => {});
  // @ts-expect-error a key is text the build knows, not a value of the machine
  any.json("~/.x.json", { [vars.GIT_EMAIL]: 1 });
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

export function steps() {
  // @ts-expect-error only a link takes sync
  any.json("~/.x.json", {}, { sync: true });
  // @ts-expect-error a link takes sync and nothing else
  any.link("~/.x", "base/editorconfig", { copy: true });
  // @ts-expect-error sync is true or false
  any.link("~/.x", "base/editorconfig", { sync: "yes" });
  // @ts-expect-error a value of the machine goes in env, not in a command's text
  any.step("note", { check: onPath("x"), run: shell`echo ${vars.GIT_EMAIL}` });
  // @ts-expect-error a secret never goes into a step's environment
  any.step("login", { env: { TOKEN: secret.NPM_AUTH_TOKEN }, check: onPath("npm"), run: shell`npm login` });
  // @ts-expect-error a secret never goes into a command
  any.step("login", { check: onPath("npm"), run: shell`npm login --token ${secret.NPM_AUTH_TOKEN}` });
  // @ts-expect-error not even through fmt
  any.step("login", { check: onPath("npm"), run: shell`npm login --token ${fmt`${secret.NPM_AUTH_TOKEN}`}` });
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

export function knownFiles() {
  // @ts-expect-error a repo's own type for a path wins over the one aqt-rig knows
  any.toml("~/.codex/config.toml", { model: "gpt" });
}

function macOnly(m: Mac) {
  m.link("~/.zshrc", "base/editorconfig");
}

export const profiles = rig({
  profiles: {
    mac: profile("mac", (m) => macOnly(m)),
    // @ts-expect-error a Mac module in a Windows profile
    win: profile("windows", (m) => macOnly(m)),
    // @ts-expect-error bsd is no OS
    bsd: profile("bsd", () => {}),
  },
  // @ts-expect-error the default for Windows is a Windows profile
  default: { windows: "mac" },
  // @ts-expect-error a skill that does not exist
  skills: { requires: { reveiw: "git" } },
});

export const hooks = plugin({
  name: "hooks",
  profile(m, plan) {
    if (m.os === "linux") m.when(m.wsl.is(true), () => m.link("~/.editorconfig", "base/editorconfig"));
    // @ts-expect-error a problem is a text
    plan.problem(1);
  },
  step(step, plan) {
    if (step.run.kind === "shell" && step.undo?.text === undefined) plan.problem(`${step.name} of ${plan.profile} has no undo`);
    // @ts-expect-error a hook reads a call and cannot change it
    step.name = "other";
    // @ts-expect-error a step has no target
    step.target;
  },
  file: (file) => void (file.format === "json" && file.target),
  // @ts-expect-error a hook that plugin() does not have
  steps() {},
});

rig({
  profiles: {},
  // @ts-expect-error a plugin is what plugin() takes, with a name
  plugins: [hooks, { step() {} }],
});

// @ts-expect-error a profile hook runs for every profile, so it takes any machine
plugin({ name: "wsl", profile(m: Linux) {} });
// @ts-expect-error a plugin's hooks are set where it is defined
hooks.step = () => {};

export const onlySkills = rig({
  profiles: {},
  // @ts-expect-error a skill that does not exist, in only
  skills: { agents: { codex: { only: ["reveiw"] } } },
});

// What must compile.
export function fine() {
  win.step("icons", { check: pwsh`if (Get-Module -ListAvailable Terminal-Icons) { exit 0 } else { exit 1 }`, run: pwsh`Install-PSResource Terminal-Icons` });
  win.step("tools", { env: { H: win.home, EMAIL: vars.GIT_EMAIL, N: 3 }, check: onPath("x"), run: shell`echo "$H" ${"plain"} ${2}` });
  win.step("note", { env: { EMAIL: vars.GIT_EMAIL }, check: onPath("x"), run: pwsh`Write-Output $env:EMAIL` });
  any.step("lazygit", { check: onPath("lazygit"), run: shell`brew install lazygit`, undo: shell`brew uninstall lazygit` });
  win.step("lazygit", { check: onPath("lazygit"), run: pwsh`winget install JesseDuffield.lazygit`, undo: pwsh`winget uninstall JesseDuffield.lazygit` });
  lin.when(lin.wsl.is(true), () => {});
  any.text("~/.timeout", String(5));
  any.text("~/.timeout", fmt`${vars.BASH_TIMEOUT_MS}`);
  any.json("~/.x.json", { token: secret.NPM_AUTH_TOKEN, nested: { list: [1, vars.GIT_EMAIL, null] } });
  any.toml("~/.x.toml", { a: 1, t: { b: [true, vars.GIT_EMAIL], c: [{ d: "x" }] } });
  any.ini("~/.npmrc", { "//registry.npmjs.org/:_authToken": secret.NPM_AUTH_TOKEN, "@scope:registry": "https://r.example", sec: { k: 1 } });
  any.gitconfig("~/.gitconfig", { user: { email: vars.GIT_EMAIL }, gpg: { format: "ssh", ssh: { allowedSignersFile: "~/.ssh/a" } }, credential: { helper: ["", "gh"] } });
  any.link("~/.editorconfig", "base/editorconfig", { sync: true });
  any.json("~/.claude/settings.json", { includeGitInstructions: lin.wsl, cleanupPeriodDays: vars.BASH_TIMEOUT_MS, permissions: { defaultMode: "an option the app added", future: 1 }, autoUpdatesChannel: secret.NPM_AUTH_TOKEN, env: { TOKEN: secret.NPM_AUTH_TOKEN, DEBUG: 1 }, unknown: { a: [null] } });
  any.json("~/.claude/settings.json", { attribution: false, spinnerTipsOverride: { tips: [{ id: "a", text: "b" }, "c"] }, includeGitInstructions: "yes" });
  any.toml("~/.codex/config.toml", { model: 5 });
  any.json("~/.x.json", { retries: secret.NPM_RETRIES, strict: secret.NPM_STRICT });
  any.toml("~/.x.toml", { retries: secret.NPM_RETRIES, strict: [secret.NPM_STRICT] });
  any.ini("~/.npmrc", { retries: secret.NPM_RETRIES, sec: { strict: secret.NPM_STRICT } });
  rig({ profiles: {}, skills: { agents: { codex: { only: ["review", "pdf-*"], exclude: ["re?iew", "[a-z]*"] } } } });
  // A key whose value is undefined is left out, as JSON.stringify leaves it out.
  const signing = any.os === "mac" ? { user: { email: vars.GIT_EMAIL }, gpg: { format: "ssh" } } : { user: { email: vars.GIT_EMAIL } };
  any.gitconfig("~/.gitconfig", signing);
  any.gitconfig("~/.gitconfig", { user: { email: undefined, signingkey: "k" }, url: { "git@x:": { insteadOf: undefined } } });
  any.ini("~/.npmrc", { a: undefined, sec: { k: undefined } });
  any.json("~/.x.json", { a: undefined, b: { c: undefined } });
  any.toml("~/.x.toml", { a: undefined, t: { b: undefined } });
  any.json("~/.claude/settings.json", { model: undefined });
}
