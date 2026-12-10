# `aqt-rig` design

The project and its command are both `aqt-rig`. The shorter `rig` is taken: Homebrew has a formula and Debian a package of that name.

This design went through three independent reviews before any code existed, and its `sync` and `apply` rules were run as a Python model first (`sim/sim.py`, 72 checks across 30 scenarios on three simulated machines). The Go tests port those scenarios.

## Scope of version 1

1. Set up a machine from a profile: steps, links and generated files in the order rig.ts declares them, then skill links.
2. Keep the owner's own skills in step on every machine without manual pulls or pushes.
3. Upgrade mise tools and Homebrew formulae daily or weekly, from the timer's sync.

Out of scope: deploying Docker stacks, a package list format of its own, secrets for more than one group of machines.

## Commands

```
aqt-rig new [<dir>] [--agents claude,codex,opencode] [--pre-push=false] [--workflow] [--skill local|global|none] [--yes]
aqt-rig init [<git-url>] [--profile NAME] [--repo PATH] [--no-timer] [--install-tools ask|auto|never]
             [--id ID] [--report-url URL] [--report-token-file PATH]
aqt-rig tools [--install-tools ask|auto|never]
aqt-rig apply [--dry-run] [--overwrite <file>...]
aqt-rig sync [--dry-run] [--no-push]
aqt-rig status
aqt-rig diff [<file>] [--exit-code]
aqt-rig upgrade [--dry-run]
aqt-rig timer on|off
aqt-rig validate
aqt-rig profiles
aqt-rig why <path>
aqt-rig pin [--min] [<version>] [--dry-run]
aqt-rig add <module>
aqt-rig add --update [<module>...]
aqt-rig outdated
aqt-rig skill install [--global | --local]
aqt-rig skill print
```

Global: `--help`, `--version`, `--repo PATH` (also `AQT_RIG_REPO`), `--home PATH` (also `AQT_RIG_HOME`), `--no-color`, `--json` (see JSON output). A `--repo` or `--home` whose value is empty or starts with `-` is wrong usage, refused before anything else, `--help` and `--version` included, since the parser takes the argument after the flag as its value even when it is another flag, as in `apply --home --dry-run`. A folder whose name starts with `-` is given as `./-x`.

`--home` names the home folder `aqt-rig` works on: `machine.yaml`, the state folder, links. `$AQT_RIG_HOME` names it when `--home` does not, so a sandbox shell sets it once, and an empty one counts as unset. Without either, it is the user's own. The scheduled job passes it, because a scheduler cannot set environment variables per job. Another home is not a sandbox: the scheduler is this machine's, and steps run their commands on this machine with only `HOME` changed (see `aqt-rig apply` and `aqt-rig timer on|off`).

`--version` prints the version, commit and build date a release stamps in. A `go install` of a tag prints the module version, and a build in a checkout prints `dev` with the commit and its commit time.

No command asks a question when there is no terminal, or with `--json`.

### JSON output

With `--json`, standard output holds exactly one JSON document, indented by two spaces as `status --json` is, and ending in a newline. Standard error and the exit code are as without it. `status`, `validate` and `why` print the documents their sections describe. Every other command prints an envelope:

```json
{
  "schema_version": 1,
  "command": "apply",
  "exit_code": 0,
  "lines": [{ "level": "ok", "label": "link", "text": "~/.gitconfig: created" }],
  "result": {},
  "error": "the message of the error the command failed with"
}
```

- `command` is the command as typed after `aqt-rig`, such as `timer on`, and empty for `aqt-rig` alone.
- `lines` are the lines the command would print, in order, each with a closed `level` (`info`, `ok`, `warn`, `fail`), its `label` and its `text`. A command that prints none has an empty list. A text holds nothing the output for people hides.
- `result` is there only for the commands below. Output a command prints besides its lines, such as `diff`'s unified diffs, is left out, since the result carries it. Output of the programs a command runs, such as install steps and extensions, goes to standard error.
  - `apply`: the `apply` part of `status --json`, of the run that just ended, with `waiting`, the files that wait for values. A dry run saves no result and has none.
  - `sync`: `sync`, the `sync` part of `status --json`, and `apply` when the sync applied, as for `apply`.
  - `upgrade`: the `upgrade` part of `status --json`, for this run, a dry run included.
  - `timer`: the `timer` part of `status --json` after `on` or `off`.
  - `diff`: `files`, each file that differs with `target`, `difference` as `status --json` names it in `files.differ`, for a file written key by key its `leaves` (`path`, `want`, `holds`, `hidden` and `then`, what apply does), and for a file written whole its unified diff as `diff`. A value the text hides is `null` with `hidden` true, a value an apply gives back is `null`, a value JSON cannot hold, such as a TOML `inf`, is `null`, and a diff the text hides is left out.
  - `new` and `init`: `repo`, `branch`, and for `init` the `profile` it applied and the machine's `id`, when it has one.
  - `profiles`: see `aqt-rig profiles`.
  - `pin`: `pin`, the release it wrote into `rig.yaml` or would write in a dry run, and `changed`, whether that changes the file.
  - `skill install`: `scope` (`global` or `local`), `version`, `repo` when `local`, and `targets`, each with `path` and `outcome` (`installed`, `updated`, `unchanged` or `foreign`).
  - `skill print`: `text`, the embedded `SKILL.md`, as one string.
  - `--version` and `--help`: `text`, what was printed, as one string.
- `error` is there only when the command failed with an error, and holds the message standard error shows. A command that failed in its lines has none.
- Wrong usage prints the usage error on standard error and an envelope with `exit_code` 2 and `error`, also when the parser stopped before it read `--json`. After wrong usage, an envelope is printed when any argument before `--` is `--json`, or is `--json=` with a value Go's `strconv.ParseBool` reads as true, such as `--json=1`. Nothing parses the arguments again, so `apply --home --json` also gets one.
- Adding a key or a line never changes `schema_version`. Removing a key, changing what a key means, or adding a value to a closed set raises it by one, here and in `status --json`, and the release notes say what changed. The `text` of a line is for people and may change between releases; its `level` and `label` are stable.

### Which repo a command works on

A command that reads a config repo works on the first of these that applies:

1. `--repo`.
2. `$AQT_RIG_REPO`.
3. The current folder, or the nearest folder above it, that holds a `rig.yaml`.
4. The repo `machine.yaml` remembers.
5. `~/.dotfiles`, when it holds a `rig.yaml`.

`rig.yaml` marks a config repo, also when it is empty. So after `aqt-rig new test` and `cd test`, every command works on `test`. When the current folder wins over a different repo that `machine.yaml` remembers, the command goes on without asking and first prints one line that names both folders. That line always goes to standard error, so JSON output stays valid.

The profile `machine.yaml` remembers belongs to the remembered checkout: the repo `machine.yaml` names, else `~/.dotfiles` when it names none. A command that works on any other repo, however `--repo`, `$AQT_RIG_REPO` or the current folder named it, does not use that profile and takes the next one Profile assignment lists instead. The scheduled job's `--repo` names the remembered checkout once `init` ran, so it keeps its profile. Two paths name the same checkout when they lead to one existing folder, whatever their spelling, so `init <git-url>` decides this after it cloned.

When a folder that `--repo`, `$AQT_RIG_REPO` or `machine.yaml` names has no `rig.yaml`, the command fails and says which of them named it. When nothing applies, it fails, names the folders it looked in, and says that `aqt-rig new <dir>` creates a repo and `--repo <dir>` names one.

Two commands write a repo that need not exist yet and ignore the current folder: `new` without `<dir>` and `init <git-url>`. They use `--repo`, then `$AQT_RIG_REPO`, then the repo `machine.yaml` remembers, then `~/.dotfiles`. `aqt-rig hook pre-push` works on the current folder alone (see The pre-push hook), and the scheduled job passes `--repo`.

### Profile assignment

`machine.yaml` may name the machine with an `id`: 1 to 64 letters, digits, dots, dashes or underscores. Anything else is a problem in `machine.yaml`. Any problem there stops every command that reads the file, so a machine never takes another profile because aqt-rig could not read its id. `machines.yaml` at the repo root maps ids to profiles. It is committed; a hub writes it, and a person may too. aqt-rig reads it as written, and it is no part of `rig.ts` or what it builds.

```yaml
# ~/.config/aqt-rig/machine.yaml
repo: /home/me/.dotfiles
profile: lin
id: m-7f3a
```

```yaml
# machines.yaml
m-7f3a: lin
m-91bc: devbox
```

A command uses the first profile of these that applies:

1. `--profile` given to `init`.
2. The profile `machines.yaml` assigns this machine's `id` (`assigned`).
3. The profile `machine.yaml` remembers (`remembered`).
4. The `default` for the OS (`default`).

A machine without an `id` has no assignment. A machine reads only its own entry: a `machines.yaml` that does not parse stops every machine with an id, while an entry that is not valid, such as a key that is not an id, an id written twice, or a value that is not one name or is empty, stops only the machine it names, saved by sync with the code `config-invalid`, and never falls back to the remembered profile. `machines.yaml` takes no anchors or merge keys, so an alias or a `<<` is a problem of the entry that holds it. Such an entry is a `validate` problem and is ignored for every other machine. The id belongs to the machine and not to a checkout, so any repo's `machines.yaml` assigns it, while the remembered profile holds only in the remembered checkout. An assigned profile the repo does not declare is an error, saved by sync with the code `profile-unknown`, and never a reason to take the next source. Sync chooses the profile after its update, in step 5, so an assignment a hub pushes applies at the machine's next sync under sync's unattended rules: nothing in the way is replaced. An assignment never rewrites the `profile` of `machine.yaml`, which applies again once the assignment is gone. `init --profile X` on a machine whose id `machines.yaml` assigns another profile applies X and says in one line that the assignment wins at the next sync.

## Files

```
~/.dotfiles/rig.yaml             the settings aqt-rig reads without building rig.ts: rig, hooks, sync, upgrade, skills.source
~/.dotfiles/rig.ts               the profiles, and the modules it imports
~/.dotfiles/.env.schema          every value rig.ts uses, for Varlock (see Values)
~/.dotfiles/.env.local           gitignored: this machine's own values
~/.dotfiles/machines.yaml        the profile of each machine by id (see Profile assignment)
~/.config/aqt-rig/machine.yaml      repo path and profile of this machine, and optionally its id, report URL and whether extensions run (see Profile assignment, Report and Extensions)
~/.config/aqt-rig/report.token      mode 600, one line: the token a report sends, never printed (see Report)
~/.local/state/aqt-rig/         mode 700: last results, the records of the undo store (records/, mode 600), links rig made, logs,
                                the locks, and on Windows the Task Scheduler definitions (timer/)
~/.local/state/aqt-rig/extensions/<commit>-<n>/  the installed extensions (see Extensions)
```

```yaml
# rig.yaml
rig: "0.6.1"                                           # the aqt-rig release every machine applies with; see The pinned release
hooks:
  pre-push: true                                       # see The pre-push hook
sync:
  branch: main
  every: 1h
  commit: [common/agents/skills]                       # skill folders sync may commit by itself; a link's sync: true marks its source
  manifest: common/agents/upstream-skills.json         # skills listed here are never committed by sync
  quiet: 10m                                           # a skill is committed only after 10 minutes without a change
upgrade:
  every: weekly                                        # or daily
  managers: [mise, brew-formulae]
```

`sync.every` is at least a minute.

### The pinned release

`rig:` names one aqt-rig release, written as `MAJOR.MINOR.PATCH`, and every machine applies the repo only with exactly that release. Written as `>=MAJOR.MINOR.PATCH`, such as `rig: ">=0.6.0"`, it is a minimum instead: that release and every later one apply the repo, compared number by number, so `0.10.0` is later than `0.9.0`. A repo without the key pins nothing and every release applies it. `aqt-rig pin` writes the key.

A command that checks the pin compares it with the release it is and gets one verdict: `unpinned`, `matches` or `mismatch` for one release, `satisfied` or `too-old` for a minimum, or `dev` for a build that is no release, such as `dev` or a version with a suffix. A pin this release does not meet is `mismatch` or `too-old`, and both hold back the same way: the run names both releases, or the minimum and this release, and how to install one the pin allows: `mise use -g github:Aquitano/aqt-rig@<version>` or the release archive, then `aqt-rig timer on`, since the scheduled job keeps running the binary it was turned on with. For a minimum the version is the lowest release it allows, and any later one works too. Nothing installs it by itself. A `dev` build applies a pinned repo and prints one warning line that names the pin. `init`, `apply`, `diff` and `sync` hold back, and `status` and `validate` say so; each section says how.

A `v` prefix, a range other than `>=`, `>=` without one release after it or with a space inside, `latest`, a mapping, a list or another value that is not one release or a minimum is a `rig.yaml` problem on its line, and it still holds every release back, since a newer release may write a form this one cannot read. The message then says to fix the value or install the release that wrote it. An empty value is only a problem. Each command reads the pin also from a `rig.yaml` with other problems, since a newer release may add a key in the same commit that pins it.

A sync that holds saves the pin it held for, as `rig:` writes it. A sync that stops before it checks a pin, such as offline, keeps it, and the first sync that gets past the pin drops it. Until then that pin is the one this machine has to meet, over the pin in the working tree, for `status` and the report. While this release does not meet that pin or the working tree's, the timer upgrades nothing and no extension runs.

A repo writes its profiles and modules in TypeScript (see The config in TypeScript).

A profile is `profile(os, (m) => { ... })`: an `os` (`linux`, `mac` or `windows`) and a function that sets up a machine of that OS by calling modules. `default` maps an OS to a profile for that OS. Reading the profiles fails when a profile's `os` is none of these, or when `default` names a profile that does not exist or one for another OS. Sync's steps 0 to 4 read only `rig.yaml`, so a broken profile list stops only the `apply` of step 5.

A module is a plain function that takes the machine, and any typed arguments it likes, and calls it: `m.link`, `m.json`, `m.toml`, `m.ini`, `m.gitconfig`, `m.text`, `m.step`, `m.clean` and `m.when` (see The config in TypeScript). Steps install the mise, Brewfile, winget and apt lists.

A target is a path under `~/`, since the types and the helper allow nothing else, with three exceptions that are problems. A link or file target that is the home folder or a folder above it, such as `~/..`, would move the home folder aside. A target that is `~/.config/aqt-rig` or `~/.local/state/aqt-rig`, lies in one of them or holds one, such as `~/.config/aqt-rig/machine.yaml` or a link at `~/.local`, would replace aqt-rig's own files, and a machine whose `machine.yaml` is replaced loses its repo, its profile and its id. And a target inside the folder of a `link` target of the same profile, such as `~/.config/nvim/local.lua` beside `~/.config/nvim: nvim`, would be made inside the repo, since that folder leads there; only a link to the very file the folder link already reaches, which changes nothing, is allowed. On macOS and Windows profiles the comparison ignores case. So does every comparison of two targets of such a profile, since its file system reads `~/.Zshrc` and `~/.zshrc` as one file: two links that differ only in case are one target linked twice, and two file calls whose targets differ only in case are a problem that asks to write the target one way. The check compares targets as written, so `apply` also refuses to make a link or write a file in a folder that lies in the repo, which catches a target written another way, such as an absolute or relative path under a folder link written with `~`. It follows the links on the way name by name, as the system does, applies `..` in a link after the link, and compares folders as files, not spellings. A target with `..` after a name other than `~` is a problem, since after a link to a folder `..` leads where the path does not show; `~/../other` stays the owner's choice. A target has one spelling: the plan loader drops an empty name and a `.`, so `~/./a`, `~//a` and `~/a/` are the target `~/a`, which groups its calls, keys its records and its link, and is what is given back. A target with a backslash is a problem, since Windows reads it as a folder separator. It also refuses a target that is the repo or a real folder above it, which replacing would move aside. That link or file fails, and the repo stays as it was. Beyond that, `apply` acts on a target only when no folder between the home folder and the target is a link; a home folder that is itself reached through a link is fine, since only what lies between it and the target counts. A target behind such a folder, a link the profile does not know or one the owner made, is in the way with the reason, `~/cfg/notes.txt: in the way: ~/cfg is a link, and aqt-rig acts on no target behind one`, and its line fails: it is not in the question, and nothing of it is written, moved aside, moved back or removed, also when its line is removed. A dead link that `m.clean` would remove follows the same rule: one behind such a folder, the folder `m.clean` names included, stays, and the line for it says why, in a dry run too. A link into the repo on the way says instead that the target is in the repo. This is the rule the plan loader applies to a target inside the folder of a `link` target of the same profile, for any link on the way. Skill links count from their agent's folder (see Skills).

A problem in a config file names the file, by its slash path relative to the repo, and the line, as in `modules/base.ts:7: link ~/.zshrc: base/zshr does not exist; did you mean base/zshrc?`. A problem in the plan names the line of the call that made it, and a problem between two calls names both. A problem in `default`, or a `skills` key that `rig()` still takes, names the line of the `rig()` call; a problem of an `m.skills` call names its own line. A command that reads the config stops at the first problem it finds and says how many more there are, which `aqt-rig validate` lists.

## The config in TypeScript

rig.ts is an authoring layer only: every command that needs the plan runs rig.ts and uses what it built, which no file holds. aqt-rig runs it itself, so no machine needs Node or mise to build or apply (see Building and keeping it deterministic). Extensions are programs of their own, which run with Node after `sync`, `apply` and `upgrade` when the repo has any: the `node` on the tool path, or one `init` downloads (see Extensions).

```
rig.yaml           rig, hooks, sync, upgrade, skills.source; no profiles, default or modules
rig.ts             export default rig({profiles, default, plugins}); imports the modules
modules/<name>.ts  export function name(m: Machine, ...) { m.link(...); ... }, named for what it sets up
.rig/aqt-rig.ts    the helper's types for an editor and tsc; gitignored, written by new, init, validate and apply
.rig/lib/          the library aqt-rig serves as "aqt-rig/<path>", written beside it (see Coding agents)
extensions/<name>/index.ts  an extension, which runs on machines after sync, apply and upgrade (see Extensions)
```

```ts
// rig.ts
import { profile, rig } from "aqt-rig";
import { base } from "./modules/base.ts";
import { codingAgents } from "./modules/agents.ts";

export default rig({
  profiles: {
    lin: profile("linux", (m) => { base(m); codingAgents(m); }),
    win: profile("windows", (m) => { base(m, { bashTimeoutMs: 600_000 }); codingAgents(m); }),
  },
  default: { linux: "lin", windows: "win" },
});

// modules/base.ts
import { env, isLink, onPath, shell, type Machine } from "aqt-rig";

export function base(m: Machine, { bashTimeoutMs = 120_000 } = {}) {
  m.link("~/.editorconfig", "base/editorconfig");
  m.json("~/.claude/settings.json", { env: { BASH_DEFAULT_TIMEOUT_MS: String(bashTimeoutMs), GIT_AUTHOR_EMAIL: env.GIT_EMAIL } });
  m.ini("~/.npmrc", { "//registry.npmjs.org/:_authToken": env.NPM_TOKEN });
  m.step("git", { check: onPath("git"), run: shell`echo install git with your package manager` });
  m.when(env.GIT_SIGNING_FORMAT.is("ssh"), () => {
    m.step("signing-key", { check: isLink("~/.ssh/id_signing.pub"), run: shell`ln -s "$HOME/.ssh/id_ed25519.pub" "$HOME/.ssh/id_signing.pub"` });
  });
}
```

### Finding the config

`rig.ts` at the repo root, beside `rig.yaml`, is the one entry: it exports the profiles and imports every module, directly or through other files. Every file imports the helper from the bare name `"aqt-rig"`, and the library from `"aqt-rig/<path>"`, such as `"aqt-rig/agents"`, which the build serves from inside aqt-rig. For tsc, the repo's `tsconfig.json` maps the names to the files on disk: `"paths": { "aqt-rig": ["./.rig/aqt-rig.ts"], "aqt-rig/*": ["./.rig/lib/*"] }`.

Only `rig.ts` at the root is special; any other file name works. The example names a module file for what it sets up, `modules/base.ts` and `modules/agents.ts`, and keeps the files those modules link in folders of their own, such as `base/` and `common/agents/`, so a link source is a path from the repo root in code, in errors and in `why`, and no two editor tabs read `rig.ts`. Its `tsconfig.json` includes `rig.ts`, `modules/**/*.ts` and `.rig/**/*.ts`.

`rig`, `hooks`, `sync`, `upgrade` and `skills.source` stay in `rig.yaml`, because sync reads them before and after it pulls, and the types rig.ts imports are written from `skills.source` before rig.ts runs; none may depend on rig.ts. Each other key that rig.ts owns is a problem in `rig.yaml` that names where it goes: `config`, which earlier versions read, says to remove it, `profiles` and `default` say to write them in `rig()`, `modules` says to call modules from a profile, and a `skills` key other than `source` says to call `m.skills` in each profile that links them. `rig.yaml` takes no anchors, aliases or `<<` merge keys, no key written twice and no second YAML document, so each setting is read as it is written.

### Running rig.ts

Every command that reads the plan runs rig.ts first and reads what it built: `apply`, `diff`, `why`, `validate`, `status`, `init`, and sync at its start and again in its `apply`. Running the example's rig.ts takes about 0.05 seconds. `rig.ts` and what it imports are the only source of truth, so two machines' config edits merge as plain TypeScript. A rig.ts that does not build stops the command that reads the plan with the problem on its line, before anything changes; nothing falls back to an older plan. `apply` saves it as the last apply's error, and sync records it as a config that is not valid, `error` with the code `config-invalid`, so the next sync runs rig.ts again. Skills wait too, since the `m.skills` calls are part of what rig.ts builds.

An unattended `apply`, such as sync's, applies only what is committed: it writes no file and runs no step while an input of the plan is not what HEAD holds (see Held back).

`new` runs the rig.ts it writes once, so it never writes a repo that does not build.

### Profiles and modules

`profile(os, body)` declares a profile. Building calls `body` once with a machine of that OS, a fresh one per profile, and records every call the body makes on it, in order. A module is any function the body calls with the machine; it takes ordinary typed arguments, and may call other modules. Nothing is relative to a module's folder: every path on the right of a call is a slash path from the repo root. What differs between profiles is an argument of a module, or a value the profile's own `.env.<profile>` file sets (see Values).

A call must happen while its profile's body runs, or a plugin's `profile` hook for that profile, which runs right after it (see Plugins). A call of any method of the machine after that fails the build, however it got there, such as from a promise or after an `import()`, and whatever its arguments, and so does a body or an `m.when` body that is an async function. The build reads the plan only once every job a profile queued has run. A profile or module may have any name, `__proto__` included.

The machine `m` has these members:

| Member | What it records |
|---|---|
| `m.os` | the OS of the profile, a plain value rig.ts may branch on |
| `m.home`, `m.user`, `m.hostname`, `m.arch`, and `m.wsl` on Linux | facts of the machine: references aqt-rig fills in at apply |
| `m.link(target, source, { sync })` | a link from `target` in the home folder to `source`, a file or folder of the repo |
| `m.json(target, doc)` | these keys of a JSON file; the app keeps every other key |
| `m.toml(...)` | the same for a TOML file (see Files from an object) |
| `m.ini(target, doc)`, `m.gitconfig(target, doc)` | a whole INI or git config file, written from these keys |
| `m.text(target, content)` | the whole content of a file |
| `m.step(name, { env, check, run, undo })` | a command that runs when its check fails, and the one that removes what it installed |
| `m.clean(...folders)` | dead links into the repo to remove from these folders |
| `m.when(condition, body)` | the calls of `body` hold only on a machine where `condition` does |

The calls return nothing. Each call has an id that stays the same across edits: `link:<target>`, `file:<target>` and `step:<name>`. Several calls may share one `file:` id: each is one part of that file.

### Plugins

Experimental: the hooks and what they get may change in any release.

A plugin hooks into the plan of every profile: an object with a `name` and hooks. `rig({ plugins: [...] })` turns it on. `plugin({ name, ...hooks })` gives the hooks of one defined elsewhere their types, and checks it where it is defined. A plugin is TypeScript of the repo that rig.ts imports. So it runs in the build, with the limits of rig.ts, its file is an input of the plan as a module's is, and a machine needs nothing more to run it.

```ts
import { plugin } from "aqt-rig";

export const noCurlPipe = plugin({
  name: "no-curl-pipe",
  step(step, plan) {
    if (/curl .*\| *(ba)?sh/.test(step.run.text)) plan.problem("pipes curl into a shell");
  },
});

export const editorconfig = plugin({
  name: "editorconfig",
  profile(m) {
    m.link("~/.editorconfig", "base/editorconfig");
  },
});
```

| Hook | Runs | Gets |
|---|---|---|
| `profile(m, plan)` | once per profile, after the profile's body | the machine, to make calls on as a module does |
| `link(link, plan)` | once per `m.link` call | `target`, in the one spelling `apply` uses, `source`, `sync` |
| `file(file, plan)` | once per call that sets a file, so several times for a file several calls set | `target`, as a link's, and `format` |
| `step(step, plan)` | once per `m.step` call | `name`, and `check`, `run` and `undo`, each with its `kind`, such as `shell` or `onPath`, and its `text`: the command, path, name or URL |
| `clean(clean, plan)` | once per `m.clean` call | `folders` |

- For each profile the build runs the profile's body, then the `profile` hook of each plugin in the order `plugins` lists them, then gives every call of the profile, in order, to the hook named like its kind, of each plugin in that order. So a hook for a kind of call sees the calls of every plugin, wherever its own plugin is listed.
- What a hook gets of a call also holds `at`, the place that made the call, and `plugin`, the name of the plugin whose `profile` hook made it, when one did. The plan holds that name with the call, and `why` shows it with each call it lists.
- A hook for a kind of call reads the call and may report a problem. It cannot change or remove a call, since a call that leaves the plan is a line that is gone, which `apply` undoes on every machine. A call on a machine it kept from its `profile` hook fails the build. `rig()` takes `default` and `skills` when it is called, so a hook, or any code that runs later, that changes those objects changes nothing.
- `plan` holds `profile`, the name of the profile, its `os`, and `problem(message)`. A problem is a problem of the config, on the line of the call the hook got, or of the `profile()` call for a `profile` hook: `rig.ts:13: profile lin: plugin no-curl-pipe: step fetch: pipes curl into a shell`. `validate` lists them, the same message on the same line once, and so the pre-push hook refuses the push. Like any problem of the plan it stops `apply`, also on a machine of another profile, until it is gone.
- An error a hook throws fails the build, as one in rig.ts does, and so does a hook that is an async function, once a call reaches it, a `plan.problem()` after the hooks of its profile returned, a name `plugins` lists twice, a hook the table does not have, and a plugin that is an object of a class and no plain object. A name is letters, digits, dots, dashes and underscores, and starts with a letter or a digit.
- rig.ts imports only files of the repo, so a plugin or module shared between repos is a copy in each. `git subtree add --prefix plugins/<name> <url> <ref> --squash` adds one at a commit of its own repository, and `git subtree pull` with the same arguments updates it.

### Files from an object

`m.json`, `m.toml`, `m.ini` and `m.gitconfig` take an object. A part sets leaves: a string, a number, a boolean, null or a list, each named by the keys that lead to it, such as `env.GIT_AUTHOR_EMAIL`. An object is no leaf: two parts' objects merge key by key, a part under `m.when` included, into one object for the file. A key whose value is `undefined` is left out, as `JSON.stringify` leaves it out, so `{ gpg: signing ? { format: "ssh" } : undefined }` sets no `gpg` section when `signing` is false; the types of every format accept it.

`m.json` and `m.toml` set single keys in a file that an app also writes, such as `~/.claude/settings.json`. aqt-rig owns the leaves the profile sets, and every other key of the file is the app's: never written, never reported. `apply` decides leaf by leaf (see The undo store), so on a machine where the file already exists the first apply adds the profile's keys and touches nothing else.

`m.ini` and `m.gitconfig` write the whole file from the object, as `m.text` writes it from its content. The file is aqt-rig's in every respect, as a text file is: it is one address of the undo store, what was there before is in the way and asked about at a terminal, an edit of it is kept and reported, `diff` shows a text diff, `--overwrite` replaces it, and removing the last line gives back what was there before. To keep a hand-written git config, link it from the repo and include the file `m.gitconfig` writes with `[include] path = ...`; a key `git config --global` sets in the hand-written file then wins over the included one, as git reads them.

What each format can hold. The types refuse what they can say, and the build refuses the rest, naming the line of the call:

| Call | The file | What a part may set |
|---|---|---|
| `m.json` | JSON | an object of any JSON values |
| `m.toml` | TOML | tables, and values and lists without null or an integer beyond 64 bits; a list, a list of tables included, is one leaf |
| `m.ini` | INI in the shape of `.npmrc` | keys at the top and `[section]`s of keys, each a string, a number or a boolean; no lists |
| `m.gitconfig` | git's config | sections that hold variables and subsections that hold variables, each a string, a number or a boolean, or a list of them for a variable set once per item |

In a git config file, `{ gpg: { format: "ssh", ssh: { allowedSignersFile: "~/.ssh/allowed_signers" } } }` is `format = ssh` under `[gpg]` and `allowedSignersFile` under `[gpg "ssh"]`. An empty list writes no variable. A secret may be a leaf in any format.

An edit of a JSON or TOML file changes the lines of the leaves it writes and keeps every other byte: comments, order, spacing, line endings, a byte order mark at the start and the app's keys. A new key goes after the last key of its table, and a new table goes at the end of the file. A table that a removal leaves empty goes too, unless its header line or a line under it carries a comment. The comment lines right above the next header belong to that header, so they neither keep the table nor go with it. So a TOML file that is given back gets its keys back, not its bytes: an empty table the owner had may go, and blank lines may move. A leaf may take the place of an empty table, never of one that holds anything. JSON has no comments: a JSON file that changes is written whole again with two-space indentation and its own line endings, its keys in their order and new keys after them. In TOML, dotted keys and inline tables work, and a key inside an inline table writes that inline table again. A list of tables, `[[rules]]`, is replaced or removed whole, and a new one is written as one `rules = [...]` line.

How a whole file is written:

- INI: the keys at the top first, then each section after a blank line, as `key=value` lines in the order the parts set them. Keys such as `//registry.npmjs.org/:_authToken` and `@scope:registry` are ordinary keys. A key or a value is written as it is whenever npm reads it back the same, and otherwise quoted as a JSON string, which npm reads back. There are no `key[]` lists. npm reads a dot in a section name as a section inside a section, which aqt-rig does not write, so a profile sets one level of sections and a section name holds no dot. A key that is empty, holds `=` or a line break, or has a name before a final `[]`, which npm reads as a list, or a section name that is empty or holds `]`, a dot or a line break, cannot be written: the build refuses it. A section name may hold `=`.
- git config: a `[section]` or `[section "subsection"]` header for each, in the order the parts first name it, with a tab before each variable and a variable set once for each item of a list. Values are quoted and escaped as git reads them back. A file may hold a variable and a subsection of one name, as `diff = auto` under `[color]` beside `[color "diff"]`. One part cannot set both, since one object cannot hold both, but two parts can. Section and variable names compare without case, as git compares them, and subsection names with case. A section name is letters, digits and `-`, a variable name the same and starting with a letter, and a subsection name anything but empty, a line break or NUL, as `git config` takes them; the build refuses any other name. git reads a value only up to a NUL byte, so a value that holds one is refused when the file is written, in a message that names the variable and not the value.

Values compare by type as well as value: `true` and `1` differ, and so do `1` and `1.0`. Integers compare exactly, so `9007199254740992` and `9007199254740993` differ. An INI or git config file holds only text, so a number or boolean a part sets there compares by the text it is written as.

`m.text` writes a whole file from its content, for any other format.

### Files that travel both ways

A change made on one machine reaches the others without an edit of rig.ts when the file is a link marked `sync: true`:

```ts
// A linked file: the repo file is the file, and sync commits it when it changes.
m.link("~/.gitconfig", "git/gitconfig", { sync: true });
```

- `m.link` takes `{ sync }`, a boolean. No other call takes a third argument. A call without it is as before.
- `sync: true` marks a repo path that sync commits by itself: the source of the link, a file or every file of a folder (see `aqt-rig sync`). The marks of every profile count, as rig.ts builds them when sync starts.

### Values of the machine

`env.NAME` is a value `.env.schema` declares (see Values). Varlock decides whether it is sensitive, so rig.ts names a public value and a sensitive one the same way. The build never resolves them: they are references that aqt-rig fills in at apply, as it does the facts of `m`. `m.os` is the one plain value, since the profile declares it.

- A value may sit in a plain template literal, as in `` `${env.EDITOR_PATH.or("vi")} --wait` ``, and in a step's `env`, never in the text of a `shell` or `pwsh` command (see Steps). A value in a template literal is filled in at apply, so code in rig.ts sees a placeholder there, never the value, and a string method such as `.toUpperCase()` changes the placeholder, not the value. Anything else that turns it into text, such as `.toUpperCase()` or `===`, fails the build or is a type error.
- `fmt` joins text and values into one value: `` fmt`Bearer ${env.TOKEN}` ``. With a sensitive value in it the result is sensitive.
- A sensitive value goes only into the content of a file, as a leaf of a file call or through `m.text`, `fmt` or a template literal. A step's `env` or a condition that takes one is refused at apply, since a command's environment shows in the process list and in logs, and `validate` reports it on the line of the call. The types refuse it too, where Varlock wrote them (see Types). A command's text, a check and a path hold no value of the machine at all.
- A value `.env.schema` lets a machine leave unset is optional: `env.NAME.or(fallback)` gives it a fallback before it goes into a file or a command.
- `env.NAME.is(literal)` is a condition for `m.when`. Nested `m.when` calls hold only where all of their conditions do.

### Steps

`m.step(name, { env, check, run, undo })` runs `run` when `check` fails. The build refuses a step with any other key, naming the line. A check is one of:

| Check | Passes when |
|---|---|
| `isLink(path)` | `path` in the home folder is a link |
| `exists(path)` | `path` in the home folder exists |
| `onPath(command)` | `command` is on the extended tool path |
| `unchanged(path)` | the file or folder `path` of the repo holds what it held when the step last succeeded |
| a command | the command exits 0 |

A command is one of `` shell`...` ``, which runs with bash, `` pwsh`...` ``, which only a Windows profile's steps take, `script(path)`, a script of the repo run with bash from the repo root, and `installer(url)`, an `https://` URL whose download runs with bash. The bash is the first on `PATH`, and on Windows Git for Windows' `bash.exe` beside `git` before that, since the first bash on a Windows `PATH` is usually the WSL launcher. A machine without bash fails each such step with `bash is required to run install steps`. The text of a `shell` or `pwsh` command is passed as the owner wrote it, byte for byte, so `grep '\.json$'` keeps its backslash, except for the two escapes TypeScript needs inside a template: `\${` reaches the shell as `${` and `` \` `` as a backtick. So `\${NAME}` is expanded by bash, and a PowerShell backtick is written `` \` ``. A string or a number of rig.ts may stand in it as `${...}`, since the build knows it and it becomes text of the command. A value of the machine may not: one there, also inside a string, fails the build on the line of the command and says to name it in `env`.

```ts
m.step("note", {
  env: { EMAIL: env.GIT_EMAIL },
  check: shell`grep -q "$EMAIL" "$HOME/.cache/note"`,
  run: shell`printf '%s\n' "$EMAIL" > "$HOME/.cache/note"`,
});
```

`env` maps a name to a public value of the machine: `env.NAME`, `env.NAME.or(...)`, a fact such as `m.hostname`, or a literal. The check and the command of the step, whatever their kind, get each name in their environment, which bash reads as `"$EMAIL"` and PowerShell as `$env:EMAIL`, so a space, a quote or a `$(...)` in a value reaches the command as that text and runs nothing. A name is letters, digits and `_`, not starting with a digit, so bash and PowerShell both read it as a variable. `HOME`, `PATH` and `DOTFILES`, which aqt-rig sets for every step, and any name that starts with `AQT_RIG_`, aqt-rig's own, are refused in any case, and so are two names that differ only in case, which Windows reads as one variable. A sensitive value in `env` fails the step at apply with `env.NAME is sensitive, so it may go only into a file's content`, before anything runs. A step that names a value the machine does not have waits. No output shows a value of `env`: a dry run prints the command as written and the names it would get.

`undo`, which a step may leave out, removes what `run` installed once the step is no longer declared for the machine: its line was removed, its `m.when` no longer holds, or the machine took another profile.

```ts
m.step("lazygit", {
  check: onPath("lazygit"),
  run: shell`brew install lazygit`,
  undo: shell`brew uninstall lazygit`,
});

m.step("lazygit", {
  check: onPath("lazygit"),
  run: pwsh`winget install --id JesseDuffield.lazygit --exact`,
  undo: pwsh`winget uninstall --id JesseDuffield.lazygit --exact`,
});
```

- `undo` is a `shell` or `pwsh` command, since aqt-rig keeps its text on the machine and the config may no longer hold it when it runs. The types refuse `script()`, `installer()` and a check there, and the build refuses them on the line of the call. It gets the step's `env`, as `run` does. The build refuses two steps of one profile whose undo has the same kind and text and whose `env` is declared the same, naming both lines, since removing one would undo what the other installed. Steps of different profiles may share an undo.
- When `apply` runs a step's `run` because its check failed, and the run succeeds, the state of the machine records the step by name, with its run, its undo and env as they were built for this machine, and the profile. The record keeps the step's check too when the check's text is all it reads: `onPath`, `exists`, `isLink`, `shell` and `pwsh`, not `unchanged()` or `script()`, which read the repo. A step whose check passed without aqt-rig running anything gets no record: what was there before is the owner's, and aqt-rig never removes it. This is the line the undo store draws for files.
- While a recorded step is still declared, each `apply` saves the undo it declares now, so a corrected undo is the one that runs later. When that undo differs from the recorded one, `apply` prints `lazygit: undo changed`, so an edit of an undo is seen at the next apply, not only once the line goes. A step that no longer declares an `undo` loses its record, and nothing runs for it later. A step that waits for a value of its `env` keeps its record as it was.
- A record belongs to one profile. Within the current profile, a record and a declared step are the same step when the name is the same, so a corrected `run` or `undo` stays the same step. A record of the current profile whose name the plan no longer declares is the step it was renamed to when exactly one declared step of another name and with no record has the record's `run` or its `undo`, and its `env` as built for this machine, and no other such record matches that step. The record takes the new name, nothing runs, and `apply` prints `lazygit: now step lazy-git, kept installed`. A step whose `env` has the record's names, and the record's value for each name this machine knows, while another value is missing here, may still be that step: the record waits with it. With no such step, or more than one, the record is released as below. A record of another profile is looked at once per run: it moves to the current profile when the plan declares a step of that name whose `m.when` does not fail here, the current profile has no record of that name yet, and that step's `run` or its `undo`, and its `env` as built for this machine, equal the record's, as for the step of a module both profiles use. When that step's `env` has the record's names and the record's value for each name this machine knows, while another value is missing here, the record waits with it, still of its own profile. A moved record is one record, now of the current profile. Every other record of another profile is released: its undo runs, a failed undo keeps it, still of its own profile and marked as released, to be tried again. A released record never moves to a step of another profile later, however that step changes. Only when the machine takes the record's own profile again is it that profile's record again. So there is at most one record per profile and name, a step declared now is touched by at most one record, and a step of that name that is not moved starts without a record, recorded only if `apply` then runs it.
- A recorded step that the plan no longer declares for this machine is released: `apply` runs the recorded undo once, before the calls of the plan, prints `lazygit: undone, since the line that set it is gone`, `since its m.when no longer holds` or `since the machine took another profile`, and drops the record. Several run in the reverse of the order their steps were recorded. A step whose `m.when` cannot be decided, because a value is missing, waits: nothing runs and the record stays, as for a file.
- When an undo fails and the record keeps a check, `apply` runs that check. When the check fails too, what the step installed is already gone: the failed undo counts as done, the record goes, and `apply` prints `lazygit: undo failed, but it was already gone, so its record goes`. Otherwise the record stays, the step's line and the run's exit code fail as for a failed step, and the next run tries again. The other undos and the rest of the run go on. Only a check that ran to its end counts: a path that does not exist, or a command that exited with a code. A command that could not start, such as a shell that is missing, a path aqt-rig may not read, and an interrupted run count nothing as gone. A record without a check, saved by an older aqt-rig or for a step whose check is `unchanged()` or `script()`, keeps failing after a removal by hand until the step is declared again. An undo that succeeds when the thing is already gone, such as `brew uninstall lazygit || true`, avoids that.
- `apply` saves the records of steps together with the hashes of `unchanged()` checks after each undo, after each step that changes them, and after a rename or a move to the current profile, before anything else runs, so a run that is killed loses at most what the step or undo it was running did to the records. The end of the run saves them again. A dry run saves nothing.
- `apply --dry-run` says which steps would be undone and why, prints each undo as written, and runs nothing.
- The apply of sync, and so of the timer, runs no undo, since nobody asked for that run. An uninstall cannot be reversed, while a file given back can, so files are still given back there and undos wait for a person. Such a run keeps each record as it was, prints `lazygit: undo waits for aqt-rig apply run by hand, since the line that set it is gone`, and saves the names in the apply result, which `status` shows on its apply line, `status --json` as `apply.undo_waiting` and `health` as `undo-waiting`. A later run that holds back, stops before it decides an undo, or is interrupted while that undo runs, saves that undo's name again, since its record still waits. A waiting undo fails nothing and is no reason for sync to apply again. The next `aqt-rig apply` someone runs, at a terminal or from a script, runs it, and so does `aqt-rig init`, which applies: running either is a decision, as `--overwrite` is. So removing a step on one machine reaches the others at their next sync, and uninstalls there only when someone runs `apply` or `init` on that machine.

### Types

`.rig/aqt-rig.ts` is the helper with a part written for the repo:

- The type of `env`, from the types Varlock writes for `.env.schema`. aqt-rig writes `.rig/varlock/.env.schema`, which imports `.env.schema` and asks for its types with `@generateTsTypes(path=../varlock-types.d.ts, auto=false)`, and runs `varlock codegen --path .rig/varlock/`. That writes `.rig/varlock-types.d.ts` and runs none of the schema's functions or plugins, and `auto=false` keeps a plain `varlock load` from writing it. The helper imports its `CoercedEnvSchema`, and one line names the values Varlock may show, read from its `PublicTypedEnvSchema`. So each value has the type Varlock gives it, such as the options of `enum(...)`, `number` or `boolean`, and is optional where a machine may leave it unset, `@required=forEnv(devbox)` included, since whether it is required depends on the profile. A public value is a `Var`, or an `OptionalVar` that takes `.or()` before it goes into a file, and a sensitive one is a `Secret`, which tsc refuses in a step's `env`, in a command and in `.is()`. Varlock's description of a value shows on hover. When Varlock is not on the tool path or fails, or its file holds no `PublicTypedEnvSchema`, the helper is still written, with every name allowed as public text, and `validate` says on standard error that the value types fell back. Without `.env.schema`, `env` has no names and Varlock does not run.
- `RepoPath`, the files and folders of the repo, which `m.link`, `script()` and `unchanged()` take. In a git checkout they are the ones `git ls-files --cached --others --exclude-standard` lists and the working tree still holds, so a file git ignores, such as `.env.local`, is not one, since a link to it works on one machine only. Outside a git checkout it is every file of the repo. A folder is one when it holds a listed file. The union lists three levels, or fewer when three would be more than 1000 paths, and for each folder at the last level it lists, any path inside it, so a large tree costs tsc a bounded union. `.git`, `.rig` and `node_modules` are left out.
- `SkillName`, the skills under `skills.source`, which the keys of `requires` in `m.skills` take.

`JsonFiles` and `TomlFiles` give a JSON or TOML file a type by its path, which `m.json` and `m.toml` check. A repo declares its own with `declare module "aqt-rig"`; the helper declares none, so any other path takes any data. The keys of an agent's own settings are typed in the agents library instead (see Coding agents). A value of the machine goes wherever a type has a string, a number or a boolean.

So a misspelt source, value or skill is a type error with tsc's `did you mean`, `os` and `default` are literal unions, a Windows-only call in a Mac module is a type error, and a target that is not under `~/` is one. The types are as old as the last time aqt-rig wrote them: a new file is not a `RepoPath` until the next `aqt-rig validate`. What the types cannot see stays with `validate` and `apply`, which report a source that does not exist and a value `.env.schema` does not declare.

### Building and keeping it deterministic

`aqt-rig validate` writes `.rig/aqt-rig.ts`, then runs rig.ts in a JavaScript engine built into aqt-rig: esbuild removes the types, and sobek, an engine written in Go, runs the modules. No Node, mise or other program takes part, so the build needs nothing on the machine but aqt-rig. aqt-rig has no type check of its own: types are the editor's and `tsc --noEmit`'s, in the repo or its CI, and `validate` says so. The example, and so `aqt-rig new`, puts a `mise.toml` at the repo root that pins `node` and `"npm:typescript"`, so `mise exec -- tsc --noEmit` runs the check; it serves tsc only.

The result must depend on the files rig.ts loads and on nothing else, so every machine on one commit builds one plan, and an unattended run that holds back for inputs HEAD does not hold applies only what is committed. Anything else rig.ts could read, such as the clock, the environment, the network or a file it did not load, would break both. So rig.ts runs with nothing to read but those files, under these rules:

- Process: aqt-rig starts itself again as a child process with an empty environment (on Windows, Go still passes `SYSTEMROOT`, which Windows needs) and two arguments: a hidden one that only this child takes, and the repo. An argument, unlike a variable, does not pass on to the programs a command starts, so no command run from aqt-rig turns into the child by accident. The child runs rig.ts, writes the result and the bytes of every file it loaded to standard output as JSON, and exits, so a rig.ts that runs away ends the child, never the aqt-rig that started it. The child's standard input is empty and it asks nothing.
- Memory: the child stops once the objects rig.ts holds pass 512 MiB, a hundred times what a config needs, with `aqt-rig: rig.ts used more than 512 MiB of memory, which no config needs`. A watcher in the child reads every 10 milliseconds how much the last garbage collection found rig.ts holding, so garbage does not count. The collector's limit is 640 MiB, a quarter more, so near 512 MiB it still has room and does not run back to back, and its next collection finds rig.ts over. The watcher also stops the child once the Go heap, garbage included, passes 640 MiB, with `aqt-rig: rig.ts made the heap pass 640 MiB, uncollected garbage included, which no config needs`. The heap counts an allocation when it is made, so this stops a single huge allocation and a builtin that allocates without returning to rig.ts, such as `new Array(2 ** 30).fill(0)`, before any collection. Both are readings, not a hard cap: a rig.ts that holds more than 512 MiB only between two readings and then finishes is not stopped. It works the same on Linux, macOS and Windows; a limit of the operating system would not: Linux's `RLIMIT_AS` counts address space Go reserves without using it, macOS does not enforce it, and Windows needs a job object of its own.
- Time: the child stops after three minutes, or at the caller's deadline when that comes first, and the message names the time it had: `could not run rig.ts: stopped after 3m0s`. Stopping it ends its whole process tree, as for a step.
- Depth: a call 10000 levels deep throws `RangeError: Maximum call stack size exceeded`, so a recursion that never ends stops before it takes the process down.
- Output: what rig.ts prints through `console` goes to standard error, each argument as `String()` gives it, joined by spaces. The first 1 MiB is shown, followed by a line that says how many bytes more rig.ts printed. aqt-rig keeps at most 2 MiB of the child's standard error, the reason it failed included, and at most 16 MiB of its result, a thousand times what a config needs: a larger result fails with `rig.ts evaluated to more than 16 MiB, which no config needs`. The memory watcher keeps running while the child turns the result into JSON.
- Imports: rig.ts may import only `.ts`, `.mts`, `.js` and `.mjs` files inside the repo and outside `node_modules`, by a relative path or a `file:` URL, and `"aqt-rig"` and `"aqt-rig/<path>"`, which aqt-rig serves, so a `node:` built-in, a package, an `https:` URL or a file elsewhere is refused, and so is an import through a link. A file is named by its path alone, so an import with a query or a fragment, such as `./modules/base.ts?v=1`, is refused. A `.json` file is refused, with import attributes or without, since a `.ts` file that exports the data does the same and tsc checks it: `aqt-rig: rig.ts cannot import JSON, as rig.ts does with ./data.json; export the data from a .ts file instead`. Every file is an ES module, `.ts` and `.mts` TypeScript and `.js` and `.mjs` JavaScript, whatever a `package.json` says, so `require` does not exist. Every file loaded, by a computed `import()` as well, counts as a file rig.ts loaded. An `import()` that fails, of a file that does not parse or whose own imports fail too, rejects its promise like any other, so a rig.ts that catches it goes on. A file of the repo that an `import()` tried and did not find counts as a file rig.ts loaded too, so an unattended run holds back while HEAD holds it and the disk does not. Not finding it is one observation, made during the build and again after it: the file does not exist, a link at its path points nowhere, or a folder on its way is a file. The build fails as changed only when that observation no longer holds after the build, so a link that points nowhere and stays so builds. Source maps are read only from inside a file, as esbuild writes them: code that `eval` or `Function` runs reads none, so a comment cannot name a file elsewhere on the machine.
- TypeScript: esbuild removes the types and compiles what is more than types, an `enum`, a `namespace` with code and parameter properties, so they run. `import x = require()` fails, since `require` does not exist. Imports stay as written, as tsc's `verbatimModuleSyntax` keeps them, so a type imported without `type` fails with `does not provide an export named`; the example's `tsconfig.json` sets `verbatimModuleSyntax`, so tsc reports it first. A file that does not parse stops the build at its line and column: `rig.ts:3:15: Unexpected "="`.
- Syntax: esbuild compiles async generators and `for await` for sobek, but some newer syntax still fails: the regular expression flags `v` and `d` throw `SyntaxError: Invalid flags supplied to RegExp constructor 'v'`, an `import()` with a second argument fails with `dynamic import requires exactly one argument`, a decorator does not parse, and `using` throws `TypeError: Object not disposable`, since `Symbol.dispose` and `Symbol.asyncDispose` are not defined.
- Globals: rig.ts has the language's own globals and `console`, and nothing else: `AggregateError`, `Array`, `ArrayBuffer`, `BigInt`, `BigInt64Array`, `BigUint64Array`, `Boolean`, `DataView`, `Date`, `Error`, `EvalError`, `Float16Array`, `Float32Array`, `Float64Array`, `Function`, `Infinity`, `Int16Array`, `Int32Array`, `Int8Array`, `Iterator`, `JSON`, `Map`, `Math`, `NaN`, `Number`, `Object`, `Promise`, `Proxy`, `RangeError`, `ReferenceError`, `Reflect`, `RegExp`, `Set`, `String`, `Symbol`, `SyntaxError`, `TypeError`, `URIError`, `Uint16Array`, `Uint32Array`, `Uint8Array`, `Uint8ClampedArray`, `WeakMap`, `WeakSet`, `console`, `decodeURI`, `decodeURIComponent`, `encodeURI`, `encodeURIComponent`, `escape`, `eval`, `globalThis`, `isFinite`, `isNaN`, `parseFloat`, `parseInt`, `undefined` and `unescape`. What Node or a browser adds, such as `Intl`, `URL`, `structuredClone`, `TextEncoder`, `atob`, the timers, `process`, `fetch`, `performance`, `WeakRef` and `FinalizationRegistry`, is not defined, and reading it throws `ReferenceError: Intl is not defined`. A list of what to allow stays complete as the engine changes, where a list of what to refuse would not.
- Clock and chance: `new Date()` without arguments, `Date()`, `Date.now` and `Math.random` throw `aqt-rig: rig.ts must give the same result on every machine and every run, so it cannot ...`. A `Date` of a given time works, and so do `Date.parse` and `Date.UTC`. `console` is only `log`, `info`, `debug`, `warn` and `error`, frozen.
- Time zone and locale: the time zone is UTC on every machine, so `new Date(0).toString()` is `Thu Jan 01 1970 00:00:00 GMT+0000 (UTC)` and a time without a zone, such as `Date.parse("2026-01-02T03:04:05")`, is read as UTC. The `toLocale` methods and `localeCompare` ignore the locale they are given and give one result everywhere: `01/01/1970, 00:00:00` for a date, and for a number what `toString` gives.
- Messages: a failure names a file by its path in the repo and a position as `file:line:column`, with the column counted from 1 as an editor counts. A stack keeps 10 frames and then says how many more it had. No message holds the home folder's path: a path inside it reads as `~/`, as in `rig.ts may import only .ts, .mts, .js and .mjs files inside the repo, not ~/outside.ts`.
- Files that change: a file rig.ts loaded that changed while it ran fails the build with `modules/base.ts changed while rig.ts ran; build again`, since the files an unattended run compares with HEAD would not be the ones that ran.
- Paths of this machine: A build fails when a text in the result holds the absolute path of the repo or of the home folder, as `import.meta.dirname`, `import.meta.filename` or a stack trace gives it, in any case and with either slash, since the result would then depend on where the checkout is. The path must end where a name cannot go on, so with the repo at `/tmp/rig` the texts `/tmp/rig` and `/tmp/rig/base` fail and `/tmp/rig-cache` does not.

These are guardrails against accidents, not a proof that a result depends on nothing but the files rig.ts loaded.

### The plan

What rig.ts builds, the plan, holds `at`, the place of the `rig()` call, `profiles`, each with its `os`, the place `at` of its `profile()` call and its `calls` in order, then `default` and `skills`. Each call holds its `id`, its `kind` (`link`, `file`, `step` or `clean`), `at`, the place in rig.ts that made it, `via`, the calls that led there from the profile, innermost first, and `when`, the conditions of the `m.when` calls around it. A call a plugin made holds the plugin's name as `plugin`. A call and a profile hold the `problems` the plugins reported about them, each with its `plugin` and `message`. A place is `file:line:column`, with the file as a slash path in the repo and the position in the TypeScript source. A value of the machine is an object with the one key `$rig`: `{"env": NAME}`, `{"env": NAME, "or": value}`, `{"fact": "home"}` and so on, or `{"fmt": [parts]}`. The plan holds no sensitivity: Varlock decides it at apply. A key named `$rig` in a file's data fails the build, and so does a key that holds a value of the machine, as `` { [`${env.NAME}`]: 1 } `` makes one, on the line of the call: a key is text the build knows.

- `validate` reports a rig.ts that does not build as its one problem: `rig.ts: does not build:` followed by the error. With a problem in `rig.yaml` it runs nothing.
- A real `apply` and `init` take the run lock that sync holds before they run rig.ts or choose a profile, so they never write `.rig/aqt-rig.ts` under a running sync.
- `.rig/aqt-rig.ts` is written through a temporary file that is renamed into place, so an editor that reads it while it is written sees the old file or the new one. The rename replaces a file that is a link instead of writing through it, and writing fails when `.rig` is a link that leads out of the repo, so it is written only inside the repo.

### The helper file

`.rig/aqt-rig.ts` is not committed: `.rig/` is in `.gitignore`. Besides `rig()`, `profile()`, `plugin()`, the machine's types and the helpers for checks, commands and values, it holds what extensions use: `Event`, `Status` and `readEvent()` (see Extensions). The build serves the helper that is built into `aqt-rig` for `"aqt-rig"` and for `.rig/aqt-rig.ts`, and the library for `"aqt-rig/<path>"` and for the files under `.rig/lib/`, so their bytes never reach `files`. The files on disk are there for an editor and `tsc` only; `new`, `init`, `validate` and an `apply` at a terminal write them, in Go and only when their bytes differ, with the two files of the value types beside the helper (see Types). Each file under `.rig/lib/` starts with a header that names the release, and a file there with that header which the library no longer has is removed, so a renamed file leaves nothing behind for `tsc`. None of them is ever written through a link that leads out of the repo. A config repo's CI runs `aqt-rig validate` before `tsc --noEmit`.

### The pre-push hook

`hooks: {pre-push: true}` in `rig.yaml` gives the clone a git `pre-push` hook that refuses a push whose rig.ts does not build or builds a config with problems, so a broken config never reaches the other machines, whose syncs would hold back on it. Without the key it is off, and nothing changes for a repo that does not ask for it.

A real `init` and `apply`, and `sync` when it is not a dry run, make the hook match the setting. Sync does it after its update and before its push, from `rig.yaml` as the commit the checkout is then on has it, never from the working tree, so a commit that turns the hook on or off takes effect for the next push, and an edit nobody committed changes nothing. `init` and `apply` read the working tree's `rig.yaml`, since there a person acts on what they see. The hook lives in the clone's hooks folder: `.git/hooks`, or the folder `core.hooksPath` names when that folder is inside the clone's git folder. Its text is:

```sh
#!/bin/sh
# Written by aqt-rig for hooks.pre-push in rig.yaml; aqt-rig replaces or removes this file.
if ! command -v aqt-rig >/dev/null 2>&1; then
  echo "aqt-rig: not on PATH, so this push goes ahead without a check of rig.ts" >&2
  exit 0
fi
aqt-rig hook pre-push "$@"
code=$?
if [ "$code" -eq 2 ]; then
  echo "aqt-rig: this aqt-rig cannot check pushes, so this push goes ahead; upgrade aqt-rig" >&2
  exit 0
fi
exit "$code"
```

A missing `aqt-rig` lets every push through with that line, since a missing tool must not stop every push, and so does one too old to have the `hook` command, which exits 2 for wrong usage. aqt-rig knows its own hook by the second line, and replaces a hook of its own whose text differs, such as an older version's. It never follows a link: a `pre-push` that is a link, even one that leads nowhere or to aqt-rig's own text, is someone else's, a new hook is created only where nothing is, and the hooks folder counts as inside the git folder only after the links in both paths are resolved.

- A `pre-push` aqt-rig did not write stays as it is, and the command says so with the line to add: `.git/hooks/pre-push is not aqt-rig's, so it stays; to check pushes, add this line to it before anything reads standard input: aqt-rig hook pre-push "$@" || exit 1`. With `core.hooksPath` naming a folder outside the git folder, such as a committed `.githooks`, aqt-rig writes nothing there, removes nothing there, also when the hook is off and the `pre-push` there is aqt-rig's, and gives the same line for that folder's `pre-push` when the hook is on.
- With the setting off, they remove aqt-rig's own hook and nothing else.

`aqt-rig hook pre-push <remote> <url>`, a hidden command, is what the hook runs. It works on the repo git runs it in, the current folder, never the one `machine.yaml` names, and takes no lock, since sync's own push runs it while sync holds the run lock. It reads git's lines, `<local ref> <local sha> <remote ref> <remote sha>`, and for each ref:

- A deletion, whose local sha is all zeros, passes.
- The range starts at the remote sha. For a new branch, whose remote sha is all zeros, or a remote sha this clone does not have, it starts at the merge base of the local sha and the remote's default branch, `refs/remotes/<remote>/HEAD`, and when there is none, every file of the pushed commit counts as changed.
- The push is checked only when the range changes a file the build reads: what is at `rig.yaml`, a file that ends in `.ts`, `.mts`, `.js` or `.mjs`, or what is at `.env.schema`, which fails the build when it is a folder It is checked too when the range changes what a link source, `script()` or `unchanged()` may name: it deletes or moves a path, turns it into another kind of entry, such as a file into a link, or adds a link or points one elsewhere. The trees at both ends are compared, not the log, so a push that only adds or edits own skills, as sync makes, passes without a build.
- A checked push refuses a commit whose `rig.yaml` or `.env.schema` is a link, a folder or a submodule, since aqt-rig reads each only as a file. It reads the pushed commit's `rig.yaml`. One that does not parse refuses the push, since it would stop every machine that pulls it. A commit without `rig.yaml` is no config repo and passes.
- A checked push builds the pushed commit, never the working tree. The hook writes the files of that commit's tree the build reads, as the step above names them, from git objects into a new temporary folder and runs the build there in memory as `aqt-rig validate` does. Nothing else is written, so a skill or an image is not copied for every push, and a file whose name the machine cannot hold does not fail it. The build reads `.env.schema` and the skill names too, but only for types it removes, and serves `"aqt-rig"` itself. Links and submodules are not written: one rig.ts never imports changes nothing, and an import through one fails as a missing file. The folder is removed afterwards. The hook runs no Varlock, which only some machines have, so the values rig.ts uses are left to `validate`, which the workflow `new` writes runs.
- The push is refused when rig.ts does not build: it does not parse, throws, or imports what it may not. The refusal names the ref, the commit and the error, with paths relative to the repo and never the temporary folder, and exits 1, which makes git refuse the whole push: `aqt-rig: refused the push of refs/heads/main: rig.ts at 1a2b3c4 does not build: could not run rig.ts:` followed by the error.
- The push is refused too when what rig.ts built has a problem `validate` would report: a problem The plan loader lists, a `default` that names nothing, a problem of an `m.skills` call, or a link source, `script()` or `unchanged()` path or skill folder the commit does not hold, which would stop the build on every machine. Sources and skills are looked up in the list of the commit's files, so none of them is written, and found as a clone would find them. A link in the commit is followed through that list one name at a time, as a checkout that holds links resolves it, so `missing/../b.conf` names nothing even with `b.conf` there, and `b.conf/` needs a folder. A link that leads outside the repo or to nothing names nothing. This models a checkout that holds links; on Windows with `core.symlinks=false`, git writes a link as a file that holds its target, which `validate` there finds, so the hook's check of the committed modes is the rule that holds on every machine. A submodule is the empty folder a clone leaves for it, so it can be a link source. Paths are compared as git spells them, case included, so a source that differs from its file only in case is refused, as Linux would refuse it, and no rule of the machine's OS for names applies, so `mods/aux` is a source on Windows too. What the folder does not hold goes unchecked: `machines.yaml`. The refusal lists the problems one per line, as `validate` prints them: `aqt-rig: refused the push of refs/heads/main: the config at 1a2b3c4 has problems:`.

### The plan loader

Every command reads what rig.ts built with one loader, which checks every fact that spans two calls, so `validate`, `apply` and `why` agree. Each problem names the line of the call, and a problem between two calls names both, as in `modules/base.ts:9: step git: is also declared at modules/base.ts:4`:

- A step name used twice in a profile.
- A link target declared twice, whatever the sources and the conditions, and a target that is both a link and a file. On macOS and Windows profiles targets compare without case, and two file calls on one target written in two spellings are a problem too.
- Two parts of one file with different formats.
- A part that sets what its format cannot hold (see Files from an object), naming the leaf: `modules/base.ts:12: file ~/.npmrc: registry: INI holds no lists`.
- Two parts of one file that hold for every machine and set the same leaf to different values. Equal values are fine. A leaf is a string, a number, a boolean, null or an array; objects merge key by key, and a key that holds a dot is one key, so `{ "a.b": 1 }` and `{ a: { b: 2 } }` set two leaves. Two calls are two parts even when one line makes both, as in a loop. In a git config file leaves compare as git compares names: `Core.AutoCRLF` and `core.autocrlf` are one leaf, and a variable and a subsection of one name, `color.diff` and `color.diff.old`, are two. A part inside `m.when` may set what another part sets, since only one of them may hold on a machine; the later one wins where both hold.
- Two links of any profile that mark repo paths with `sync: true` where one path lies inside the other, such as a file inside the folder another marked link names, which names both lines, and a link whose mark is a `sync.commit` folder, lies inside one or holds one, which names the folder. Sync takes the marks of every profile, and one repo path is under one mark at most and outside the skills, so the guards of that mark see every change its commit takes. Two links to one source are one mark. Sync marks none of them, so a rig.ts that builds with such marks anyway marks nothing there.
- A target that is the home folder or a folder above it, one that is, lies in or holds a folder of aqt-rig's own files, one with `..` after a name, and one inside the folder of a link target, as Files says.
- A link source, `script()` or `unchanged()` path that the repo does not hold, with `did you mean` for a close one.
- The problems of the `m.skills` calls (see Skills).

### Held back

The inputs of a plan are `rig.yaml`, `machines.yaml`, `rig.ts`, and every file rig.ts loaded when it ran, with `.env.schema` and the committed values of the profile it applies, `.env.<profile>`, except for a profile named `local`, whose file would be this machine's own `.env.local`. Another profile's `.env.<profile>`, `.env.local` and `.env.<profile>.local` are no input.

A run that holds back links only the skills the last apply gave each folder it recorded, from the source it recorded, and none when the checkout names another source; it removes no skill link and keeps the recorded layout, which a state from an earlier aqt-rig, without that selection, makes keep and count only the links already in place without linking anything new, since the skills folders of the checkout, or the profile `machines.yaml` picks, may be a draft.

An unattended run compares each input with HEAD by content: git's blob id of the file on disk, as git would store it, against the one in HEAD's tree at the same path. It holds back when HEAD does not hold the file, holds other content there, or the file on disk is not a regular file, and names each such file with which of the three it is: `held common/local.ts is not in HEAD, rig.ts differs from HEAD, .env.schema is not a regular file; skills only until each file matches HEAD`. A file HEAD does not hold that git ignores also names the rule that ignores it, since `git add -A` never takes such a file and so no commit ends the hold: `held common/imgup/imgup is not in HEAD and ignored by common/imgup/.gitignore:1 (/imgup); skills only until each file matches HEAD`. `status` says the run held back and that sync applies again once each file matches HEAD. Ignore rules, index flags such as `assume-unchanged`, and a repo nested in the config repo do not change the answer, so a tracked file that is unchanged and also matches an ignore rule applies. An input that neither the disk nor HEAD holds, such as a repo without `machines.yaml`, equals HEAD. An input that is a folder, as `unchanged()` may name, is compared by the same rule file by file: the regular files under it on disk must be exactly the files HEAD's tree holds under that path, each with the same content. A file there that HEAD does not hold, a file HEAD holds that is gone, which differs from HEAD, or other content holds the run back and is named, and so does anything under the folder that is not a regular file or a folder.

## Skills

A profile links the shared skills into an agent's folder with `m.skills(dir, { only, exclude, requires })`, one call per folder. Each profile makes its own calls, so a devbox can get other skills than a laptop. A repo usually makes these calls through `agents()` (see Coding agents), which calls `m.skills` for each agent that has a skills folder.

```ts
lin: profile("linux", (m) => {
  m.skills("~/.claude/skills", { exclude: ["pdf-*"] });                       // all but these
  m.skills("~/.agents/skills", { only: ["review", "git-*"] });                // only these
  m.skills("~/.cursor/skills", { requires: { "pdf-tools": "pdftotext" } });   // a skill, and the command it needs
}),
```

```yaml
# rig.yaml, only when the source is not the default
skills:
  source: common/agents/skills
```

- A skill is a folder directly under `source` that holds a regular `SKILL.md`. `source` is a slash path from the repo root, defaults to `common/agents/skills`, and must be one of the `sync.commit` folders, where sync looks for skills. Any other value, when a profile calls `m.skills` or `rig.yaml` sets `source`, is a problem `validate` reports, naming those folders, and the skills phase of `apply` fails on it. `source` is set in `rig.yaml` because the types rig.ts imports are written from it before rig.ts runs.
- `dir` is a path under `~/` that does not climb out with `..`. Each call links one link per skill into it. A folder that leads out of the home folder through a link fails the skills phase before anything is linked or removed. Two folders of one profile that are the same or one inside the other, compared name by name without case on every OS, so that `validate` gives one answer on Linux and on a Mac, are a problem; when they only meet through a link on the machine, which `validate` cannot see, the skills phase fails before anything is linked.
- `m.skills` inside `m.when` fails the build, since which skills a folder gets is decided when rig.ts runs; the message says that `agents()` makes the call, so `agents()` belongs outside `m.when`. A plugin's hooks do not see `m.skills` calls.
- `only` and `exclude` each list skill names or glob patterns. A folder gets a skill when `only` is empty or matches it, and `exclude` does not. A malformed pattern is a problem; a name or pattern that matches no skill is not.
- `requires` maps a skill to a command that must be on the extended tool path before the folder gets it. `apply` looks the command up when it links the skills, after the calls, so a skill whose command a step installs is linked on that same run.
- OpenCode also loads `~/.claude/skills` and `~/.agents/skills`, so `only` and `exclude` on its own folder cannot hide a skill that the Claude or Codex folder gets.
- A profile without an `m.skills` call links no skill. A folder a profile no longer declares loses its links, as the cleanup below says.
- `status`, `apply` and the state name each folder by its path as written, such as `~/.claude/skills`.
- `.rig/aqt-rig.ts` types the keys of `requires` as the skill names under `source` when it is written, so a misspelt skill is a type error, and the types, the linker and sync agree on where skills are. An entry of `only` or `exclude` is such a name, or text with `*`, `?` or `[`, so a misspelt plain name is a type error too.
- The loader checks each call, and `validate` reports on its line: a key other than `only`, `exclude` and `requires`; a `dir` outside the home folder; a skill under `requires` that is not a skill folder under `source`, with `did you mean`; a folder that is also the target of an `m.link` call of the same profile, lies inside one, or is, lies in or holds a folder of aqt-rig's own files, compared as that profile's OS compares targets; and a `source` that is inside no `sync.commit` folder, since sync would never commit those skills. A `skills` key in `rig()`, which earlier versions read, is a problem on the line of `rig()` that says to call `m.skills`, usually through `agents(m, { skills })`.
- Cleanup in an agent folder removes only links shaped like the ones aqt-rig makes: a link whose own name is the name of the skill folder it points to. A link such as `~/bin/quick-review` to the `review` skill is the owner's and stays.
- Each apply that is not a dry run records in the state the source and the agent folders it linked. The next apply removes, from every recorded folder that is no agent's folder any more, the links shaped as above that point into the recorded or the current source, and from an agent's folder those that point into a recorded source the config no longer names. It touches nothing else in such a folder and never deletes the folder. Every recorded folder it would remove links from gets the guards of an agent folder, whether it is still an agent's or not: when it leads out of the home folder, or it or the folder above it is a link, it is skipped and reported. Nothing is retired when the skills phase is refused, and the recorded layout holds only the agents whose skills were linked, not a blocked one. On a machine whose state records no layout yet, nothing is cleaned this way. aqt-rig does not record each skill link: a link named like a skill that points at that skill in the recorded source counts as its own, as it does in a current agent folder.
- Skill links follow the one linking rule (see `aqt-rig apply`). An agent folder that is itself a link, for example to a whole skills folder of an old checkout, gets nothing linked into it, and the run fails for that agent until the owner removes the link.

The manifest of copied skills (`sync.manifest`) stays a JSON file, since a tool writes it.

## Coding agents

`agents(m, options)` is the one place a repo declares what its coding agents get: their instructions, subagents, skills, MCP servers, model gateway and settings. It is a small TypeScript library built into aqt-rig, which a module imports as `"aqt-rig/agents"`, so a release of aqt-rig fixes it in every repo, and the pin makes every machine run the same copy. Every repo holds its code in `.rig/lib/agents/`, one file per agent under `adapters/`, which shows the paths and keys each agent gets.

```ts
// modules/agents.ts
import { env, type Machine } from "aqt-rig";
import { agents } from "aqt-rig/agents";

export function codingAgents(m: Machine) {
  agents(m, {
    instructions: "common/agents/AGENTS.md",
    for: { claude: { settings: { model: "opus" } }, codex: {}, opencode: { skills: false } },
    skills: { exclude: ["drafts-*"], requires: { "pdf-tools": "pdftotext" } },
    mcp: { docs: { url: "https://mcp.example.com/docs", token: env.DOCS_TOKEN } },
  });
}
```

Each agent is an `Adapter` record of the places it reads. `agents()` puts each `for` entry over its adapter (`{ ...adapter, ...entry }`) and makes only core calls, each agent's together. A part the adapter leaves undefined is skipped; only a part the entry asks for on that agent, `skills` without a `skillsDir` or `settings` without a `settingsFile`, fails the build.

- `for` names the agents to set up, and nothing is linked or written for any other. An entry's `skills: { only, exclude }` narrows the shared skills for that agent, and the top-level `skills: { exclude, requires }` applies to every agent. `settings` sets keys of the agent's settings file, and disjoint keys merge with an `m.json` of the repo's own on that file. Claude's `settings` are typed from Claude Code's settings schema on SchemaStore, and Codex's from the config schema Codex publishes, both in `.rig/lib/agents/settings.ts`. They are shallow, the top-level keys and one level below them, and they only suggest: an editor offers their keys and options, and tsc refuses no key and no value there, since an app reads more than its schema lists. OpenCode's `settings`, and those of an agent aqt-rig does not know, take any keys.
- `subagents`, a folder of the repo, is linked as the subagents folder of each agent that has one.
- `mcp` takes servers by name, each a `url` and an optional `token`, an `env.NAME`. The token goes only into `~/.config/mcp-tokens/token-<name>`, which each agent reads from there. Codex runs its token helper with `cmd.exe` on Windows, which cannot run it, so a Windows profile that gives Codex a server with a token fails the build.
- `gateway: { anthropic, openai, key }` sends each agent's model requests through a gateway such as LiteLLM. It writes only the gateway's address and the key the owner gives as a secret value, and never copies, stores or moves an agent's subscription login.
- OpenCode's `format` is `v2` by default, with MCP servers under `mcp.servers.<name>`; `for: { opencode: { format: "v1" } }` puts them under `mcp.<name>`.

A repo changes what the library does in three steps, least invasive first:

1. An option on one agent replaces that field of its adapter or turns a part off: `for: { claude: { instructionsFile: "~/work/CLAUDE.md" }, opencode: { skills: false, mcp: false } }`. An entry takes every field of an `Adapter`, `mcp` and `gateway` included, so it may also spread a shipped adapter and change what it needs: `import { opencode } from "aqt-rig/agents/adapters/opencode"` and `for: { opencode: { ...opencode, instructionsFile: "~/oc/AGENTS.md" } }`.
2. An agent aqt-rig does not know is an entry with its own fields: `for: { cursor: { instructionsFile: "~/.cursor/AGENTS.md", skillsDir: "~/.cursor/skills" } }`. One without `instructionsFile` fails the build.
3. `aqt-rig add agents` copies the library into the repo (see `aqt-rig add <module>`), which then owns it, and `aqt-rig add --update` brings a copy the repo left as it was up to a later release.

`"aqt-rig/<path>"` resolves to the file itself, with `.ts` added, or the `index.ts` of the folder, as tsc finds it, and the build serves it from inside aqt-rig, as it serves the helper (see The helper file). A call the library makes names the line of the repo that called `agents()`. The example's `tsconfig.json` maps `"aqt-rig/*"` to `./.rig/lib/*`; when a repo imports from `aqt-rig/` and its `tsconfig.json` maps no `"aqt-rig/*"`, `validate` names the file and the path to add, on standard error.

## `aqt-rig new`

Writes the example config repository from `examples/config-repo` into `<dir>`, or into the folder `init <git-url>` would clone into, and runs `git init` there on the `sync.branch` of its `rig.yaml`. It refuses a folder that exists and is not empty, before it asks anything. It commits nothing: the first commit and the remote are the owner's, and `init` takes over from there. Until the owner adds a remote, the repo is local only, and `sync` keeps it that way without complaint.

It asks these questions at a terminal, in this order, each one only when its flag is not given and the earlier answers make it matter. Each has a default, and pressing Enter through all of them writes a repo that validates and applies:

| Question | Flag | Default | Asked when |
|---|---|---|---|
| Which coding agents get the instructions and the shared skills | `--agents claude,codex,opencode` | `claude,codex` | always |
| A pre-push hook that refuses a push whose rig.ts does not build | `--pre-push=true\|false` | `true` | always |
| A GitHub Actions workflow that checks the config | `--workflow` | no | this aqt-rig is a release |
| Where to install the aqt-rig agent skill | `--skill local\|global\|none` | `local` | always |

Without a terminal no question is asked and the flags and defaults decide; `--yes` does the same at a terminal. The form is drawn with `huh`, which draws its menu even when standard input is not a terminal, so `new` checks for a terminal itself, as every other question does.

What each answer writes:

- Every answer writes into the example. `new` then runs the `rig.ts` it wrote once and writes `.rig/aqt-rig.ts`, so the new repo validates and applies at once.
- The example's `.env.schema` declares the values its rig.ts reads, each set by a default or by `.env.local`. Where shared secrets come from is the owner's choice in that file (see Values).
- The agents are the entries of `for` in `modules/agents.ts`, each as `{}`. That module calls `agents()` from `"aqt-rig/agents"` (see Coding agents), and each profile calls the module, which links each agent's instructions and its shared skills in the folder its adapter names. No agent leaves `for` empty, so no skill is linked and no agent is set up.
- The pre-push hook is `hooks: {pre-push: true}` in `rig.yaml`, which the example has; `false` writes `pre-push: false`.
- A release of `aqt-rig` pins itself: `rig.yaml` gets `rig: "<version>"` at its end, as `aqt-rig pin` writes it (see The pinned release). A dev build pins nothing, and the example in this repository pins nothing either.
- The workflow is `.github/workflows/aqt-rig.yml`, which runs on every push and pull request on `ubuntu-latest`. It downloads the release of the aqt-rig that ran `new`, `aqt-rig_<version>_linux_amd64.tar.gz` from the GitHub release `v<version>`, checks it against the release's `checksums.txt`, and, with `AQT_RIG_REPO` naming the checkout, runs `aqt-rig tools --install-tools auto`, `aqt-rig validate` and `mise exec -- tsc --noEmit` after `jdx/mise-action` installed the repo's `mise.toml`. `tools` downloads the Varlock this aqt-rig pins, so `validate` checks the values, a sensitive one outside a file's content included, and Varlock writes the types `tsc` checks. Without it both would pass a secret in a step's `env`. Both actions are pinned to full commit SHAs, with the release tag in a comment, as this repo's own workflows pin them. A rig.ts that does not parse or throws fails `validate`, and so the job. `validate` comes before `tsc`, since it writes `.rig/aqt-rig.ts` and the source types for `tsc`. A build that is not a release, such as `dev` or a version with a suffix, has no release to download, so `new` does not offer the workflow and refuses `--workflow`.
- The skill choice defaults to `local`, which writes the embedded `aqt-rig` agent skill into `common/agents/skills/aqt-rig/SKILL.md` in the new repo so sync and apply carry it to every machine. `global` installs it into `~/.claude/skills/aqt-rig` and `~/.agents/skills/aqt-rig` after writing the repo. `none` installs no skill.

It ends with the commands to type next, which work from any folder: `aqt-rig apply --dry-run --repo <dir>`, which shows what would change on this machine, and `aqt-rig init --repo <dir>`, which sets the machine up, remembers the repo and turns the timer on. When `--home` or `$AQT_RIG_HOME` chose the home, both add `--home <home>`, so they reach that home from the same shell, and when it is not the user's own, `init` on Linux adds `--no-timer` (see `aqt-rig timer on|off`). The commands are for PowerShell on Windows, which a line under them says, and for POSIX sh elsewhere. A path with anything but ASCII letters, digits and `-_./:` (and backslash on Windows) is printed in single quotes. Inside them, sh gets each `'` as `'\''`, and PowerShell gets each of `'`, `’`, `‘`, `‚` and `‛` doubled, since it ends a single-quoted string at any of them. So `$`, `[`, spaces and quotes reach the command as written. A path with a line break cannot be copied that way, since the output indents the line after it, so `new` then prints no command and says to type them by hand. A last line says the first commit is the owner's and a remote is optional.

## `aqt-rig init`

Clones the repo when a URL is given and the folder is missing, otherwise uses the checkout that exists. Writes `machine.yaml`, prepares values, runs `apply`, turns the timer on unless `--no-timer`. Without a URL the repo comes from the rule in Which repo a command works on, so `init` in a new repo's folder sets the machine up from it and remembers it.

`init` downloads the tools the repo needs and this machine lacks (see Values for how they are found and where they go): Varlock when the repo has an `.env.schema`, and Node when the commit the checkout is on has an extension, `extensions/<name>/index.ts`, extensions are not `off` in `machine.yaml`, and neither a `node` on the tool path that runs `.ts` files without a flag nor aqt-rig's own Node is there (see Extensions). `--install-tools ask` (the default) asks once at a terminal, naming the tools and their total download size. A tool with no download for this OS and architecture, such as Varlock on Windows on arm64, is a warning line before that question, which offers only the tools it can download. `auto` downloads without a prompt, even without a terminal, and `never` skips the download. `ask` without a terminal skips it too. A declined or failed download is one warning line, and `init` goes on to apply, where the files that need values wait. Steps in the repo may still install their own tools, such as a `sops` or an `op` that `.env.schema` runs. Declining the prompt does not stop the rest of the machine setup.

- `init` writes `repo` and `profile` in `machine.yaml` and keeps the id and the report URL there. An assigned profile is applied without being saved, so `profile` keeps what it held for that checkout. On another checkout it is left empty, since the profile it held belongs to the old one (see Which repo a command works on).
- `--id <id>`, `--report-url <url>` and `--report-token-file <path>` enroll the machine in a fleet. `init` writes the id and the URL to `machine.yaml` and copies the token file into `report.token` with mode 600, under the run lock and before it clones or applies, so its own report already goes out. When another run holds the lock, `init` writes nothing and sends no report. A flag left out keeps what `machine.yaml` has. An id or a URL that `machine.yaml` would refuse is wrong usage. `--report-token-file` alone leaves `machine.yaml` as it is and writes `report.token`. A hub's install script runs `init` with these flags and writes none of aqt-rig's files itself, so a machine that already has a checkout keeps it.
- Without `--profile` it takes the profile Profile assignment picks: an assigned one, else the one the machine already remembers, and only falls back to the `default` for its OS on a machine that has neither. When the repo has no `default` for this OS, `init` at a terminal lets the owner pick one of the profiles for this OS from a list. Without a terminal, or when no profile is for this OS, it fails with a message that names `rig.ts`, the file the profiles are written in, lists every profile with its OS, and names both fixes: `aqt-rig init --profile <name>`, or adding the OS under `default` in that file. When no profile is for this OS, neither fix works, so the message keeps the list and says to add a profile for the OS under `profiles` in that file instead. Cancelling the list stops `init` before it saves a profile, and the message says that nothing was applied. A clone or a build that ran before it stays. `apply` and `sync` fail with the same message when they need the default, and `status` shows it.
- A repo with no profile at all fails with a message that says to add one under `profiles` in that file.
- `--profile` without a name is wrong usage: the message says it needs a name and lists the repo's profiles with their OS. When the repo cannot be found or read, its own error is the message. A value that is one of `init`'s own flags, such as `--profile --home ~/x`, is a flag the parser took as the name, so `init` refuses it as wrong usage before it does anything, names the flag, and lists nothing. Any other value is a name, also one that starts with `-`.
- Changing the profile removes the links the old profile made. `aqt-rig` records every link it creates or replaces, and keeps a recorded link on the record only while it points at its recorded source. `apply` removes a recorded link the profile no longer asks for. A link both profiles make stays, and so does a link `aqt-rig` did not make. A link it finds already in place, pointing at its source, is recorded like one it made.
- An unknown profile stops `init` before it writes `repo` and `profile` to `machine.yaml`.
- At a terminal, the clone may ask for a passphrase, a host key or a login. Without one, it never waits.
- On a checkout whose pin this release does not meet (see The pinned release), `init` stops right after the clone, before it builds rig.ts, applies or turns the timer on, and exits 3. The clone stays, so the owner installs the pinned release and runs `init` again.
- `init` replaces everything in the way without asking, at a terminal and without one, as a yes to `apply`'s question would: real files and folders move aside, and links are removed. A machine that a script sets up then gets every link.
- `init` reports on the checkout it set up after its apply and the timer, like `apply` (see Report), also when it failed, so a hub sees a machine from its enrollment on. The event is `init`.
- A failed step does not stop `init` from turning the timer on, since the hourly sync retries it. `init` then exits 1.
- A second `init` changes no file: `machine.yaml` is rewritten only when it differs, and the timer is registered again with the same definition.

## `aqt-rig tools`

Downloads the tools the repo needs and this machine lacks, by `init`'s rule and with its `--install-tools` choices, into the state folder of the home it runs with, so files render on a new machine, or a repo can be tried in a sandbox, before `init`. It applies nothing, writes no `machine.yaml`, leaves the timer alone, and changes nothing in the repo. Besides the downloads, it leaves only the run lock, which it holds while it decides and downloads, and an empty `<state folder>/extensions`, where it asks a `node` for its version as extensions do. It reads that commit only through the folder's own `.git`, a folder or a file that names the git dir, never through a checkout around it or one that variables such as `GIT_COMMON_DIR` point at. It finds the commit by the exact name of HEAD's branch, and it fetches no object a partial clone left out (`GIT_NO_LAZY_FETCH`, which git 2.44 and later honour). A checkout whose commit git cannot read fails `tools`, and `init` with it, since the commit decides whether extensions need Node. Examples are a branch whose commit object is missing, an invalid `.git`, or a treeless partial clone. A folder without its own `.git`, even inside another checkout, and a branch with no commit yet have no extensions. What keeps it from asking a `node` for its version, such as a file where `<state folder>/extensions` goes, fails it too, instead of counting as a missing Node. With nothing to download it says so and exits 0. A tool still missing afterwards, because `never`, a declined question, `ask` without a terminal, a failed download or no download for this platform left it out, is the warning line `init` prints, and `tools` exits 1, so a script can tell that the tools are not there.

## The undo store

`aqt-rig` remembers, for everything it writes, what was there before, so that deleting a line from rig.ts undoes what the line did. One rule decides every write and every give-back.

- A **store** is a place `aqt-rig` reads and writes as a whole: a generated file (`file:~/.npmrc`) or a link (`link:~/.zshrc`). An **address** is one thing in a store: a leaf of a file written key by key, the whole content of a text file, the link itself. A **value** is what an address holds, or nothing.
- For each address it manages, `aqt-rig` keeps a **record** with two values: `before`, what the address held before `aqt-rig` first changed it, and `base`, what `aqt-rig` last wrote there or found there already as the profile wanted. `before` is set once and never replaced while the record lives.
- The plan gives each address the profile declares on this machine its wanted value, after every `m.when` is decided.

### The one rule

For each address that has a record or a wanted value, with the value it holds read just before:

Declared, the profile wants a value there:

- It holds the wanted value: nothing is written. Without a record one is made with `before` and `base` both the value found, so giving it back changes nothing. With a record, `base` becomes the wanted value.
- It has a record and holds `base`: the wanted value is written.
- It has no record and holds nothing: the wanted value is written, and the record's `before` is nothing.
- It has no record and holds another value: the value is **in the way**. It is kept and reported, unless the owner said yes to the one question or `--overwrite` names the store: then the record's `before` is the value found, and the wanted value is written.
- It has a record, holds another value than `base` and the wanted value, and the profile still wants `base`: an app changed a value `aqt-rig` owns. It is kept and reported as changed outside `aqt-rig`. `--overwrite` writes the wanted value.
- It has a record, holds another value than `base` and the wanted value, and the profile wants something new: both changed. The app's value is kept and reported as a conflict. `--overwrite` writes the wanted value, and `before` stays what it was.

**Released**, a record exists and the profile declares nothing there any more, because the line was removed, its `m.when` no longer holds, or the machine took another profile:

- It holds `base`: `aqt-rig` gives back. It writes `before`, or removes the address when `before` is nothing, and drops the record. When `before` is what it holds, there is nothing to give back, and the record is dropped.
- It holds `before` and not `base`: a give-back that was cut off after its write. The record is dropped and nothing is reported as changed.
- It holds another value: someone changed it since `aqt-rig` wrote it. It is kept as it is, the record is dropped, and it is reported as kept, changed since `aqt-rig` wrote it.

A record whose `before` equals its `base` says `aqt-rig` changed nothing there: it found the value already as wanted, or a run was cut off after the record was saved and before the write. Another value found there with another wanted value is in the way, not a conflict, so a yes is enough, and the write then takes the value found as `before`. An `--overwrite` of a value changed outside `aqt-rig` does the same. Released, such a record is dropped, the value stays, and nothing is reported as changed.

**Waiting**: an address whose wanted value or `m.when` cannot be decided, because a value of the machine is missing or invalid, is left exactly as it is, record included. It is neither written nor given back. A file with a part that waits waits whole.

**Never touched**: an address with no record and no wanted value is the app's. It is never written, removed, recorded or reported.

### Yes and overwrite

A yes to the one question replaces only a value that then becomes `before`, so a yes loses nothing, and covers each address only while it holds what the question saw. `--overwrite <file>` names one store and may replace a value nothing keeps: the app's value in a conflict, or one changed outside `aqt-rig`. There is no blanket yes. An unattended run, such as sync's or the timer's, never answers the question, and still gives back.

### What makes it safe

1. `before` is saved before the first write. A store is saved in three steps: the records with `before` and with `pending`, the value each address is about to be written with, then the store, then `base`, which clears `pending`. A run cut off between any two of them converges on the next run and never replaces `before`. An address that holds its `pending` value is read as if that value were `base`, so a run cut off after its write and before `base` is saved still gives back `before` when the line is removed before any other run, and still takes a new wanted value as a write over its own. `pending` lasts one run: the next run clears it whatever the address holds, so a value someone puts there later is never taken for `aqt-rig`'s own write.
2. `apply` compares again. Right before a store is written, the addresses the run will write are read again, and when one changed since it was read for the decision, nothing of that store is written and its records are put back as they were. An app's change to another key of the same file does not stop the write. The store is decided again on the next run.
3. A failure is local. A store that cannot be read, such as a file that does not parse, is not decided. A record file that cannot be read fails the run with its path, and its file is left as it is; the files of every other record file are still decided and given back. A store that cannot be written, or whose records cannot be saved, changes nothing, and its records are put back as they were; its line fails, says it was not applied, and names what failed. Every other store is still decided, and the failed one is retried on the next run.
4. Records hold real values, secrets included, because giving back needs them. They live in `records/` in the state folder, one file per store, with mode 600, written through a temporary file that is renamed into place. No value of a record reaches the output of a command, `status --json`, `why` or a report: the output names stores, addresses and reasons.
5. The run is idempotent. A second run with nothing changed writes nothing and reports only what still stands: a value kept, a value waited for.

### Files and links in the store

- A file written key by key is a store, and each leaf the profile sets or set is an address, named by its path. A file written whole, by `m.text`, `m.ini` or `m.gitconfig`, is a store with one address, its content, compared with CRLF read as LF. A record file remembers the target and format it was written for, and one written for another target or format counts as none. A record file `aqt-rig` cannot read counts as none too, which is safe: without a record no value a file holds is replaced without a yes.
- Shapes: an object that holds anything at a leaf's path, or a value of the app's on the way to it, is in the way, and no yes and no `--overwrite` removes it; the line says to clear it by hand. An empty object may be replaced. A leaf the profile set before may be removed in the same run to make room, since give-backs are decided first.
- A record keeps each value with its kind and as the file wrote it, so a value given back is the value that was there: a TOML date stays a date, `1.0` and `inf` stay floats, and a large integer keeps every digit. Text keeps its bytes, so a text file comes back byte for byte, with its line endings and bytes that are not UTF-8; line endings are read as one only to compare.
- A file written key by key that is given back keeps the keys it still holds. The file itself has a record too: whether it existed before `aqt-rig` first wrote it, made with the first records of the file and never changed while they last. A file `aqt-rig` created is removed when every key it wrote is given back and nothing else is in it, no key and no comment of anyone's. A file that existed before, or that holds anything else, stays. A text file whose content is given back to nothing, because `aqt-rig` created it, is removed. The line `apply` prints for a file it removes says so.
- A target that does not exist, because the owner deleted the file, is created from what the profile wants, whatever the records say: it is decided as with `--overwrite`, and each record keeps its `before`. Only a target that does not exist counts as gone: a generated file whose target cannot be looked at, such as one in a folder that cannot be read, fails for this run, and its records stay.
- A link is a store with one address: where the link points, or what else is there. A link `aqt-rig` recorded is a record. A dead link and a link into this repo are replaced without a question with `before` nothing, also when one already points where the profile wants, so removing the line removes the link. A real file or folder in the way moves to `<path>.pre-aqt-rig` on a yes, as before; the record of the link names where it went, and that copy is the link's `before`. A later yes for a file an app put in place of the link keeps that `before`: the app's file moves aside to the next free path, which the output names, and stays there. A file whose folder was moved aside keeps its first folder the same way when a second one is moved. As for any store, that record is saved before the move, with the path the copy moves to, so a run cut off after the move still moves the copy back when the line is removed. A link's record is dropped only when the link is released or its copy moved back: a link that fails to update or to be removed, or that something is still in the way of, keeps its record exactly as it was, its source included, so removing its line later still moves the copy back.
- A link that is released and still points where `aqt-rig` put it is removed. Anything else at its path, a link that points elsewhere included, is the owner's and stays. A copy that was moved aside is then given back by one rule, which a file's folder follows too. First the way to the target and to the copy must be the one the copy was moved along: no folder between the home folder and the copy is a link now, and the target is one `apply` acts on (see rig.yaml). Otherwise nothing seen through it decides anything: nothing moves, the record stays, and the path fails with a line that says to move the copy back by hand. Only then:
  - The target is taken by something of the owner's, or a folder on its way is a file: nothing moves back, the record goes, and the run says the copy stays where it is, naming it.
  - The target is free and the copy is there: the copy moves back, and the record goes once it is back. A copy that is now a link does not move back: the record stays and the path fails with the same line.
  - The target is free and the copy is known to be gone: the record goes, and the run says the copy is gone.
  - Anything cannot be looked at, the target, the copy or a folder on the way to either, with an error other than "does not exist": the path fails for this run and the record stays.
- A target holds one store at a time. When the profile declares it as another kind, a link where a file was, a file where a link was, or a file of another format, the record of the old kind is settled first, as a release, against what is at the target before the one question and before anything of the new kind is made there. A give-back of one kind never runs against what the other kind made. When the old record cannot be settled, because its give-back failed or the file it gives back cannot be read, the target gets nothing of the new kind in that run, its line fails, and the next run tries again.
- A step is not a store. It runs when its check fails, and a step with an `undo` is undone when it is no longer declared (see Steps).

## `aqt-rig apply`

Makes this machine match the checkout as it is. No git.

- `apply` checks the pin first. When the working tree's `rig.yaml` pins a release this `aqt-rig` does not meet (see The pinned release), `apply` and `apply --dry-run` print why and how to install a release the pin allows, and exit 3. They refuse before rig.ts runs, so nothing changes: no file, link or step, no hook, no `.rig/aqt-rig.ts` and no saved result.
- Order: the calls of the profile in exactly the order rig.ts made them, and a step runs when its check fails, whatever happened to the calls before it. Skill links come after the calls, and which skill an agent gets is decided then. The one question covers what was in the way of a skill link when it was asked, and a skill link that only the calls made possible keeps what is in its way. A file is written at the place of its first part.
- What is in the way of a link or a file is asked about once, after the conditions are decided and before the first change, at a terminal (see below).
- Varlock loads the values once, before the first call, when a call of the profile reads one: in a condition, in a file's content or in a step's `env`. A profile that reads none runs no Varlock. At a terminal the question for missing values comes there, before the one question. A fact of the machine, such as `m.home`, needs no Varlock. A `varlock` that a step installs, and a value a step writes into `.env.local`, take effect at the next `apply`; this is rare, since `init` and `aqt-rig tools` download Varlock before the first `apply`.
- `m.when`: every condition is decided once, when the values are loaded, before the first call and before the one question. A call whose conditions all hold is applied, and only such a call is in the one question. One whose condition does not hold is skipped, and a dry run lists it as skipped with the condition; a link `apply` made for it on an earlier run is removed, as for a link the profile no longer declares. One whose condition cannot be decided, because the value is missing or invalid here or Varlock cannot run, waits like a file that waits for values, and a link `apply` made for it stays; so does a file with a part that waits. A condition on an optional value that this machine leaves unset does not hold, so a machine never waits for a value it may leave out; `env.NAME.or(fallback).is(value)` compares the fallback instead.
- A profile declares a link target once. A second `m.link` for the same target is a build problem that names both lines (see The plan loader). Several file calls on one target are one file with several parts.
- Steps: a step runs when its check fails, and a dry run says in words why it would run: `~/.local/bin/timeout is not a link`, `git is not on the tool path`, `base/install.sh changed since the step last succeeded`, `the check exited 1`. `unchanged(path)` passes while the content hash of the file or folder `path` in the working tree equals the one aqt-rig saved when the step last succeeded, so a step whose check is `unchanged` runs on the first apply and after each change. An undo that succeeds forgets the saved hash with the record, so the step runs again once it is declared again. A step gets the values its `env` names in its environment (see Steps), and a dry run prints its command as written with those names. A value of the machine that cannot be decided makes the step wait.
- A value Varlock reports as sensitive goes only into a file's content. A step whose `env` takes one fails with `env.NAME is sensitive, so it may go only into a file's content`, before its check runs. A condition of `m.when` that reads one fails the calls inside it the same way, before the value is compared and before anything is changed, also where it reads it as the fallback of `or`. In a file it is hidden: the file shows no value in output, and its records are marked (see `aqt-rig diff`). A sensitive value is never printed.
- Files: a file's parts are its file calls that hold on this machine, in the order rig.ts made them, with every value of the machine filled in. Each file is a store of the undo store (see The undo store), and its addresses are decided by the one rule.
  - A file written key by key, `m.json` or `m.toml` (see Files from an object), folds its parts into the leaves it wants: objects merge key by key, and a later part's leaf replaces an earlier one's. Each leaf is an address. The app's keys are never touched.
  - An INI or git config file folds its parts the same way, and is then one address, its content written from the folded object, as a text file is.
  - A text file, `m.text`, is one address, its content: a later part replaces an earlier one.
  - A file with kept values is written for its other addresses in the same run. It counts as differing from what the profile wants, and its line names the kept leaves, three and then how many more.
  - A file that is given back, because its last part is gone, no part of it holds here any more, or the machine took another profile, is decided the same way with nothing wanted, and its line says what was given back and why: `the line that set it is gone`, `its m.when no longer holds`, `the machine took another profile`.
  - A live file written key by key that does not parse is kept as it is and reported with the parser's message, unless its records are marked or its parts use a sensitive value: a parser's message may quote the file, so such a file is reported only as not parsing. It is not decided, and the failure is recorded and retried on the next run.
  - A live file or a record file that cannot be read, for example for lack of permission, is kept as it is and reported with the reason. The failure is recorded and retried on the next run.
  - A file is written to its target in the home folder, through a temporary file beside it that is renamed into place, so a write that is cut off leaves the old file whole. A file that is replaced keeps its mode, so a generated script stays executable; a new file gets mode 600. A file that replaces a link gets mode 600 too, plus the owner's execute bit of the file the link reached, so a linked script still runs and a value the file now holds never takes the mode of a readable repo file.
  - What is at the target decides the live version. A real file is the live file. A link `aqt-rig` recorded there is a link of the old kind, settled before the file (see The undo store). A link into this repo that `aqt-rig` did not record, such as one into the `out/` folder that earlier versions rendered into, holds the live version while it points into the repo: the file replaces the link with that content and the rules above. A dead link counts as no file. A file the profile no longer declares leaves any link at its target alone, a dead one or one into this repo included, and its records go. A link to somewhere else or a folder is in the way, under the same rule and the same one question as links.
  - A link to a file somewhere else, such as into another checkout's `out/` folder that an app edited through the link, holds the live version too once someone agreed to replace it: the rules above run on the content it points to, the link becomes a real file with the result, and what it pointed to stays as it was. Right before the link is replaced, it must still be the link the run read and point to the content the run read, also when the content does not change; otherwise nothing is replaced and the next run decides it again. The temporary file is renamed over the link itself, so a write that fails or is cut off leaves the link in place; only a folder in the way, or a link to one, is cleared before the write: the folder moves to the target's path with `.pre-aqt-rig` added, and the link is removed. As for a link, a yes covers the folder or link only while it is the one the question saw, the same entry changed at the same time, so a folder a step put in its place stays in the way. The file's records name where the folder goes before it moves, and it moves only there: when something else takes that path before the move, the folder stays, the file is not written in that run, and the run fails for it. Once the file is given back, the folder is given back by the rule for a link's copy. A folder that is in the way, or a link to one, holds no live version. Until someone agrees, the line for the file says what a yes would do and whether the content would change, so a dry run tells it too. A file that waits for values keeps what is in the way until it renders, and until then it is in the way, with a yes or without, since a yes is not remembered: `apply`, its saved result, `status` and `diff` all report it as in the way, and the line `apply` prints for it names the values it waits for. A file in the way never makes sync run `apply` again, since only a terminal can give the yes.
  - `--overwrite <file>` names a file whose kept values take the profile's: a value in the way, one changed outside `aqt-rig` and a conflict. It changes the value only at a path the profile sets, and never removes a leaf at another path, so what is in the way of a leaf's shape stays and is reported.
  - Output names a file by its target, as `~/.claude/settings.json`, and `--overwrite` and `diff` take the target. A target typed without quotes reaches `aqt-rig` with `~` expanded by the shell, so the absolute path of a target under the home folder names it too. A name with `..` in it names no file, since a link on its way may lead to another one, and the message says to name the file by its target. A file's records are kept under a name made from its target alone and hold the target, so a target that comes or goes never moves another file's records, and records are never read for another target. Records kept under another target that reaches the same file, such as `~/.Foo` for `~/.foo` where names ignore case, or a path through a folder link of the owner's, are that file's records: they move to the new target with the next save, and the file is never given back under the old one. A base an earlier version stored is not read: a file with no record is decided by the rule for addresses without one, which replaces nothing without a yes.
- Links and skill links follow one rule. Where a link should go, a link `aqt-rig` recorded, a dead link and a link into this repo are replaced. Anything else there is in the way: a link to somewhere else, such as into an old dotfiles checkout, a real file or a real folder. It is reported with what it is and, for a link, where it points. At a terminal `apply` asks one question per run that lists everything in the way, naming every real file and folder a yes moves, and every key of a file and every text file whose value is in the way, saying that its old value is kept and comes back when the line is removed. It names exactly what the rule takes on a yes, of the calls that hold and the files that render here: a value with no record that differs from what the profile wants, and a value under a record whose `before` equals its `base` that both the app and the profile changed since, and the yes covers each only while it holds the value the question saw. It leaves out what a yes cannot change, such as a link to a file that does not parse, and the values of a file `--overwrite` names, which takes the profile's values without a question. On yes it replaces all of it: a link is removed without touching what it points to, and a real file or folder moves aside, so a yes deletes nothing. A real file or folder moves to its path with `.pre-aqt-rig` added; a skill moves into a folder beside the agent's skills folder, such as `~/.claude/skills.pre-aqt-rig/review`, because a copy inside the skills folder would load as a second skill. When that path is taken, `-2`, `-3` and so on are added. The output says where they went. A yes covers only the paths the question named, and each only while it holds what the question saw: a path the question did not name, and a path where something else is by the time `apply` gets there, stays in the way, for a skill link as for any other. A real file or folder that a step put in place of the one the question named is something else, also when it is of the same kind, and so is one changed since the question. A replacement whose source is missing when `apply` gets to the link, also because a step before it moved the source, removes nothing, and the new link is made beside what is in the way before that is moved, so a link that cannot be made leaves it in place. Without a terminal nothing in the way is replaced. A link counts as dead only when what it points to does not exist, also because a folder on its way is now a file; one `aqt-rig` cannot follow, for lack of permission, is in the way. An interrupt during the question replaces nothing. Something in the way never counts as failed, so a step after it still runs and a dry run exits 0.
- On Windows a link to a folder, a skill link included, is a junction, which every account may make. A link to a file is a symbolic link with a path relative to its folder, as on Linux and macOS. Windows reads that path from the folder as it is reached, through symbolic links but not through junctions, so aqt-rig writes and reads it the same way, also below a junctioned folder such as `~/.config`. Windows makes one only for an account with Developer Mode on or with admin rights. Without either, that link fails, and its line says how to turn Developer Mode on. A folder link an earlier version made as a symbolic link stays as it is, since it points at its source. A junction reaches only a local drive, so a folder source on a network share, spelled `\\server\share`, on a mapped network drive or reached through a link that leads to a share, gets no link: its line fails and says to keep the repo on a local drive, and whatever is at the link's path stays, a dry run included. The limit holds for folder links only; a file link stays a symbolic link. Junctions count as links everywhere aqt-rig looks for one, and aqt-rig follows them like links wherever it resolves a path: when it compares folders, when it checks that a link source stays in the repo, when it decides whether the hooks folder is inside the git folder, and when it compares where a link points with the source it recorded, so a link an earlier version recorded through a junction to the checkout stays aqt-rig's.
- Skill links are never recorded. A link in an agent's skills folder that points into the repo's shared skills, or a dead link into a skills folder `aqt-rig` links into, is removed once the agent no longer gets that skill. An agent's skills folder that is itself a link is left alone, nothing is linked into it, and the run fails.
- Steps run with the extended tool path (mise shims, Homebrew, WinGet links) from a terminal and from a timer alike, and with `HOME` set to the home folder. Nothing else changes for them: `USERPROFILE`, `APPDATA`, `XDG_*` and what a step installs stay this machine's. A real `apply` or `init` for a home that is not the user's own says so in one warning line before the first call; a dry run does not.
- In an unattended run, such as sync's, a check is stopped after 2 minutes and a step after 30 minutes, and the step fails. Stopping one ends every process it started too: its process group on Linux and macOS, its job object on Windows. That holds also when the step itself has exited and a process it started still holds its output. A step whose check was stopped does not run. At a terminal both run until they end or someone stops them.
- A failed step is reported and retried on the next run.
- A generated file that waits for values (see Values) is a warning, not a failure: it does not change the exit code, it is saved as waiting with the last result, and sync runs `apply` again while files wait.
- A dry run says, for each address it would give back, why, in words: `the line that set it is gone`, `its m.when no longer holds` or `the machine took another profile`, and never a value.
- A run that did not fail ends with `this machine matches the checkout`, and names what keeps it from that: `except what is in the way: ~/.editorconfig`, `except what waits for values: ~/.npmrc`, and the files that keep values of their own, leaves or an edit of an app, as in `except 2 files that keep values of their own: ~/.npmrc, ~/.claude/settings.json`, three and then how many more.
- An interrupt (Ctrl+C, or a stop request such as SIGTERM) stops `apply` before the next call or before the skill links, and an unattended run that holds back checks for an interrupt before it links skills. The run is saved as stopped, never as a success. It saves the records of the links it made and removed before it stopped, and keeps the others as they were, so the next run picks up from there. At a terminal the first interrupt also ends a question that waits for an answer, and a second interrupt ends `aqt-rig` at once.
- `apply` records the commit the checkout was on when it started, so a commit that arrives while it runs counts as not applied yet.
- `apply` saves when it started and what it changed with its result, so `status --json`, extensions and the report can tell what the last apply did, for a digest after a sync. A step counts when its check failed and its command started: its name, `installed` or `failed`, and how long it ran. A released step whose undo started counts too, `undone` when it succeeded or found the thing already gone, and `failed` when it did not. A step whose command never started, such as one whose check an interrupt stopped, did not run. A link counts when it was made or removed, also when a link was removed to be replaced and the new one then failed, a skill link when it was linked or unlinked in the same way, with the skill and the agent, which is left out for a folder that is no agent's any more, and a generated file when it was written to its target, even when remembering its base then failed: `created`, `updated`, `merged` (written while it keeps leaves of the app) or `overwritten` when the write changed the content, and `link-replaced` when a link became a real file with the content it pointed to, whatever the file's state, so a file that keeps the app's version as it is and replaces a link is `link-replaced`. A file that is given back counts as `gave-back` when aqt-rig gave back what was there before it and wrote nothing else, and as `removed` when aqt-rig created it and removed it again, a text file or one written key by key. A file written key by key that gives back a key while it keeps a leaf of the app counts as `merged`, even when it wrote nothing else. When a real file or folder was in the way, the change names where it moved, and a folder moved aside for a write that then failed is `set-aside`. A step whose check passes, a link in place and a file in step are no change, so a run that changes nothing saves none. Changes name absolute paths, never content, since generated files hold secrets. A dry run saves nothing.
- The changes are a digest of the last apply only, not a history: a run that changes nothing replaces the changes of the run before, and nothing else keeps them. They describe what this run did, not what its commit holds: a run that held back or failed leaves parts of the commit unapplied, and a manual apply also applies uncommitted edits. The result names the real path of the checkout when the run started, with links resolved, or none when it could not be resolved, and a status shows the changes only when its own checkout resolves to that same path, so a result without a checkout, or a checkout that does not resolve, shows none, so an apply with `--repo` elsewhere never shows in the remembered checkout's report or extensions, even through a link that later leads to the remembered checkout.
- Ends with a reminder when own skills are uncommitted: `2 own skills not committed; aqt-rig sync commits them`.

## `aqt-rig sync`

What the timer runs every hour.

0. Stop as `blocked`, touching nothing, when the checkout is not on `sync.branch`, has no upstream, has a detached HEAD, or has a merge, rebase, cherry-pick or revert in progress. A repo with no remote at all is not blocked for lack of an upstream: it is local only. Sync then commits own skills (step 1), skips steps 2 to 4, applies under the rule of step 5, says the repo is local only, and ends `ok`. A repo that has a remote while `sync.branch` has no upstream is still `blocked`, so adding a remote without `git push -u` stops sync until the upstream is set.
1. Commit changed files under `sync.commit`, one commit per skill. A skill is a folder directly under a `sync.commit` folder that holds a regular file `SKILL.md` in the working tree or in HEAD, so deleting a whole skill still syncs. Every other changed file under a `sync.commit` folder counts as outside skills: a file directly in it, or one in a folder without `SKILL.md`, such as a cache or a skill that is half created. A skill is skipped and listed as waiting when it is in the manifest, when anything of it is staged (committing would overwrite the staged version), when a `.git` is anywhere inside it, or when it changed within the quiet period. Git commits a folder with a `.git` of its own, such as a skill someone cloned, as a submodule entry without its files, so no other machine would get them; the skill waits until the `.git` is removed. Quiet time counts files and folders, so a fresh deletion waits too; a deleted skill folder is dated by the nearest folder above it. The commit is limited to the skill's folder, so other staged files stay out. It is unsigned, and the owner's hooks run. When the commit fails, the folder is unstaged again, so the next run does not take it for the owner's staging. An interrupt lets a commit that has started run to its end, since git stopped while it holds the index lock leaves the lock behind, and stops the run before the next skill. Before the branch has its first commit, step 1 commits nothing and names the skills it would have committed: the first commit is the owner's.

   Step 1 also commits the repo files a link marks with `sync: true` (see Files that travel both ways), one commit per target: the file, or every file of a folder a link names, with the message `chore(files): sync <path> from <machine>`. The marks are read from what rig.ts builds when sync starts; a rig.ts that does not build marks nothing. A marked file waits under the guards of a skill: it changed within the quiet period, anything of it is staged, or, for a folder, a `.git` is inside it. Before the first commit nothing is committed. `status` counts a marked file that waits apart from the files of own skills, with its own words.
2. Fetch the upstream's remote, with prompts disabled and a timeout. Any failed fetch is recorded as `offline` with git's message, and the run exits 0, unless an interrupt stopped it.
3. Behind only: fast-forward. Ahead and behind: test the merge with `git merge-tree --write-tree`, which does not touch the working tree. On a clean test, build the merge commit from that result with `git commit-tree` and fast-forward to it. `sync` never opens a merge in the working tree, so a run cut off half-way cannot leave one behind. A conflict (`merge-tree` exit 1) is recorded as `conflict` with its files. Any refusal from git, for example a local file in the way of an incoming one or `merge-tree` refusing unrelated histories, is recorded as `blocked` with git's message; an ignored local file counts as in the way too (`--no-overwrite-ignore`), so git never overwrites it; a refusal while another git command holds the index is `error`, because the next run gets past it. The fast-forward never stashes (`--no-autostash`). Git does not refuse one case: a new file that is staged inside a folder the update turns into a file or a link is dropped from the index and the working tree. So before the fast-forward, sync itself stops as `blocked` on a staged file inside such a folder. Both leave the tree untouched and exit 3.

   Before it moves the checkout, sync reads `rig.yaml` from the commit it would move to: the upstream for a fast-forward, the tested merge's tree before it builds the merge commit, or HEAD when the checkout does not move, which also covers a checkout the owner updated by hand. A repo without a remote reads HEAD, and the working tree before the first commit. When that `rig.yaml` pins a release this `aqt-rig` does not meet (see The pinned release), sync stops as `blocked` with the code `rig-version` and a message that names both releases, or the minimum and this release, and saves the pin it held for: the checkout stays where it is, the commits of step 1 stay local and unpushed, nothing is applied, and the timer's due upgrade waits. It exits 3, and the next run tries again, so a machine catches up once its owner installs a release the pin allows. When the working tree's `rig.yaml` does not load at the start and pins a release this one does not meet, sync stops the same way rather than as `config-invalid`. A dry run says the same and holds the same.
4. Push only when the difference between the remote branch and the local one touches nothing but own skills and the repo files a link marks with `sync: true`, as step 1 read the marks. Step 4 reads `rig.yaml` again after step 3, so an incoming change to `sync.commit` or `sync.manifest` already decides this push. A skill is copied when the manifest lists it in the working tree or in the commit the checkout is on after step 3. A folder is a skill when it holds `SKILL.md` in the working tree, in the remote branch or in the commit sync would push, so a commit that adds files to a folder without `SKILL.md` holds the push like any other file outside own skills. Trees are compared with renames split into a deletion and an addition, not commit logs, because a log lists no files for a merge commit. The push sends that exact commit to the upstream's branch on the upstream's remote, and no tags, whatever `push.followTags` says. Otherwise report how many commits wait for the owner's own push and which files outside own skills hold them. A push that fails is recorded as `push-failed`, never as `ok`, and the run goes on to step 5.
5. Run `apply`, with the profile chosen only now (see Profile assignment), since `machines.yaml` and the profiles may change with the update, when the commit the checkout is on differs from the one the last `apply` recorded, the last `apply` failed or stopped, the last unattended `apply` had to hold back, or files waited for values after the last `apply`, since a value added to `.env.local` or a `varlock` installed since then makes no commit. An unattended `apply` writes no file and runs no step while any of its inputs is not what HEAD holds (see Held back). It still links skills, reports what it held back, and applies on a later run once its inputs are what HEAD holds. It runs rig.ts first, and a rig.ts that does not build stops it (see Running rig.ts). When there is nothing to apply, a rig.ts that did not build at sync's start still ends the run as a config that is not valid.

The timer's sync, which passes the hidden flag `--scheduled`, runs `upgrade` afterwards when one is due: none ran on this machine, or the last one started at least `upgrade.every` ago, which is a day for `daily` and seven days for `weekly`. An upgrade run by hand counts. After a run in which a package manager failed, for example offline, the next one is due a day later. Both periods are shortened by five minutes, or by half of `sync.every` when that is less: the timer fires on a fixed beat, and an upgrade saves its start a few seconds after its firing, more or fewer than the last time, so without the allowance a firing a few seconds short of the period would wait a whole interval and every later upgrade would start that much later. Half an interval at most means an upgrade never runs more than half an interval early. The upgrade runs whatever state the sync ended in, but not after a sync that found the lock held, one that could not read or save the state, or one that was interrupted. It does not run on a machine whose release does not meet the pin (see The pinned release), even when the sync stopped before it read the pin. Any other sync, at a terminal or from an agent, never upgrades. The upgrade keeps its own lock, limits and saved result, and when another upgrade holds its lock, the sync leaves it out without a line. Its lines go to the sync's output and to `sync.log`. A failed upgrade shows there and in `status`, and does not change the sync's exit code.

Any failure nobody planned for, such as git being busy with another command, is saved as `error` with the message and the code `unexpected`. A config that does not load, `machines.yaml` included, so that `apply` could not run, is `error` with the code `config-invalid`, and a chosen profile the repo does not declare is `error` with `profile-unknown`. So is an interrupted run, whatever its step made of the failure, with the code `unfinished`: a run that was stopped is never `ok`, `offline`, `conflict`, `blocked` or `push-failed`. The saved state never stays at `ok` after a run that did not finish: a run saves `error` ("has not finished") as soon as it holds the lock, and replaces it with its result at the end. An `apply` that stops with an error also replaces the last apply result. Every change to the saved state holds `state.lock` in the state folder while it reads and writes, so a sync and an upgrade that save at the same time never undo each other.

Git never waits for anyone: no terminal prompt, an empty `GIT_ASKPASS` (which also skips `core.askPass` and `SSH_ASKPASS`), `GCM_INTERACTIVE=never`, and a timeout on every call. When the ssh command git would use is OpenSSH's `ssh`, whether default, `core.sshCommand`, `GIT_SSH_COMMAND` or `GIT_SSH`, sync keeps it and its arguments and adds `-o BatchMode=yes`; another program, such as plink, runs as configured and the timeout stops it. Credential helpers run as configured. The commands aqt-rig gives paths clear `GIT_LITERAL_PATHSPECS`, `GIT_GLOB_PATHSPECS`, `GIT_NOGLOB_PATHSPECS` and `GIT_ICASE_PATHSPECS`, which would make git read a path such as `:(literal).env.local` as a file of that name and match nothing.

One run at a time, through an OS lock (`sync.lock` in the state folder) that is released when the process ends. A run that finds it held says so and exits 0.

`--dry-run` takes no lock and saves nothing. It fetches, unless the repo is local only, then prints what it would commit, update, push and apply. The merge test writes its objects to a temporary folder, not the checkout. Instead of git's refusal it predicts a block from incoming files that have local changes or are ignored local files, and it does not test the skills it would commit against the merge. It judges the push by the `rig.yaml` it started with. It also says whether an upgrade is due, and runs none. `--no-push` does everything except the push.

Each run that is not a dry run appends its lines to `sync.log` in the state folder, which moves to `sync.log.1` past one megabyte.

Exit codes: `ok` and `offline` 0, `conflict` and `blocked` 3, the hold for the pin included, `push-failed`, `error` and a failed `apply` step 1.

The run lock, `init`, links, steps, `upgrade` and the timer are not part of the Python model.

## `aqt-rig status`

Reads local state, never fetches, exits 0 whenever it can read. When no profile can be chosen, such as an assigned one the repo does not declare, `machine` shows the profile `machine.yaml` remembers and `files` says why.

```
$ aqt-rig status
machine   pc (profile win, windows)
repo      ~/.dotfiles on main, 2 commits not pushed (all skills, the next sync pushes them)
sync      never ran here
waiting   12 files in skills copied from other repos, 4 files outside skills
          sync never commits these, commit them yourself
apply     ok, 2 days ago
files     all generated files hold what the profile wants
skills    40 linked into ~/.claude/skills, 40 into ~/.agents/skills
          not linked: atlas (command atlas not on PATH)
upgrade   never ran here
timer     off: aqt-rig timer on --repo C:\Users\me\.dotfiles
logs      ~/.local/state/aqt-rig/sync.log
```

On a pinned repo, an `aqt-rig` line below `machine` shows this release and the pin this machine has to meet (see The pinned release), and when it does not meet it how to install a release that does, as `aqt-rig   0.6.0, and the repo pins 0.7.0, so sync and apply hold back`.

`waiting` is worked out from the working tree at the time `status` runs, with the same rules as step 1 of `sync`. A changed file in a folder without `SKILL.md` counts as outside skills there too. `repo` compares with the remote as of the last fetch. A repo with no remote shows `local only, no remote` there, which is no problem: `sync` ends `ok` on it, and `health` has no finding for it. Before the first commit, `waiting` adds a line that sync commits nothing until the owner makes it. `upgrade` is the last run that was not a dry run: when, how many tools changed, and which managers failed or were skipped. `timer` asks the scheduler: `on` when the sync job is loaded, `outdated` when it is loaded but its files on disk differ from what `aqt-rig timer on` would write now, `off` when the scheduler says it is not, `unknown` with the reason when the scheduler cannot be asked, and `unknown` with no reason and no lingering when there is no scheduler to ask, such as a Linux without `systemctl` on the tool path. "Not loaded" is the exit code each scheduler gives for that: 3 or 4 from `systemctl is-active`, and 1 from `schtasks /Query`, which also uses 1 for other failures. `launchctl print` documents no such code, so any exit code other than 0 counts as not loaded there. `outdated` compares the files, not what the scheduler loaded from them, and covers the binary path, the home folder, the repo and `sync.every`. When the path of the running binary is unknown, or `rig.yaml` cannot be read, nothing is compared and a loaded job is `on`. On Linux, `timer` also says whether lingering is on for the account `aqt-rig` runs as, which is whether `/var/lib/systemd/linger/<user>` exists. When it is off, the line adds `runs only while you are logged in; to run it at boot: sudo loginctl enable-linger <user>`. `off` and `outdated` name the command that fixes them, `aqt-rig timer on --repo <repo>` for the repo `status` shows, with `--home <home>` and quoting as in `new`'s commands, or say to type it by hand when a path holds a line break. On Linux, a home that is not the user's own gets `systemd runs no timer for a home that is not your own` instead, and no lingering advice.

`files` names the generated files that wait for values on a line of their own, `N wait for values`, apart from those that differ from what the profile wants. A file written key by key differs while `apply` would write or remove one of its leaves, or keeps one of the app's. Only the second gets the hint that `aqt-rig diff` shows how, since what a file that waits wants is not known yet.

A list of names in the text of `status` and `apply`, such as skills that are not linked, and the files that hold `sync`'s push show three names and then how many more, so one line never grows with the repo. `--json` lists every name.

A `report` line shows only when the last report failed: when, and why. An `extension` line shows when `machine.yaml` turns extensions off, and when an extension failed in its last run: its name, the command it followed, when, and why; with several, their names.

Intervals are `sync.every`, and they are measured in time, from the first failed push, from the first held push and from the last `ok` (or the first run, when none was ok), so a timer that stopped running counts too. A held push stops this machine from sharing its skills until the owner pushes; `sync.held_since` says since when. The held push counts from the first run of a series whose push was held. A run that ends `ok` or `push-failed` with nothing held ends the series. A run that ends in any other state with nothing held leaves the series as it is, even when it got past the push step.

`--json`: `schema_version`, snake_case keys, absolute paths, full commit hashes, a closed `sync.state` (`ok`, `offline`, `conflict`, `blocked`, `push-failed`, `error`, `never`), a closed `timer.state` (`on`, `outdated`, `off`, `unknown`), `timer.linger` on Linux only, `last_ok_at`, `last_attempt_at`, `push_failing_since` and `held_since`, `repo.local_only` (true when the repo has no remote, so sync neither fetches nor pushes), `machine.id` (empty when `machine.yaml` sets none), a closed `machine.profile_source` (`assigned`, `remembered`, `default`, or empty when no profile was chosen), `machine.aqt_rig_version` (what `--version` prints), `machine.aqt_rig_pin` (the pin this machine has to meet, as `rig:` writes it, such as `0.6.0` or `>=0.6.0`, empty when the repo pins none) and a closed `machine.aqt_rig_pin_verdict` (`unpinned`, `matches`, `mismatch`, `satisfied`, `too-old`, `dev`; see The pinned release), apply and upgrade results, `apply.started_at`, `apply.held_back_since` (the first apply of the current series of applies that held back, or null) and `apply.changes` (what the last apply changed, when it applied this checkout: `steps`, `links`, `skills` and `files`, each list left out when empty; see `aqt-rig apply`), `apply.in_the_way` (the absolute paths of links, skill links and generated files the last apply left in the way, which only a person at a terminal replaces), `apply.undo_waiting` (the names of the steps whose undo an apply run by sync left for `aqt-rig apply` run by hand, and that no apply has decided since; see Steps), `report` (`at`, the time of the last report attempt or null, and `error`, empty when it arrived), `extensions` (`commit`, the commit whose extensions are installed or empty, `failed`, each extension that failed in its last run with `name`, `event`, `error` and `at`, and `off`, true when `machine.yaml` turns extensions off), skill counts per agent, a structured `reason` (`code`, `message`, `files`), and a `hint` meant for people only. No shell commands inside JSON. The Go types in `internal/status` are the schema, and a test fails when a key changes. The same test writes them as a JSON Schema (see Report). `schema_version` follows the rule in JSON output. It became 3 when sync began to commit the repo files links mark with `sync: true`: an entry of `sync.committed` holds `file` instead of `skill` for such a file, `waiting.own_skills_ready` lists such files beside own skills, and `waiting.marked_files_quiet`, `waiting.marked_files_staged` and `waiting.marked_files_nested_repo` count those that wait, apart from own skills. It became 4 when `waiting.does_not_parse` went away with file calls that start from a repo file, and a waiting file's `why` no longer takes `does-not-parse`. It became 5 when an entry of `apply.changes.steps` could hold the outcome `undone`. It is 6 since `sync.reason.code` may be `rig-version` and `health` may hold `rig-version-held`, for a pin this `aqt-rig` is not. It became 7 when `skills.agents[].name` and `apply.changes.skills[].agent` named a skills folder by its path, such as `~/.claude/skills`, where they named an agent. It is 8 since `machine.aqt_rig_pin_verdict` may be `satisfied` or `too-old`, for a minimum pin, and `machine.aqt_rig_pin` may hold one, such as `>=0.6.0`.

`health` is aqt-rig's own verdict on the machine, worked out from the rest of the document when `status` collects it, so a hub may show it without understanding anything else in the document. `verdict` is `ok`, `attention` or `failing`: the worst severity among `findings`, and `ok` when the list is empty. `findings` lists, worst first and then in the order below, one entry per code that applies, each with a `severity`, a `code` that never changes its meaning, and a `message` for people that may change between releases and holds no hidden value and no path. `failing` means the machine does not follow its config. `attention` means it does, but something needs a person. Intervals count as described above.

- `sync-stopped` (failing): `sync.state` is `conflict`, `blocked` or `error`, except a sync that held for the pin. `rig-version-held` names that one while this `aqt-rig` does not meet the pin it held for. Once it is, `sync.hint` says that the next sync takes in what it held back.
- `rig-version-held` (failing): `machine.aqt_rig_pin_verdict` is `mismatch` or `too-old`. Sync and apply hold back until the owner installs a release the pin allows.
- `apply-failed` (failing): `apply.state` is `failed` or `error`, a config that does not load included. The message says how many things failed, and `apply.failed` lists them.
- `repo-unreadable` (failing): `repo.error` or `waiting.error` is set, such as a folder git cannot read or a `rig.yaml` that does not load.
- `skills-unreadable` (failing): `skills.error` is set.
- `file-failing` (failing): a generated file is `unreadable` or `cannot-render` in `files.differ`, such as a live file that does not parse, so the next apply fails on it. The message says how many.
- `push-failing` (attention): pushing own skills has failed for three intervals.
- `push-held` (attention): sync has held the push for three intervals while commits are still unpushed.
- `apply-held` (attention): `apply.state` is `held-back`, and the applies have held back for three intervals, counted from `apply.held_back_since`, the first apply of the series. An apply that does not hold back ends the series.
- `sync-overdue` (attention): no successful sync for three intervals.
- `in-the-way` (attention): the last apply left a link or a generated file in the way, a skill link is in the way, or an agent's skills folder links somewhere else.
- `undo-waiting` (attention): an apply of sync left the undo of a step for `aqt-rig apply` run by hand, and no apply has decided the undos since. The message says how many.
- `waiting-for-values` (attention): a generated file waits for values.
- `files-unchecked` (attention): `files.error` is set, so the status could not compare this machine's files with its config, for example because `machines.yaml` assigns a profile that does not exist or the values cannot be loaded.
- `timer-off` (attention): `timer.state` is `off`. On Linux a home that is not the user's own has no timer and still shows this.
- `timer-outdated` (attention): `timer.state` is `outdated`.
- `timer-unknown` (attention): the scheduler could not be asked. A status with no scheduler to ask, such as a container without `systemctl`, has none, and no `linger-off` either.
- `linger-off` (attention): `timer.linger` is false.
- `extension-failed` (attention): an extension failed in its last run.
- `upgrade-failed` (attention): `upgrade.state` is `failed`.
- `report-failed` (attention): the last report did not arrive.

## Report

A machine whose `machine.yaml` has `report.url` sends its status there after every `init`, `sync`, `apply` and `upgrade`, so a hub sees every machine's real state, whatever state its config is in.

```yaml
# ~/.config/aqt-rig/machine.yaml
repo: /home/me/.dotfiles
profile: lin
id: m-7f3a
report:
  url: https://hub.tailnet.example/api/report
```

- A report describes the checkout `machine.yaml` remembers, else `~/.dotfiles`. A command that works on another repo, however `--repo`, `$AQT_RIG_REPO` or the current folder named it, sends none, since its result says nothing about this machine's own config. A remembered checkout that lost its `rig.yaml` still reports, with that error. `init` describes the checkout it set up, with the profile `status` would choose there: after `init --profile X` on a machine whose id `machines.yaml` assigns another profile, that is the assigned one, which the next sync applies.
- The URL is `https`, or `http` to `localhost` or a loopback address, since the report carries a token and the machine's state. Anything else is a problem in `machine.yaml`, which stops every command that reads the file (see Profile assignment). No report goes out until it is fixed, since the URL is in that file.
- The body is what `status --json` prints, exactly those bytes, newline included, collected the way `aqt-rig status` collects it: a config that does not load is an error in the part it concerns, and the profile is the one the run used, or the one `machine.yaml` remembers when none could be chosen.
- When the status cannot be collected, for example because the saved state cannot be read, the body says who sends it and why instead, so the hub still learns that the machine is broken: `{"schema_version": 6, "machine": {"id": "m-7f3a", "aqt_rig_version": "0.3.0"}, "error": "<why>"}`, indented as `status --json` is. It has no other key, and `error` tells it apart from a status. It arrives like any other report.
- Every release ships `report.schema.json`, a JSON Schema (draft 2020-12) of both bodies, listed in `checksums.txt`, for a hub that is not written in TypeScript. A test generates it from the Go types in `internal/status`, as it does the `Status` type, and the file is `docs/report.schema.json` in the repository. Its definitions carry the names of the Go types, so a program that generates types from it gets those names. It fixes `schema_version` to the version it describes, lists every closed set as an `enum`, and allows keys it does not name in a status, by the rule in JSON output: a status a newer aqt-rig sends still fits until `schema_version` changes. The other body fits with exactly its three keys, so no body fits both.
- `POST`, with `Content-Type: application/json`, `Authorization: Bearer <token>` when `report.token` exists, `X-Aqt-Rig-Event: init`, `sync`, `apply` or `upgrade`, `X-Aqt-Rig-Source: scheduled` for the timer's sync (`--scheduled`) and `manual` otherwise, and `User-Agent: aqt-rig/<version>`.
- It is sent last, after the run saved its result and released its run lock, and after the extensions ran (see Extensions), so it carries their failures. A sync that also upgraded sends one report, for `sync`, after the upgrade. A dry run sends none, and neither does a run that stopped because another run held its lock.
- 10 seconds, no retries and no redirects: the next run reports again. Any answer other than 2xx fails. Collecting the status gets a minute before that: a program it runs that takes longer, such as a scheduler that does not answer, is ended, and the part it concerns says so.
- The time and the error, or none, are saved in the state under `report` and never change the command's exit code. A failure prints one line, `report   failed: <reason>`, which sync also writes to `sync.log`.

## Extensions

A repo adds behaviour on machines with extensions: programs that run after every `sync`, `apply` and `upgrade` and observe how it ended. An extension cannot change a run: its exit code changes nothing, and it gets no way to stop or alter what aqt-rig does.

```
extensions/<name>/index.ts   an extension; <name> is [a-z0-9][a-z0-9-]*
extensions/<other>/          any other folder, such as extensions/lib/, holds helpers extensions import
```

```ts
// extensions/changelog/index.ts
import { readEvent } from "../../.rig/aqt-rig.ts";

const { event, status } = await readEvent();
if (event === "upgrade") {
  for (const m of status.upgrade.managers ?? []) for (const c of m.changed ?? []) console.log(`${m.manager} ${c.tool} ${c.from} -> ${c.to}`);
}
```

`.rig/aqt-rig.ts` gives `type Event = "sync" | "apply" | "upgrade"`, the `Status` type of what `status --json` prints, and `readEvent()`, which reads the status from standard input and the event from `AQT_RIG_EVENT`. `Status` is generated from the Go types in `internal/status`: their fields and json names, a closed string type as the union of its constants, a pointer, slice or map as `| null`, since Go writes an empty one as `null`, and an `omitempty` field as optional. A test fails when the committed type and the generated one differ. The `tsconfig.json` that `new` writes includes `extensions/**/*.ts`, so `tsc --noEmit` checks extensions too.

- Checkout: extensions belong to the checkout a report describes (see Report): the one `machine.yaml` remembers. A command that works on another repo neither installs nor runs any, since a machine has one install. A remembered checkout that lost its `rig.yaml` installs nothing and runs what is installed. So does a checkout folder without its own `.git`, even inside another checkout, or whose branch has no commit yet. The commit is read as `tools` reads it (see `aqt-rig tools`), and a commit git cannot read, such as one whose object is missing, is an extension failure that leaves the previous install whole and running.
- Install: after every run that is not a dry run, when the commit the checkout is on differs from the installed one, aqt-rig installs that commit's `extensions/` tree, read from git objects and never from the working tree, into a new folder `~/.local/state/aqt-rig/extensions/<commit>-<n>/`, with a fresh `.rig/aqt-rig.ts` beside it. The install keeps the repo's layout, `extensions/<name>/index.ts` and `.rig/aqt-rig.ts`, so relative imports resolve as in an editor. It records the commit in the state. It writes a temporary folder and renames it into place, then records it, then removes older installs, so a run that is cut off leaves the previous install whole. A commit without `extensions/` removes the install. An install holding another aqt-rig's helper is installed again. An entry that is not a file, such as a link or a submodule, fails the install, and the previous install runs.
- Node: extensions run with the first `node` on the extended tool path, the one steps get, when it runs `.ts` files, and otherwise with aqt-rig's own Node, which `init` and `tools` download (see `aqt-rig init` and Values). Before the first extension of a run, it runs `node --version` once, in `<state folder>/extensions`, which holds the installs, with the environment extensions get and mise's auto-install off (`MISE_AUTO_INSTALL` and `MISE_NOT_FOUND_AUTO_INSTALL` set to `false`), so a version manager's shim answers as it does for the installs and installs nothing. `init` asks the same way before there is an install, so a node that a version manager pins only in the checkout does not count. A version file inside one extension's folder is not consulted by that check. Node runs a `.ts` file without a flag from 22.18.0 on Node 22 and from 23.6.0 on Node 23, so when `node` is missing, its `--version` fails, or it is older than those, the extensions run with aqt-rig's own Node when it answers `--version` the same way. Without that either, every extension fails with one reason that names the minimum and what was found, and, where aqt-rig has a Node to download for this OS and architecture, how to get aqt-rig's own: `extensions need node 22.18 or later (23.6 or later on node 23) on the tool path; found none; aqt-rig tools downloads one for this checkout`, or `...; found v20.11.0 at /usr/local/bin/node; aqt-rig tools downloads one for this checkout`. aqt-rig's own Node is not put on the extensions' `PATH`.
- Sync applies only when step 5 says so, so after a sync that did not apply, the status still holds the last apply's `apply.changes`. An extension tells a new apply by `apply.at`.
- Run: before the report, aqt-rig runs each installed extension in name order. A sync the timer started that also upgraded runs them twice, for `sync` and then for `upgrade`, so an extension that waits for `upgrade` sees every upgrade. It runs `node --disable-warning=ExperimentalWarning index.ts` in the extension's installed folder, with the status JSON on standard input, collected as `status` collects it after the run, with the minute a report's collecting gets; the environment of `aqt-rig` with `AQT_RIG_EVENT` set to the event, `DOTFILES` to the repo, `HOME` to the home folder and `PATH` to the extended tool path; its output on aqt-rig's; and a 2 minute limit that ends its whole process tree.
- Extensions run in every state: after a blocked sync, a config that does not load, and uncommitted config edits, since the installed copy does not depend on the working tree. A dry run, a run that found another run's lock held, and a machine whose release does not meet the pin (see The pinned release) run none, and the last installs none either.
- At a terminal an interrupt (Ctrl+C, or a stop request such as SIGTERM) stops the extensions, so Ctrl+C never waits out their limit. It ends the whole tree of the extension that runs, and no extension starts after it, for any event of the run. An interrupt that came before the extensions also installs nothing, and none of those already installed starts. The extension it stopped fails with `stopped by an interrupt`, and each one that did not start with `interrupted before it started`. The report still goes out and carries them. Without a terminal an interrupt does not reach the extensions: those of an interrupted run install and run as after any other run, each within its limit, and see how it ended.
- One run at a time installs and runs extensions, under `~/.local/state/aqt-rig/extensions.lock`, so no run removes an install that another run's extension is running from. A run holds it until its report is sent, so the report carries its own extensions' failures. A run that finds it held skips the extensions, says so in one line, and still reports. It is a lock of its own because extensions run after the run lock is released, so an extension may start an `aqt-rig` command; that command runs no extensions and never takes this lock.
- `extensions: off` in `machine.yaml` turns them off on this machine: nothing installs or runs, and `status` says so. `on` is the default when the key is not written; an empty value is a problem, and so is any key written twice, any anchor, alias or merge key, or a second YAML document in `machine.yaml`, so each setting is read as it is written. Any problem in `machine.yaml` stops the command before an extension runs (see Profile assignment), so a typo never turns them back on.
- An `aqt-rig` started with `AQT_RIG_EVENT` set, as from an extension, installs and runs no extensions; its report still goes out.
- A failed extension prints one line, `extension <name> failed after <event>: <reason>`, and is saved in the state with the event, the reason and the time. Each run saves the failures of that run in place of the last, so an extension that runs without failing clears its failure. When Node ends on its own, the reason is the exit code and the last line Node printed that is not indented, a lone `}` or its version. Node prints an error's stack, its properties, such as `code`, and its cause indented below its message and closes the properties with `}`, so for an error, uncaught or logged, that is its message, and otherwise what the extension printed last.

## `aqt-rig validate`

Reads the whole config and reports every problem it finds, so an owner or an agent can run it after editing the config. It runs no install check and no scheduler; the only programs it starts are `varlock`, the child that runs rig.ts, and `git` in a checkout, to find inputs git ignores. It writes `.rig/aqt-rig.ts`, the two files of the value types beside it (see Types) and `.rig/lib/`, and nothing else, and takes no run lock.

- It reads `rig.yaml`, what rig.ts builds, and every profile. A repo that declares no profile has that problem, on `rig.ts`. A folder without `rig.yaml` is no repo, and `validate` fails as every command does (see Which repo a command works on).
- Each problem is one line, `file:line: message`, with the file as a slash path relative to the repo. A problem about a whole file, such as one that does not parse, has no line, and the error of a rig.ts that does not build keeps its own lines. Lines are sorted by file and line.
- It reports unknown keys; a key in `rig.yaml` that belongs in rig.ts; a `default` that names a missing profile or a profile for another OS; every problem The plan loader lists; a value rig.ts uses that `.env.schema` does not declare for the profile, on the line of the call; a value Varlock reports as sensitive for a profile that a call puts outside a file's content, in a step's `env` or a condition of `m.when`, on the line of the call, once per call and value with the profiles, such as `base/rig.ts:12: env.NPM_TOKEN is sensitive, so it may go only into a file's content; profiles lin, mac put it there`, which holds also where tsc never ran; the problems of the `m.skills` calls (see Skills); a `machines.yaml` that does not parse, an id in it that is not valid or written twice, an entry that names no profile, or an entry that names a profile the repo does not declare, such as `machines.yaml:3: m-91bc: no profile is called devbx; did you mean devbox?`, checked against the profiles rig.ts builds.
- In a git checkout, it reports each file at or under an input of any profile's plan, its `.env.<profile>` included, that is on disk, that HEAD does not hold, and that git ignores and does not track (see Held back), one line per file, with the rule: `.env.schema: ignored by .gitignore:2 (.env.*) and not in HEAD, so no other machine gets it, and an unattended run here holds back until it is committed or removed`. Such a file holds back every unattended run on this machine. Two cases are a `.env.schema` that a rule such as `.env.*` ignores, and a build output that a folder's own `.gitignore` ignores inside an `unchanged()` folder. A tracked file that matches an ignore rule, a file HEAD holds that the index no longer does, and an empty ignored folder are no problem, since none holds a run back. It also reports each file of a machine's own values, `.env.local` and the `.env.<profile>.local` of any profile, that is on disk and that git does not ignore, tracked or not, since a commit would take it to the remote: `.env.lin.local: .env.lin.local holds this machine's values and git does not ignore it, so a commit could take them to the remote; add .env.*.local to .gitignore`. A repo made by an older `new` ignores only `.env.local`.
- An unknown key or name close to a known one adds `did you mean <name>?`. Close is an edit distance, counting an insertion, a deletion, a substitution or a swap of two neighbours as one, of at most a quarter of the name's length and at least 1.
- With a `.env.schema` and `varlock` on the tool path, it runs `varlock load` once in the repo for each profile, as `apply` does on a machine of that profile, and reports a schema Varlock cannot load, on the file a message under `errors.root` names (see Values) or else on `.env.schema`, and each value that breaks its type, on the line that sets it in the first of `.env.<profile>.local`, `.env.<profile>` and `.env.local` that has one with a value, since an empty one sets nothing, else the line of `.env.schema` that declares it. So a value one profile's file sets is checked though no machine at hand applies that profile. The message is Varlock's for a public value and only that it is invalid for a sensitive one. A required value that is unset is no problem, since `.env.schema` declares each machine's own values too. Nor is a value that a function, such as `exec()` of a password manager or a plugin's, gave none of here, or a value made of such a one, since the function may fail only on this machine. That holds unless Varlock's message says the call fails on every machine: a reference to a name the schema does not have, the wrong number of arguments, as in `fallback(verbose)`, key-value arguments where the function takes none, or an argument of a built-in function that has to be written out and is not, or is out of range, such as a negative length. An unknown function is no problem, since a plugin's function is unknown wherever the plugin did not load. The names Varlock returns for a profile are the ones declared for it, so a name only one profile's file adds is not declared for another. Without `varlock`, or with a mise shim for `varlock` that has no version for the repo's folder, it says on standard error that the values went unchecked, and checks the rest. The message adds `aqt-rig tools downloads one for this checkout` when `tools` would download it: the repo has `.env.schema` and aqt-rig has a Varlock download for this OS and architecture. For the shim it also says that pinning a version with mise works. Neither is a problem, so a repo fresh from `new` validates on such a machine. `apply` still warns about the shim. Without `.env.schema`, no name is declared and Varlock does not run.
- When a file of the repo imports from `aqt-rig/` and the repo's `tsconfig.json` maps no `"aqt-rig/*"`, it names the file and the path to add, in one line on standard error. That is no problem, since only `tsc` needs the path. A repo without `tsconfig.json` gets no such line, since it does not use `tsc`.
- `lib/modules.json` (see `aqt-rig add <module>`) that does not parse is a problem. So is a module it lists whose `path` is no folder of the repo, is missing, or lies behind a link or a junction, and one whose `requires` is not one release or is later than the release `rig:` names, exact or as a minimum, since a machine on that release could not build the copy. Without `rig:` nothing limits `requires`. A copy that is edited or behind (see `aqt-rig outdated`) is one line on standard error each, and no problem.
- A `rig:` that is not one release or a minimum is a `rig.yaml` problem on its line. A good pin this `aqt-rig` does not meet is no problem in the config: `validate` passes and says in one line on standard error that this machine differs from the pin, and a dev build says that it applies anyway.
- Exit codes: 0 without a problem, 1 with one or more, 2 for wrong usage.
- `--json` prints a JSON list of problems, each with `file`, `line` (0 for a whole file) and `message`, and `[]` when there is none.

## `aqt-rig profiles`

Lists the profiles rig.ts declares, one line each with its OS, then the default profile of each OS. It builds rig.ts as `validate` does, takes no run lock and starts no program but the child that runs rig.ts, so a hub can fill its list of profiles by running the binary. A config that does not build prints its problems as `validate` does and exits 1; with `--json` they are the result's `problems`. With `--json` the result is `{"profiles": [{"name": "lin", "os": "linux"}], "default": {"linux": "lin"}}`.

## `aqt-rig diff`

Shows how generated files differ from what the profile wants. On a checkout whose pin this release does not meet it refuses as `apply` does and exits 3 (see The pinned release). A file no part of which holds on this machine, which `apply` skips, is no difference, here and in `status`. A file that waits for values names them and shows no diff, since what it wants is not known yet; it counts as a difference for `--exit-code`, since its target does not hold the rendering. A file with something in the way at its target reports that instead, whether or not it waits for values. A file that does not parse says so with the parser's message, or without it where `apply` leaves it out (see `aqt-rig apply`).

A file written key by key is decided and edited as `apply` does it, so a file `apply` cannot write is one whose parts cannot render in `diff` too, whether it exists or not. It is shown leaf by leaf: each leaf it would write or remove, with what the profile wants and what the file holds, and each leaf it keeps, with what the profile wants, what the file holds and why it is kept: changed by an app, a conflict, the file's own value in the way, which a yes or `--overwrite` replaces, or a shape in the way, which the owner clears by hand. Each leaf or text file an apply would give back is listed with why, and with no value, since what it gives back is a value of the records. A file the profile no longer declares that an apply would give back is listed too. A leaf whose value is sensitive shows neither value, and neither does any leaf of a file whose records are marked. A file written whole, a text, INI or git config file, shows a unified diff of the file against what the profile wants, and no diff at all when a part of it uses a sensitive value or its records are marked. The records of a target hold one mark for the whole file. It is set when a run is about to write a value that comes from a secret into the file, and it is saved with the records before that write, so a run that is cut off never leaves the value in a file without the mark. When that write fails, a mark the run set is taken back. A secret that is not written sets none: one the file already holds, or one whose leaf is kept as the app's. The mark belongs to the target, so it holds when the target changes from one call to another, such as from `m.text` to `m.json`. It goes only when `apply` finds the file gone or removes it, also the mark of a file no line declares any more. Nothing else clears it: not a public value written over the leaf, not a give-back, not the removal of the line, not `--overwrite`. `aqt-rig` cannot tell when a file no longer holds a value it once wrote there, since an app can copy or move the value anywhere in the file. So a file that once got a secret from `aqt-rig` shows no values in `diff` for as long as it exists, also after the secret's line is gone. Exits 0, or 3 with `--exit-code` when something differs.

## `aqt-rig why <path>`

Says which line of rig.ts declared a path in the home folder, for the profile this machine uses. It runs rig.ts, as `apply --dry-run` does, and changes nothing. The path may be written as `~/.gitconfig`, as an absolute path, or relative to the current folder.

- For a link: the call that made it, as `file:line:column`, the calls that led to it from the profile, innermost first, the plugin that made it, when one did, its source, and the conditions of `m.when` it holds under.
- For a file: each part, in order, with its call, the calls that led to it and its conditions, and each leaf the part sets, as a key path such as `env.GIT_AUTHOR_EMAIL`, with where its value comes from: a literal, `env.NAME` or a fact such as `m.home`, and whether this machine has the value. A literal is shown as written. A public value of the machine is shown when this machine has it. A sensitive value is never shown, only whether this machine has one. Varlock runs once when a part uses a value.
- For each leaf of a file, and for a text file's content: whether `aqt-rig` wrote it, found it already as the profile wants, or does not hold it yet, from the records. A file written whole, an INI, git config or text file, is held as one: every leaf is `not-yet` while the file renders otherwise than `aqt-rig` last wrote it, such as after a leaf was added to rig.ts or while an update waits. Never what was there before.
- A step that names the path in its check is listed too.
- `--json` prints the same as one object: `path`, `profile`, and `declared`, a list of calls with `id`, `kind`, `at`, `via`, `plugin` for a call a plugin made, `when` and, for a file, `leaves`, each with `key`, `source` (`literal`, `env` or `fact`), `name`, `value` when it may be shown, `available`, `fallback` when the value is unset here and `value` is its `.or()` fallback, and `held`: `wrote`, `found` or `not-yet`.
- A path no call declares says so and exits 1, with the closest target the profile declares as `did you mean`.


## `aqt-rig pin [--min] [<version>]`

Writes `rig: "<version>"` into `rig.yaml`, so every machine applies the repo with that release (see The pinned release). With `--min` it writes `rig: ">=<version>"` instead, so that release and every later one apply it. Without a version it pins the release it is, which a dev build refuses as wrong usage, as it does a version that is not one release, such as `v0.6.1`.

- It changes only the `rig:` line, keeping its comment, or adds one at the end. It reads the result back first, and refuses when anything else would change, such as for a `rig:` written over more than its own line or a `rig.yaml` written as one flow mapping. The owner writes those.
- Before it writes, it asks for the release's `checksums.txt` at `https://github.com/Aquitano/aqt-rig/releases/download/v<version>/checksums.txt`, over HTTPS only as a download is, also after a redirect. A version without a release fails with exit 1 and writes nothing.
- A `rig.yaml` that already says exactly that pin is left as it is, without asking GitHub.
- `--dry-run` says what it would change and writes nothing.
- It commits nothing.

## `aqt-rig add <module>`

Copies a module of the library built into aqt-rig, such as `agents`, into the repo at `lib/<module>/`, for an owner who wants to change it freely or keep it as it is, and records the copy in `lib/modules.json`. It refuses a module the library does not have and a `lib/<module>` that is already there, and names `aqt-rig add --update <module>` for the latter.

- Each file is copied with the bytes aqt-rig ships, with no header, so two machines that copy one release write the same files. Where the copy came from lives only in `lib/modules.json`.
- It rewrites only module specifiers of `"aqt-rig/<module>"` and `"aqt-rig/<module>/..."`, which esbuild finds by the syntax of each file as a build reads it: in an `import`, an `export ... from` and an `import()` of a string or a template literal without `${}`. An `import type` or `export type ... from` is rewritten too: esbuild drops it before it resolves anything, so add blanks its `type` keyword in the text esbuild reads. It does so in the `.ts`, `.mts`, `.js` and `.mjs` files a link may name, to relative paths of the copy, such as `"../lib/agents/index.ts"`. The copy keeps importing `"aqt-rig"` for the helper.
- Before it writes anything it checks every path it would write: `lib/<module>`, `lib/modules.json` and each file it would rewrite. A link or a junction on the way, or a file it would rewrite that a link leads to, refuses the whole add. It writes through the repo folder and follows no link out of it, and copies the module before it rewrites an import. When a write fails partway, add removes the copy and writes back each import it rewrote, so the next add starts over.
- A place that still names the module after the rewrite, such as a string that is data or a computed `import()`, is left as it is and listed as `file:line`; add then exits 3, since only a person can tell whether it is an import.
- It prints each file it wrote or changed, and with `--json` lists them as `module`, `files` and `untouched`. It commits nothing.
- From then on the repo runs its own copy, and a call it makes names the copy's line. `import "aqt-rig/<module>"` still resolves to the module built into aqt-rig, for a repo without a copy.

`lib/modules.json` is committed, and add writes it the same on every machine: an object whose `modules` lists, sorted by `name`, each copy with

- `name`, the module, and `path`, the copy's folder as a slash path in the repo, such as `lib/agents`;
- `version`, the release that copied it, as the first word of `--version`, so `dev` for a dev build;
- `requires`, the lowest release whose core the module needs. Each module of the library declares it in a file of its own beside the library, `internal/rigts/libmeta/<module>.json`, raised by hand only when the module starts to use a newer core feature;
- `hash`, the SHA-256, in hex, of the files as copied: for each file below `path`, in the byte order of its slash path relative to `path`, that path, a zero byte, the length of its content in decimal, a zero byte and the content, with every CRLF read as LF, so a checkout that converts line endings does not change it.

Whether the repo edited a copy is computed each time, never stored: it is edited when the same hash over every file below `path` on disk, a file added there included, differs from `hash`. A part below `path` that is no folder and no regular file, such as a link, makes it edited.

### `aqt-rig add --update [<module>...]`

Updates the copies named, or every copy `lib/modules.json` lists when none is named, to the modules this aqt-rig ships. A name the manifest does not list fails with exit 1 before anything changes. It asks nothing.

- A copy that is current says so and changes nothing.
- A copy that is behind and not edited gets the files this aqt-rig ships, loses a file the module no longer has, and its entry gets this release's `version`, `requires` and `hash`. aqt-rig runs rig.ts before and after, as `validate` does, writes nothing else and runs no check and no command of a step, then prints, per profile, each call the update added, changed or removed, as one line with everything the call does: a link's target and source, a file part's target, format and content, a step's check and commands as written, and its conditions, and an `m.skills` call's folder and options; a changed call also shows what it was. A call is matched by what it names, such as `link ~/.claude/CLAUDE.md` or `step mise`, and the how-manieth call of that name in its profile it is, never by its line, which moves with the copy. When rig.ts did not build before the update, it says that there is no plan to compare. When it does not build after it, the update stays on disk and the run fails with exit 1 and the error, since `git restore` of the copy and `lib/modules.json` gives the copy back.
- A copy that is edited, behind or not, keeps every file: add prints a unified diff of the copy against the module this aqt-rig ships, file by file, and exits 3, since only a person can merge the two. A copy whose folder is gone diffs as empty.
- A copy of a module this aqt-rig does not ship stays as it is with a line that says so, and add exits 3.
- With `--json` the result lists each module with `name`, `path`, `copied`, `shipped` and `state`, as `outdated` gives them before the update, the `files` it wrote or removed and the `diff` of an edited one, and `plan`, a list of profiles, each with `profile` and `calls`, each with `change` (`added`, `changed` or `removed`), `call` and, for a changed one, `was`.
- It commits nothing.

## `aqt-rig outdated`

Prints one line per module `lib/modules.json` lists: its name and path, the release it was copied from, the release this aqt-rig is when it ships the module, and one state:

- `current`: not edited, and the module this aqt-rig ships has the copy's `hash`;
- `behind`: not edited, and the module this aqt-rig ships has another hash, whichever release is the later one;
- `edited`: edited, and the module this aqt-rig ships has the copy's `hash`;
- `edited-and-behind`: edited, and the module this aqt-rig ships has another hash;
- `unknown`: this aqt-rig ships no module of that name.

With `--json` the result is `{"modules": [{"name": "agents", "path": "lib/agents", "copied": "0.6.0", "shipped": "0.7.0", "state": "behind"}]}`, `shipped` empty for `unknown`. It exits 0 whatever the states, and 1 only when `lib/modules.json` cannot be read. A repo without the file lists nothing. `status` does not show copies.

## `aqt-rig skill`

The binary embeds `skills/aqt-rig/SKILL.md`, so the skill matches the installed release.

- `aqt-rig skill install --global` writes the skill into `~/.claude/skills/aqt-rig` and `~/.agents/skills/aqt-rig`, the folders Claude, Codex and OpenCode read. It needs no config repo.
- `aqt-rig skill install --local` writes the skill into `<skills.source>/aqt-rig` in the config repo (default `common/agents/skills/aqt-rig`), so sync and apply carry it to every machine like any own skill. It refuses a `skills.source` that is not one of the `sync.commit` folders, and a link or junction between the repo and the skill folder, since git stages nothing behind one.
- Without `--global` or `--local`, `skill install` asks at a terminal and refuses as wrong usage without one, or with `--json`. Passing both flags is wrong usage.
- `skill install` marks the `SKILL.md` it writes with an HTML comment after the frontmatter that carries the release version, or `dev`. Re-running updates a copy with this marker whenever the version or text differs, and says so. An existing `aqt-rig` folder, file or link that `aqt-rig` did not write stays untouched, with a warning line.
- `aqt-rig skill print` writes the embedded `SKILL.md` to standard output, or into `result.text` with `--json`, for agents that read it without installing.

## `aqt-rig upgrade`

Upgrades the managers `upgrade.managers` names, in that order. Nothing else: no casks, no winget, no apt.

| Manager | Installed versions | Outdated (`--dry-run`) | Upgrade |
|---|---|---|---|
| `mise` | `mise ls --current --json` | `mise outdated --json` | `mise upgrade --yes` |
| `brew-formulae` | `brew info --json=v2 --installed` | `brew outdated --formula --json=v2` | `brew upgrade --formula` |

- What changed is read from the installed versions before and after, never from the upgrade's own output. Each changed tool is one line with the old and the new version. For mise that is the installed, active version of each tool. For Homebrew it is the linked version of each formula.
- mise runs in the home folder `--home` names, so a project's `mise.toml` in the current folder plays no part.
- Without a terminal, as from the timer's sync, each package manager call is stopped after an hour, with every process it started, and that manager fails. At a terminal it runs until it ends. On Windows, a console without a window, which is what the scheduled task gets, is not a terminal.
- A tool is held back by pinning it where it is declared: a full version in the mise file, or `brew pin`. `mise upgrade` without `--bump` keeps each tool within the version its file asks for, and `brew upgrade` skips pinned formulae. `aqt-rig` has no hold list of its own. A dry run lists pinned formulae as pinned.
- A manager that is not on the extended tool path is skipped with a line saying so.
- A failed upgrade still records the tools that changed before it failed, and the run exits 1.
- `--dry-run` lists what is outdated, changes nothing and saves nothing.
- One run at a time, through `upgrade.lock` in the state folder.
- The result is saved in the state: the time, and per manager `ran`, `skipped` or `failed`, a message, and the changed tools.

## `aqt-rig timer on|off`

One job: `sync` every `sync.every`. It runs the absolute path of the binary that ran `timer on`, with `--home` and `--repo`, so it does not depend on `PATH`. The job is called `aqt-rig-sync`. For a home that is not the user's own, it is `aqt-rig-sync-<id>`, so it never replaces the user's job. The first `timer on` for that home picks 16 random hex digits as the id and stores them in `timer/job-id` in the home's state folder, creating the folder and the home when they are missing. It holds `timer/job-id.lock` while it reads the file and, when there is none, writes it through a temporary file, so two first `timer on` runs at once agree on one id on a file system that honours the lock and renames within a folder; a network share that ignores locks, such as Samba with `locking = no`, can let both write one. `status`, `timer on`, `timer off` and `init` read it from there, so every spelling of the folder, through a link or in another case, finds the same job, and distinct folders are unlikely to share one. Without the file the home has no job: `status` says `off` and `timer off` changes nothing. A copy of a home that keeps its state folder keeps the id too, and so shares the job. Run `aqt-rig timer off --home <home>` before deleting a home, since without its state nothing finds the job again. A job left behind is removed by hand: on Windows the task `aqt-rig-sync-<id>`, which `schtasks /Query` lists, with `schtasks /Delete /TN aqt-rig-sync-<id> /F`; on macOS the agent with that label, which `launchctl list` lists, with `launchctl bootout gui/<uid>/aqt-rig-sync-<id>`, or by logging out. Linux has no such job: there `status` and `timer off` for another home neither read the id nor ask systemd. `AQT_RIG_TIMER_NAME` replaces the `aqt-rig` part, for example for a test that must not touch the real job. On Linux, systemd loads user units only from the user's own home, so `timer on`, and `init` without `--no-timer`, refuse another home as wrong usage and say to pass `--no-timer` to `init`. Upgrades have no job of their own: the timer's sync runs `upgrade` when one is due.

- Linux: a oneshot systemd user service, started by a user timer in `~/.config/systemd/user`. The timer fires one minute after it starts and then `sync.every` after each run. The timer starts at login, or at boot with lingering, so a machine that was off catches up. Without `loginctl enable-linger`, the job runs only while the user is logged in. `aqt-rig` does not turn lingering on. Without admin rights, polkit allows `loginctl enable-linger` only from a local, active session, so `aqt-rig` would fail on exactly the headless machines that need it. When lingering is off, `init` and `timer on` print a warning with the `sudo loginctl enable-linger <user>` command, and `status` shows the same advice.
- macOS: a launchd agent in `~/Library/LaunchAgents`, loaded into the user's GUI domain with `launchctl bootstrap`. The agent has `StartInterval` and `RunAtLoad`. A loaded agent is booted out before it is loaded again, since `bootstrap` refuses one that is loaded. For a home that is not the user's own, the agent is in that home's `Library/LaunchAgents`, which launchd does not read at login, so the job lasts only until the user logs out, and `timer on` says so.
- Windows: a Task Scheduler task, registered with `schtasks /Create /XML` from a UTF-16 definition kept in the state folder. The task runs as the user with an interactive logon, so git reaches the remote with the same ssh-agent and credential manager as in a terminal. It starts `aqt-rig` through `conhost.exe --headless`, which gives it a console without a window. A console program that a task starts directly opens a window on every run. `StartWhenAvailable` runs a start the machine missed while it was off, and the battery settings are off so a laptop runs the job too. A task with an interactive logon runs only while the user is logged in.

The job keeps running the binary it was scheduled with. A new version installed in another folder, which is what mise does, runs only after `aqt-rig timer on`, so a mise install of `aqt-rig` must be pinned to a full version, or `aqt-rig upgrade` would move it away from the job. Nothing schedules the job again on its own. After a new binary path, a moved repo or a changed `sync.every`, `status` says `outdated` until `timer on` runs.

`timer on` always writes the definition and registers it, replacing a job that is loaded, so it leaves one job however often it runs. It never skips a job whose files look current, because files can match while the scheduler runs something else: an earlier `timer on` may have failed after writing one file of two, or after `systemctl daemon-reload` loaded a definition that `systemctl enable` then refused. Each `timer on` restarts the systemd timer, and on macOS loads the agent again, which runs a sync at once. `timer off` unloads the job, removes its files, and is fine when neither exists. It needs no config repo, so it also removes a job whose checkout was moved or deleted. Everything that talks to a scheduler or a package manager goes through one command runner, which the tests replace.

## Values

rig.ts names every value as `env.NAME`, and aqt-rig gets every one of them from Varlock at apply, with whether it is sensitive. The facts of the machine, such as `m.home` and `m.user`, come from aqt-rig itself.

```
.env.schema            every value: name, type, description, decorators, and maybe a default; committed
.env.local             this machine's values, in .env syntax; gitignored, and Varlock layers it over the schema
.env.<profile>         what every machine of a profile shares; committed, and it wins over .env.local
.env.<profile>.local   this machine's override of what .env.<profile> sets; gitignored
```

Every run of `varlock` that loads values or explains one gets `RIG_PROFILE` in its environment, set to the profile of the plan, whatever aqt-rig's own environment holds: the profile it applies for `apply`, `diff`, `status` and `why`, and each profile in turn for `validate`. Profiles are Varlock's environments that way, and aqt-rig adds nothing of its own to them. A schema whose header says `# @currentEnv=$RIG_PROFILE`, and which declares `RIG_PROFILE` as an item, as Varlock requires, gets what Varlock's [environments](https://varlock.dev/guides/environments/) give: it layers `.env.<profile>` and then `.env.<profile>.local` over `.env.local`, and decorators and functions can depend on the profile, such as `@required=forEnv(devbox)` for a value only the `devbox` profile needs. A machine of another profile is then not asked for it, unless one of its calls uses it, which a condition or `.or()` on that call avoids. A value a profile's file sets wins over `.env.local`, so a machine keeps its own choice in `.env.<profile>.local`, which the example's `.gitignore` ignores as `.env.*.local`. `apply` and `diff` print a `values` warning, and `validate` a problem, for such a file, or `.env.local`, that git does not ignore, with the rule to add; for one git tracks, also to run `git rm --cached` on it, which keeps the file on the machine. `apply` checks this whether or not its calls read a value, and `validate` checks `.env.local` even when no profile builds. A file is named as the disk spells it, so on a filesystem that ignores case a tracked `.env.DEV.local` is found for the profile `dev`. A profile named `local`, in any case, has no committed file, since its name is `.env.local`, this machine's own. A value that is empty in a file sets nothing, so it cannot clear one a file before it sets. A schema without `@currentEnv` reads no profile's file, as before. Varlock's value of `RIG_PROFILE` is never hidden as sensitive, since aqt-rig gave it and output names the profile anyway.

Varlock already decides the rest, and aqt-rig repeats none of it: types, sensitivity, defaults, `fallback()` and the other functions, `@import` of another schema, and plugins. The types of `.rig/aqt-rig.ts` come from `varlock codegen` on a schema of aqt-rig's own in `.rig/`, which imports `.env.schema` (see Types). So the owner's schema needs no `@generateTsTypes`, and no `varlock load` writes a file. Varlock's file also declares `process.env` and `import.meta.env` for the program tsc checks, which rig.ts cannot read: the build has neither.

Secrets, and any value every machine shares, come from wherever `.env.schema` tells Varlock to read them: one of Varlock's plugins, such as those for 1Password, Infisical or Bitwarden, or a command that `exec()` runs. For SOPS, the schema can start with `# @setValuesBulk(exec("sops -d --output-type json secrets.sops.json || echo {}"), format=json)` and a `# ---` line. Varlock fails the whole schema when a loader fails and then returns no value at all, not even those from `.env.local`, which is what the `|| echo {}` guards against. aqt-rig sets none of this up: the owner runs `sops`, `age-keygen`, `op` or the like, and Varlock gets aqt-rig's environment, except for the names below, so a credential that a plugin or a command reads from the environment reaches it.

For 1Password, Varlock's [1Password plugin](https://varlock.dev/plugins/1password/) signs in with the desktop app at a terminal or with a service-account token. The timer's runs have nobody to unlock the app, so they need the token in a form they can read unattended: in the scheduled job's environment, or in `.env.local` encrypted by Varlock with a backend that decrypts without a person (see Varlock's [local encryption guide](https://varlock.dev/guides/local-encryption/)). A token named `OP_SERVICE_ACCOUNT_TOKEN` or `OP_TOKEN` never reaches rig.ts or a tool's `--version` probe, even when the schema forgets `@internal`.

- `apply`, `diff` and `status` run `varlock load --format json-full --skip-cache` once, in the repo, and read only its JSON. `--agent` is not used, since it redacts the values themselves. Varlock's `@internal` values, including provider credentials, do not reach rig.ts.
- Every run of `varlock`, its `--version` probe included, gets `VARLOCK_TELEMETRY_DISABLED=true` and `DO_NOT_TRACK=1`. Without them Varlock reports usage and writes an anonymous id to `~/.config/varlock/config.json` on every run, which the timer would do hourly.
- Varlock's standard error is never shown. It holds Varlock's report, which shows the first characters of a sensitive value that breaks its type, the whole of a public one, the source line of a parse error, and what a failing loader printed to its own standard error; the messages under `errors.root` in the JSON quote a loader's parse error too. When Varlock prints no JSON, `status` shows only which files wait for values. `apply` and `diff` say that it could not load the schema, and say why only when Varlock never ran: the error that kept the program from starting, or, when the first line of standard error is exactly `mise ERROR No version is set for shim: varlock`, which a mise shim prints when no version is set for the folder, a fixed message of its own that says so, that `aqt-rig tools` downloads one for this checkout, where it would, and that a mise file the profile links can pin a version; no line of standard error is printed. Otherwise they give Varlock's exit status and say to run `varlock load` in the repo with `RIG_PROFILE` set to the profile, as aqt-rig runs it, to see why. When Varlock prints JSON with messages under `errors.root`, `apply`, `diff` and `validate` show none of them: a message that starts with exactly `.env.schema:`, `.env.local:`, or the name of the profile's `.env.<profile>` or `.env.<profile>.local` and a colon, such as `.env.local: Parse error: ...` for a `.env.local` that does not parse, names only that file, as in `varlock could not read .env.local; run varlock load in the repo with RIG_PROFILE=lin to see why`, and any other says that Varlock could not load the schema, with the same advice. Without `.env.schema` Varlock does not run, a call that uses a value waits, and `apply` asks for nothing, since an answer in `.env.local` would reach no call.
- A value is sensitive unless `.env.schema` marks it `@sensitive=false`, which is Varlock's default. A sensitive value never appears in output, a file that uses one shows no diff, and the records of a file one is written into are marked (see `aqt-rig diff`). It goes only into a file's content (see `aqt-rig apply`).
- Variables of `aqt-rig`'s own environment named like a value rig.ts uses are left out of Varlock's, so a terminal and the timer render the same.
- A call that uses a value waits as `needs values`, even where it gives a fallback with `.or()`, when Varlock is not on the tool path or cannot load the schema, or when the value breaks its type or is required and unset. A declared value that is optional and unset takes the fallback `.or()` gives it, and nothing else does: a name `.env.schema` does not declare, or any name in a repo without `.env.schema`, waits. A value is missing when Varlock's error for it is `Value is required but is currently empty`, the message of the one error Varlock raises for a required value without one. Any other error Varlock reports for a value makes it invalid, whether `.env.local`, a source the schema reads or the schema's default set it, and the JSON then holds no value for it either. `apply` says why in a `values` line: that a missing value is required and has none; for an invalid one, Varlock's message for a public value, and only that it is invalid for a sensitive one, since a message may quote the value. Varlock's messages for its built-in types quote no value, but a plugin's type may.
- At a terminal, and not in a dry run or an unattended one, `apply` asks for each value that is missing, or that a call needs and has none, unless `.env.local` already has a line for it, even one that sets it to nothing. It never asks for an invalid value. For a value `.env.local` has a line for, the hint says to fix that line, so no name gets a second line there. For an invalid value it says to fix it where `aqt-rig validate` names the file and line that set it, since `.env.<profile>` or `.env.<profile>.local` may win over `.env.local`. It first prints the value's description, the `Description:` line of `varlock explain NAME` and nothing else of it. Input of a sensitive value is not echoed. The answers are appended to `.env.local` (mode 600) as `NAME='value'` with `'` written as `\'`: in single quotes Varlock reads everything else as written, so a `$` or a Windows path such as `C:\Users\new` stays as typed. A value that ends in `\` or holds `\'` cannot be written that way and is refused. Varlock then runs once more. A question that is cancelled saves nothing and stops `apply`.
- `varlock` comes from `PATH` first and then from the installers' bin folders, so the version a terminal runs wins over a mise shim, which fails in a folder that pins no version. aqt-rig takes the first that answers `--version` in the repo's folder, passing over a broken program and a mise shim with no version there. When none does, aqt-rig uses its own copy. Without that, the message says `aqt-rig tools downloads one for this checkout`, with no flags, since a command copied from a run with `--repo` or `--home` would download for another checkout or into the real home's state folder. It says so only where `tools` would offer it: for a repo with `.env.schema`, on an OS and architecture with a download. Where the repo needs the tool and aqt-rig has no download of it for this OS and architecture, such as Varlock on Windows on arm64, a tool that is not on the tool path at all gets `aqt-rig has no download of varlock for this machine, so install one on the tool path, for example with mise` instead. Its own copy is `<state folder>/tools/<name>/<version>/<name>`, which `init` and `tools` download at the version aqt-rig pins: Varlock 1.25.0. `init` and `tools` download Node 26.14.0 the same way for extensions, into `<state folder>/tools/node/26.14.0/`, where the program is `node-v26.14.0-<platform>/bin/node`, or `node-v26.14.0-<platform>/node.exe` on Windows, as Node's archive holds it. Nothing is installed anywhere else. The download comes from the tool's GitHub release, or nodejs.org/dist for Node, over HTTPS, and its SHA-256 must match the one aqt-rig pins for this OS and architecture before the archive is unpacked, with what else it holds, such as Varlock's native helper for `keychain()` or Node's `lib/`, and moved into place. Only files and folders inside the archive's own folder are unpacked, and a link in the archive, such as Node's `bin/npm`, is passed over, so none is made. After the download, aqt-rig runs the program's `--version`. A program that does not answer is removed and is one warning line that names the error, so it never counts as aqt-rig's own copy. Varlock has no release for Windows on arm64, and Node has no musl build for arm64. Node's Linux builds load `libstdc++` and `libatomic` from the system, and Alpine does not install them by default, so the warning for a Node that does not start on Linux names them, with `apk add libstdc++ libatomic` on Alpine. On Linux, aqt-rig takes the musl builds when `/bin/sh`, or `/bin/ls` where the shell is static, runs on the musl loader, as on Alpine, and the glibc builds otherwise, also on a glibc system with musl installed beside it. A redirect away from HTTPS stops the download, and the download must have the pinned size. Variables named `_VARLOCK_*` or `__VARLOCK_*` from aqt-rig's own environment, which `varlock run` sets, are left out, so Varlock loads the repo's schema even when aqt-rig runs under `varlock run`. Where Varlock is missing when `apply` starts, because `init` and `tools` downloaded nothing, the calls that read a value wait, and a step that installs it, such as `mise install` after a link to a mise file, lets the next `apply` or sync render them.

## Releases

GoReleaser, pinned in `mise.toml`, builds archives for Linux, macOS and Windows on amd64 and arm64, with checksums and the version stamped in, and adds `report.schema.json` (see Report) to the release and to the checksums. A pushed `v*` tag runs `.github/workflows/release.yml`, which publishes a GitHub release. The `release-config` job in `check.yml` runs `goreleaser check` and a snapshot build on every pull request.

## Exit codes

| Code | Meaning |
|---|---|
| 0 | Done. Also `offline`, and `status` whenever it can read |
| 1 | A step or command failed |
| 2 | Wrong usage |
| 3 | `sync` stopped safely and needs the owner. Also `init`, `apply`, `apply --dry-run` and `diff` on a checkout whose pin this release does not meet, and `diff --exit-code` with differences |
