# `aqt-rig` reference

This document covers installation, config repository format, commands, sync rules, generated files, timers, status, recovery, and exit codes. See [docs/design.md](design.md) for a diagram overview, [docs/spec.md](spec.md) for the full specification, and [examples/config-repo-ts](../examples/config-repo-ts) for a starter repository. [examples/config-repo](../examples/config-repo) is the same repository in YAML.

## Install

Until the first release, install from source with Go 1.27 or later:

```sh
go install github.com/Aquitano/aqt-rig/cmd/aqt-rig@latest
```

Release archives for Linux, macOS, and Windows (amd64 and arm64) are published on the [releases page](https://github.com/Aquitano/aqt-rig/releases). Unpack the archive onto your `PATH`. On Linux:

```sh
tar -xzf aqt-rig_<version>_linux_amd64.tar.gz aqt-rig
mkdir -p ~/.local/bin && mv aqt-rig ~/.local/bin/
```

On Windows, unpack the `.zip` into a folder on `PATH`.

mise can also install from GitHub releases:

```sh
mise use -g --pin github:Aquitano/aqt-rig@latest
```

Keep `aqt-rig` pinned in mise. The scheduled job invokes the binary by absolute path, and mise installs versions in separate directories, so an unpinned `aqt-rig` moves away during `aqt-rig upgrade`. After upgrading or moving `aqt-rig`, run `aqt-rig timer on` to update the job. Until then, `aqt-rig status` shows the timer as `outdated`.

## Quick start

1. Create a config repository from the example, then commit and push it. At a terminal `new` asks a few questions, each with a default, so pressing Enter through them works:

   ```sh
   aqt-rig new ~/.dotfiles
   ```

   | Question | Flag | Default |
   |---|---|---|
   | Config format | `--config ts\|yaml` | `ts` |
   | Lock file (TypeScript) | `--lock committed\|local` | `committed` |
   | Install Node with mise (TypeScript) | `--runtime-install auto\|ask\|never` | `auto` |
   | Shared secrets | `--secrets sops\|none` | `sops` |
   | Agent skill folders | `--agents claude,agents,opencode,codex` | `claude,agents` |
   | Install pre-push hook? (TypeScript, committed lock) | `--pre-push=true\|false` | `true` |
   | Add GitHub Actions workflow? | `--workflow` | no |

   Without a terminal, or with `--yes`, the flags and defaults decide. The workflow downloads the release of the `aqt-rig` that ran `new`, checked against the release's checksums, and runs `aqt-rig build --check`, `aqt-rig build`, `aqt-rig validate` and `mise exec -- tsc --noEmit`; a development build has no release, so it is not offered.
2. Preview changes from the repository's folder. A command works on the current folder, or the nearest folder above it, that holds a `rig.yaml`:

   ```sh
   cd ~/.dotfiles
   aqt-rig apply --dry-run
   ```
3. Set up the machine. In the repository's folder, `init` uses that checkout. It saves the repository and the OS profile in `~/.config/aqt-rig/machine.yaml`, applies it, and registers the hourly sync job. When the repository has no default profile for this OS, `init` at a terminal lets you pick one:

   ```sh
   aqt-rig init
   ```

   On another machine, `aqt-rig init <git-url>` clones into `--repo`, `AQT_RIG_REPO`, the repository `machine.yaml` remembers, or else `~/.dotfiles`.
4. Check local state:

   ```sh
   aqt-rig status
   ```

Run `aqt-rig init <git-url>` on other machines to sync own skills under `~/.dotfiles/common/agents/skills/`.

## Config repository layout

Layout of [examples/config-repo-ts](../examples/config-repo-ts):

```text
config-repo-ts/
├── rig.yaml                     config: ts, the runtime, and settings for sync and upgrade
├── rig.ts                       the profiles, built from modules, and which agent gets which skill
├── rig.lock.yaml                what aqt-rig build wrote from rig.ts; committed, never edited
├── tsconfig.json                for an editor and tsc
├── mise.toml                    the node and typescript that tsc runs with
├── .rig/aqt-rig.ts              types of rig() and module() for an editor and tsc; gitignored
├── .rig/types/                  ./$rig.ts for each folder, typed with its files; gitignored
├── .gitattributes               rig.lock.yaml merge=aqt-rig-lock
├── .gitignore                   keeps .env.local out of git
├── .env.schema                  every value the templates use, for Varlock
├── base/
│   ├── rig.ts                   a module: install steps, links, and generated files
│   ├── editorconfig             linked to ~/.editorconfig
│   └── gitconfig.template       rendered into ~/.gitconfig
└── common/agents/
    ├── upstream-skills.json     skills copied from other repositories
    └── skills/
        ├── review/SKILL.md      your own skill, which sync commits and pushes
        └── pdf-tools/SKILL.md   a copied skill, which sync never commits
```

Machine-local files live outside the repository:

- `~/.config/aqt-rig/machine.yaml` stores the repository path and profile for this machine, and optionally an `id` that `machines.yaml` assigns a profile to, a `report` URL, and `extensions: off` (see [Assigning profiles by machine](#assigning-profiles-by-machine), [Reporting to a hub](#reporting-to-a-hub) and [Extensions](#extensions)). A problem in it stops every command that reads it until you fix it.
- `~/.config/aqt-rig/age.key` is this machine's key for shared secrets.
- `~/.config/aqt-rig/report.token` is the token a report sends, if it needs one (see [Reporting to a hub](#reporting-to-a-hub)).
- `~/.local/state/aqt-rig/` stores saved results, generated file bases, recorded links, locks, `sync.log`, the installed extensions, and on Windows the Task Scheduler XML definitions.

A repository in YAML, [examples/config-repo](../examples/config-repo), has no `rig.ts`, `rig.lock.yaml`, `tsconfig.json`, `mise.toml` or `.rig`, and each folder holds a `config.yaml` instead of a `rig.ts` (see [Profiles in YAML](#profiles-in-yaml)).

## Profiles in TypeScript

`rig.ts` exports the profiles, and each profile uses modules. A module is what one folder asks of a machine; `module(import.meta, ...)` makes its paths relative to the folder of its file, and `use` lists modules it builds on. Import the helpers from `./$rig.ts`, which types each `link` and `generate` source as a file or folder of that folder, so `tsc` reports a misspelt source or a template that moved. A file git ignores, such as `.env.local`, is no source, since a link to it works on one machine only. `aqt-rig build` writes those types, and `tsconfig.json` finds them through `"rootDirs": [".", ".rig/types"]`, which `aqt-rig new` writes. A computed source such as `name + ".conf"` is a type error; write `(name + ".conf") as Source`, with `type Source` imported from `./$rig.ts`, and `validate` checks that it exists once `aqt-rig build` has written it to the lock file. Define a set of links or a block of `vars` once and use it in several places with plain TypeScript:

```ts
// rig.ts
import { rig, type Vars } from "./$rig.ts";
import { base } from "./base/rig.ts";
import { linux, devbox } from "./linux/rig.ts";

const sshSigning = { GIT_SIGNING_FORMAT: "ssh" } satisfies Vars;

export default rig({
  profiles: {
    win: { os: "windows", use: [base] },
    lin: { os: "linux", use: [base, linux], vars: sshSigning },
    devbox: { os: "linux", use: [devbox], vars: { ...sshSigning, BASH_DEFAULT_TIMEOUT_MS: 600000 } },
  },
  default: { windows: "win", linux: "lin" },
});

// base/rig.ts
import { module } from "./$rig.ts";

export const base = module(import.meta, {
  install: [{ name: "git", run: 'echo "install git with your package manager"' }],
  link: { "~/.editorconfig": "editorconfig" },
  generate: { "~/.gitconfig": "gitconfig.template" },
  clean: ["~/.config"],
  afterLink: [],
});
```

A profile applies each module once, after the modules it uses, in the order written. `default` may name only a profile for that OS, `vars` only names `.env.schema` declares, with their types, and an unknown key is a type error; `mise exec -- tsc --noEmit` in the repository, or an editor, reports them. The repository's `mise.toml` pins `node`, the same version as `runtime.use`, and `"npm:typescript"`, so mise installs both on first use and the check runs the same everywhere. A `mise.toml` with only `[tools]` needs no `mise trust`. `aqt-rig build` does not type-check and never reads `mise.toml`: it runs rig.ts with the runtime `rig.yaml` names.

`aqt-rig build` runs `rig.ts` with the Node version `runtime.use` names, through `mise exec`, and writes `rig.lock.yaml` and `.rig/aqt-rig.ts`. Commit them with the TypeScript. Every other command reads `rig.lock.yaml`, so a machine needs no runtime to apply. Node removes the types, so only TypeScript that is types alone works: no `enum`, no `namespace` with code. `rig.ts` must give the same result on every machine: it cannot read the clock, the environment, the network, other programs, or files it does not import, and it may import only `.ts`, `.js` and `.json` files in the repository.

| Command | With a stale lock file, one whose TypeScript changed since it was built |
|---|---|
| `apply`, `init` | builds it again, says so, and goes on; commit it |
| `apply --dry-run`, `diff` | builds it in memory, plans from that, and writes nothing |
| `validate` | reports it as stale |
| `sync`, the timer, `status` | never run Node with `lock: committed`; an unattended `apply` holds back while the TypeScript has uncommitted changes, and stops when the committed TypeScript and lock file disagree. With `lock: local` an unattended `apply` builds it |
| `build --check` | fails when a build here differs from the committed lock file; run it in the config repository's CI |

`rig.ts` is the source of truth and `rig.lock.yaml` is derived; nobody repairs it by hand. `.gitattributes` gives the lock file a merge driver that `init`, `apply`, `build` and `sync` define in the clone's git config: a merge keeps this side's lock file and merges the TypeScript, and git prints `aqt-rig: kept this side of rig.lock.yaml; run aqt-rig build, then commit it`. The kept lock file is then exact or stale, never wrong. After such a merge the timer's sync holds back, links skills, and `status --brief` prints `aqt-rig: rig.lock.yaml is stale after a merge (...); run aqt-rig apply at a terminal, then commit it`. A clone without the driver, or the first merge after `.gitattributes` arrives, can still stop as `conflict` on `rig.lock.yaml` alone; sync says how to settle it: `git merge @{upstream}`, then `aqt-rig build`, then `git add rig.lock.yaml`, `git commit --no-edit` and `git push`. Sync does not push that commit itself, since it changes files outside own skills.

A lock file that `apply` built and nobody committed never blocks an update: when it is all that is in the way, it is not staged and it is fresh, sync puts back HEAD's and goes ahead, and the next `apply` at a terminal builds it again. When HEAD's lock file was built from files that are not committed, `status` and `apply` name them: `HEAD's rig.lock.yaml was built from uncommitted changes to base/rig.ts; commit base/rig.ts`.

### Refusing a push with a stale lock file

With `lock: committed`, `hooks: {pre-push: true}` in `rig.yaml` makes `init`, `apply`, `build` and `sync` install a git `pre-push` hook in the clone, `.git/hooks/pre-push`, or in the folder `core.hooksPath` names when it is inside `.git`. The hook runs `aqt-rig hook pre-push`, which refuses a push that changes `rig.ts`, `rig.lock.yaml`, a file the lock file lists or the runtime, when the lock file of the pushed commit is not fresh for that commit:

```
aqt-rig: refused the push of refs/heads/main: rig.lock.yaml at 1a2b3c4 is stale (mods/a.ts changed since it was generated), and the push changes mods/a.ts; run aqt-rig build, commit rig.lock.yaml, and push again
```

The check reads git objects only and runs no Node, so it takes milliseconds. A push of own skills alone, such as sync's, always passes, even over a stale lock file someone else pushed. Without `aqt-rig` on `PATH` the hook lets the push through and says so. A `pre-push` hook of your own stays as it is; `aqt-rig` prints the line to add to it, `aqt-rig hook pre-push "$@" || exit 1`. Turning the setting off removes only the hook `aqt-rig` wrote.

### Keeping the lock file out of git

`lock: local` in `rig.yaml` keeps the lock file out of git: it lives at `.rig/rig.lock.yaml`, which `.gitignore` covers, and each machine builds its own. `rig.ts` and what it imports are then the only source of truth in the repository, and two machines' config edits merge as plain TypeScript. The merge driver, the `.gitattributes` line, the put-back of an uncommitted lock file, the check of HEAD's lock file and the pre-push hook are all for `lock: committed` and do nothing here.

The price is a runtime on every machine. The timer's sync builds the lock file when it is missing or stale, which is the one time an unattended run starts Node; the code it runs came from the remote, as install steps do. It follows `runtime.install` without asking: `auto` lets mise install the pinned Node, `ask` and `never` use only an installed one. It builds only when `rig.yaml`, `rig.ts` and its imports have no uncommitted changes. When it cannot build, the apply holds back, applies nothing from the old lock file, and `status --brief` prints why, for example `aqt-rig: .rig/rig.lock.yaml is missing and could not be built here: node@26.14.0 is not installed; run mise install node@26.14.0, or set runtime: install: auto in rig.yaml`. Every sync tries again.

`aqt-rig build --check` builds in memory and reports what `validate` would report for the result, since there is no committed lock file to compare with. `validate` reports a `rig.lock.yaml` at the root in this mode, and a `.rig/rig.lock.yaml` with `lock: committed`.

To switch to `local`: set `lock: local`, run `git rm rig.lock.yaml`, drop the line from `.gitattributes`, run `aqt-rig build`, and commit. To switch back: set `lock: committed`, run `aqt-rig build`, add `rig.lock.yaml merge=aqt-rig-lock` to `.gitattributes`, and commit them with `rig.lock.yaml`; `build`, `init` and `apply` remove the `.rig/rig.lock.yaml` that is left on each machine.

`.rig/aqt-rig.ts` and `.rig/types/` are not committed; `rig.ts` runs with the helpers built into `aqt-rig`. `new`, `init`, `build` and `apply` write them for an editor and `tsc`, so after you add a file or a folder, run `aqt-rig build` before `tsc`. In the config repository's CI, run `aqt-rig build --check`, then `aqt-rig build` (which writes them) before `tsc --noEmit`.

### Assigning profiles by machine

Give a machine an `id` in its `~/.config/aqt-rig/machine.yaml`, and commit `machines.yaml` at the repository root to say which profile each id uses. A fleet hub writes this file; you can too.

```yaml
# ~/.config/aqt-rig/machine.yaml
repo: /home/me/.dotfiles
profile: lin
id: m-7f3a          # letters, digits, dots, dashes and underscores, at most 64
```

```yaml
# machines.yaml
m-7f3a: lin
m-91bc: devbox
```

A machine uses the profile `init --profile` names, else the one `machines.yaml` assigns its id, else the one `machine.yaml` remembers, else `profile.local`, else the `default` for its OS. The next `sync` after a pushed assignment applies it unattended, so a real file in the way stays until you run `aqt-rig apply` at a terminal. An assignment does not change `machine.yaml`. A profile `machines.yaml` names that does not exist stops the apply with `profile-unknown` instead of falling back, and `aqt-rig validate` reports it first. A machine reads only its own entry, so a bad entry for another machine, an id written twice, or an id with no profile after it, stops only the machine it names. `machines.yaml` takes no anchors or merge keys.

## `rig.yaml`

`rig.yaml` sits at the repository root. In a TypeScript repository it holds `config: ts` and `runtime`; in a YAML one it declares the profiles (see [Profiles in YAML](#profiles-in-yaml)). Every other key is optional; missing keys use these defaults.

| Key | Default | Meaning |
|---|---|---|
| `config` | `yaml` | `ts` takes the profiles from `rig.ts` by way of `rig.lock.yaml`. |
| `runtime.use` | `node@26.14.0` | The Node version `aqt-rig build` runs `rig.ts` with. |
| `runtime.install` | `auto` | `auto` lets `mise exec` install it, `ask` asks at a terminal, `never` uses only an installed one. |
| `hooks.pre-push` | `false` | With `lock: committed`, a git `pre-push` hook that refuses a push whose lock file is stale for its TypeScript (see [Refusing a push with a stale lock file](#refusing-a-push-with-a-stale-lock-file)). |
| `lock` | `committed` | Where the built config lives: `committed` commits `rig.lock.yaml`; `local` keeps `.rig/rig.lock.yaml` out of git, and each machine builds its own (see [Keeping the lock file out of git](#keeping-the-lock-file-out-of-git)). |
| `sync.branch` | `main` | Branch sync works on. Any other branch stops sync as `blocked`. |
| `sync.every` | `1h` | Timer interval for sync. Minimum is `1m`. |
| `sync.commit` | `[common/agents/skills]` | Folders sync may commit. A direct subfolder with a regular `SKILL.md` is a skill. |
| `sync.manifest` | `common/agents/upstream-skills.json` | Copied skills that sync never commits. |
| `sync.quiet` | `10m` | Minimum unchanged time before sync commits a skill. |
| `upgrade.every` | `weekly` | `daily` is one day and `weekly` is seven days. After a run in which a manager failed, the next try comes after one day at most. The timer's first sync after that runs `upgrade`. |
| `upgrade.managers` | `[mise, brew-formulae]` | Package managers `upgrade` runs, in order. Uninstalled managers are skipped. |

## Profiles in YAML

A repository without `rig.ts` needs no runtime: `rig.yaml` declares each profile with its OS, the folders it includes in order, and optional `vars`. `default` names the profile a machine uses for its OS until `aqt-rig init --profile` picks another:

```yaml
profiles:
  win: {os: windows, include: [base, windows]}     # os is linux, mac, or windows
  lin:
    os: linux
    include: [base, linux, linux/devbox]           # folders from the repo root, nested ones too
    vars: {GIT_SIGNING_FORMAT: ssh}                # values for templates
default: {windows: win, linux: lin}
```

`rig.yaml` and `config.yaml` files may use YAML anchors, aliases, and `<<` merge keys. Keys a mapping writes itself win over merged ones. A top-level key that starts with `x-` is ignored, so it can hold an anchor for the others:

```yaml
x-ssh: &ssh {GIT_SIGNING_FORMAT: ssh}
profiles:
  lin: {os: linux, include: [base, linux], vars: *ssh}
  devbox: {os: linux, include: [base, linux/devbox], vars: {<<: *ssh, BASH_DEFAULT_TIMEOUT_MS: 600000}}
```

Every included folder needs a `config.yaml`. Loading a profile fails with an error naming `rig.yaml` when a profile includes a folder without one, or when `default` names a missing profile or a profile for another OS. `sync` still commits, pulls and pushes with such a `rig.yaml`; only its `apply` fails.

`config.yaml` supports five optional keys with folder-relative paths. Later folders in `include` override earlier targets.

```yaml
install:                       # runs with bash when the check fails; default check is `command -v <name>`
  - name: git
    run: echo "install git with your package manager"
link:                          # links a path in the home folder to a file in the repository
  ~/.editorconfig: editorconfig
generate:                      # renders the template into the target
  ~/.gitconfig: gitconfig.template
clean: [~/.config]             # folders whose dead links into the repository are removed
after-link: []                 # steps that run after linking finishes
```

Install checks run during `--dry-run` too, so checks must not modify the machine.

A command that reads a broken config stops at the first problem and names its file and line. Run `aqt-rig validate` after editing the config to list every problem at once:

```text
$ aqt-rig validate
base/config.yaml:6: link: ~/.editorconfig: editorconfg does not exist; did you mean editorconfig?
rig.yaml:8: sync: unknown key brnch; did you mean branch?
```

`validate` runs no install check, no git, and no scheduler. It reports unknown keys, wrong types, missing fields, unknown OS and profile names, included folders, link sources, and templates that do not exist, template variables that nothing defines, the problems of the `skills` block, a leftover `skill-profiles.json`, ids and profiles in `machines.yaml` that are not valid or missing, and ids it writes twice. With `varlock` on the tool path it also loads `.env.schema` and `.env.local` and reports values that break their types; without it, or with a mise shim that has no version of `varlock` for the repository, it says so and leaves the values and template variables unchecked, which is no problem. It exits 0 when it finds nothing and 1 otherwise. `--json` prints a list of `{"file", "line", "message"}` objects.

## Skills

The `skills` block says which agent gets which shared skill. It sits in `rig.ts` beside `profiles`, or at the top level of a YAML repository's `rig.yaml`, and applies to every profile:

```ts
skills: {
  agents: {
    claude: {},                                      // links into ~/.claude/skills
    agents: { exclude: ["pdf-*"] },                  // glob patterns of skill names to leave out
    opencode: { dir: "~/.config/opencode/skills" },  // another folder in the home folder
  },
  requires: { "pdf-tools": "pdftotext" },            // a skill, and the command it needs
},
```

```yaml
skills:
  agents:
    claude: {}
    agents: {exclude: [pdf-*]}
  requires: {pdf-tools: pdftotext}
```

`skills.source`, the folder of the shared skills, is set in `rig.yaml` in both formats and defaults to `common/agents/skills`; it must be one of the `sync.commit` folders. Each direct subfolder of it holding a regular `SKILL.md` is a skill. `apply` links each skill an agent gets into the agent's folder, `~/.<agent>/skills` unless `dir` names another one under `~/`. `requires` maps a skill name to a command that must exist on the extended tool path before `apply` links it; in `rig.ts` a skill name that does not exist is a type error. Without a `skills` block, or without agents in it, no skill is linked.

`common/agents/skill-profiles.json` is no longer read. `validate`, `apply` and `status` report a repository that still has it and say which of its keys to move into `skills`. `validate` also reports an agent folder that a profile links with `link`, and a `source` outside every `sync.commit` folder, whose skills sync would never commit.

Skill links and the links of `link:` follow one rule. A link `aqt-rig` recorded, a dead link, or a link into this repository is replaced. Anything else at the path is in the way: a link to another folder, such as an old dotfiles checkout, a real file, or a real folder. `apply` reports it and, at a terminal, asks once per run whether to replace everything in the way. A yes removes a link without touching what it points to, and moves a real file or folder aside: `~/.gitconfig` to `~/.gitconfig.pre-aqt-rig`, a skill such as `~/.claude/skills/review` to `~/.claude/skills.pre-aqt-rig/review`. Without a terminal it is kept, and it never makes `apply` fail.

## Templates and secrets

Templates support `{{ NAME }}`, `{{ NAME|default }}`, and whole-line `{{ if os == "windows" }}`, `{{ elif os == "mac" }}`, `{{ else }}`, and `{{ end }}`.

Apart from the built-ins `os` and `user`, every value comes from [Varlock](https://varlock.dev):

- `.env.schema` declares each value with its type, description, and decorators, and may give a default. It is committed.
- `.env.local` holds this machine's own values. Keep it out of git. Varlock reads it over the schema by itself.
- `secrets.sops.json` holds the values every machine shares, encrypted (see [Shared secrets](#shared-secrets)).
- The profile's `vars` go to Varlock in its environment, so they win over `.env.local`. A var the schema does not declare still reaches templates.

```sh
# .env.schema
# @setValuesBulk(exec("sops -d --output-type json secrets.sops.json || echo {}"), format=json)
# ---
# Your email for git commits
# @required @sensitive=false @type=email
GIT_EMAIL=
```

`apply`, `diff`, and `status` run `varlock load` once and read only its JSON. Varlock's other output is never shown, since it quotes values. When Varlock prints no JSON at all, they say why only when it never ran, for example because a mise shim has no version set for the repository's folder; otherwise run `varlock load` in the repository to see why. A value is sensitive unless the schema marks it `@sensitive=false`: sensitive values never appear in output, and `aqt-rig diff` hides the diff of a file whose template or stored base uses one. Variables in your shell named like a template's value are left out, so a terminal and the timer render the same.

At a terminal, `apply` asks for each required value without one, and each value a template needs and lacks, unless `secrets.sops.json` holds it or `.env.local` already has a line for it. It shows the value's description, hides the input of sensitive values, and appends the answers to `.env.local`. Without a terminal, no command asks.

A value that breaks its type, such as `TIMEOUT_MS='abc'` for `@type=number`, is invalid, not missing. `apply` never asks for it and reports Varlock's message for a public value, or only that it is invalid for a sensitive one. Fix the line in `.env.local`.

A template waits, even where it gives a default, while a value it uses breaks its type, is required and unset, or is in `secrets.sops.json` without a value here. A file that waits is a warning, not a failure: `apply` exits 0 unless something else failed, `status` lists it as waiting for values, and every sync runs `apply` again until it renders. Without `varlock` on the tool path, every template that uses a declared value waits. `apply` loads values after the after-link steps, so on a new machine an install step or an after-link step that installs `varlock` and `sops`, such as `mise install` with the mise file the same run links, lets the first `apply` render; otherwise the next `apply` or sync does. The `|| echo {}` in the header keeps a machine that cannot decrypt `secrets.sops.json` rendering what does not need it, since Varlock otherwise drops every value when a loader fails.

### Shared secrets

Values every machine needs, such as an npm token, can live in the repository, encrypted with [SOPS](https://getsops.io) for the [age](https://age-encryption.org) key of each allowed machine. Declare them in `.env.schema` like any other value:

```sh
# @type=string(startsWith=npm_)
NPM_AUTH_TOKEN=
```

```sh
aqt-rig secret allow                  # on the first machine: make its key and allow it
aqt-rig secret set NPM_AUTH_TOKEN     # asks for the value without echo
printf %s "$TOKEN" | aqt-rig secret set NPM_AUTH_TOKEN --stdin
aqt-rig secret key                    # on a new machine: print its public key
aqt-rig secret allow <public-key>     # on a machine that can decrypt: allow the new one
aqt-rig secret check                  # every name declared; with a key, every value typed
```

The key is `~/.config/aqt-rig/age.key`, a post-quantum age key. Every command that reads values needs `varlock`, and `sops` for the shared ones. `apply` never asks for a name `secrets.sops.json` holds. On a machine that cannot decrypt, files that use a shared value wait, even where the template gives a default, and `apply` says to run `secret allow` on a machine that can. `check` fails on a rule Varlock cannot apply, such as `@type=numbr` or a default that breaks its type, and on a stored value that breaks its type, but not on a required value without one, since that may be a machine's own. Without a key, `check` checks the names and warns that the values went unchecked; a CI job that should check types needs a key that `secret allow` let in. No `secret` command commits; commit and push `.env.schema`, `.sops.yaml`, and `secrets.sops.json` yourself.

## Generated files

`apply` renders templates straight into their targets in the home folder. A link at a target that points into the repository, such as one into the `out/` folder earlier versions rendered into, becomes a real file with the content it pointed to; a link elsewhere or a folder is in the way, like any other path in the way. When you agree to replace a link elsewhere that points to a file, such as one into an old checkout's `out/` folder that an app edited, its content counts as the live file for the rules below, the link becomes a real file with the result, and the file it pointed to stays as it was. Without a stored base, which is usual at a cutover, the content is kept as it is and the template update waits: run `aqt-rig diff` to see it. `apply --dry-run` says what a yes would do and whether the content would change. A file whose template still waits for values stays in the way, and keeps what is there, until it renders. Because apps rewrite their settings, `aqt-rig` stores the last template rendering as a base and compares the live file, new rendering, and stored base:

- When only the template changed, `apply` rewrites the file.
- When only the live file changed, `apply` keeps the app edit and reports it.
- When both changed and the file is JSON, `apply` merges key by key against the base. App-only keys stay, template-only keys update, and keys both changed keep the app value and are reported.
- When both changed and the file is not JSON, `apply` keeps the live file and reports a waiting template update.

Run `aqt-rig diff [<file>]` to inspect differences, and `aqt-rig apply --overwrite <file>` to replace a generated file with its template.

## Commands

The `--repo PATH`, `--home PATH`, `--no-color`, and `--help` flags work on every command. Only the root command takes `--version`, which prints the version, commit, and build date. The repository is `--repo`, else `AQT_RIG_REPO`, else the current folder or the nearest folder above it that holds a `rig.yaml`, else the one `machine.yaml` remembers, else `~/.dotfiles` when it holds a `rig.yaml`. When the current folder wins over the repository `machine.yaml` remembers, the command says so in one line on standard error. `new` without `<dir>` and `init <git-url>` write a repository that need not exist yet, so they skip the current folder. The home folder defaults to your own.

| Command | What it does | Example |
|---|---|---|
| `new [<dir>]` | Writes [examples/config-repo-ts](../examples/config-repo-ts), or [examples/config-repo](../examples/config-repo) with `--config yaml`, into `<dir>` or the folder `init <git-url>` clones into, with the answers to its questions, and runs `git init` on `sync.branch`. Refuses non-empty folders, commits nothing, and ends with the commands to run next. | `aqt-rig new ~/.dotfiles --yes` |
| `init [<git-url>] [--profile NAME] [--no-timer] [--id ID] [--report-url URL] [--report-token-file PATH]` | Clones if missing, writes `machine.yaml`, applies, and turns the timer on. `--id`, `--report-url` and `--report-token-file` write the id and the URL to `machine.yaml` and the token to `report.token` first; a flag left out keeps what `machine.yaml` has. Replaces what is in the way without asking, moving real files aside. Without `--profile` it takes the profile `machines.yaml` assigns, else the remembered one, which stays in `machine.yaml`. Without a default profile for the OS it asks at a terminal and otherwise lists the profiles. | `aqt-rig init --no-timer` |
| `apply [--dry-run] [--overwrite <file>...]` | Runs install steps, links, skill links, after-link steps, then loads values and renders generated files. | `aqt-rig apply --dry-run` |
| `diff [<file>] [--exit-code]` | Compares generated files with templates. Hides diffs for files using sensitive values. | `aqt-rig diff gitconfig` |
| `sync [--dry-run] [--no-push]` | Commits own skills, pulls remote changes, pushes own skills, and applies. Dry runs only fetch. | `aqt-rig sync --dry-run` |
| `status [--json] [--brief]` | Reports local state without fetching. `--brief` prints one line only when action is needed. | `aqt-rig status --brief` |
| `upgrade [--dry-run]` | Upgrades mise tools and Homebrew formulae within their declared bounds. | `aqt-rig upgrade --dry-run` |
| `timer on\|off` | Registers or removes the `aqt-rig-sync` job. | `aqt-rig timer off` |
| `validate [--json]` | Reads the whole config, runs nothing, and lists every problem as `file:line: message`. | `aqt-rig validate` |
| `build [--check]` | Runs `rig.ts` with Node and writes `rig.lock.yaml`; `--check` writes nothing and fails when the build differs. | `aqt-rig build --check` |
| `secret key\|allow\|set\|check` | Prints this machine's key, allows a key, stores a value, or checks names and types. See [Shared secrets](#shared-secrets). | `aqt-rig secret set NPM_AUTH_TOKEN` |

To hold a tool during `upgrade`, pin a full version in your mise config, such as `gh = "2.102.0"`, or run `brew pin <formula>`.

## Sync

Git runs with prompts disabled and a timeout on every call. `sync.lock` allows one sync at a time; a second sync reports the lock is held and exits 0. Non-dry runs append to `~/.local/state/aqt-rig/sync.log`, rotating to `sync.log.1` over 1 megabyte.

One sync run executes six steps in order:

1. **Ready check.** Sync stops as `blocked` (exit 3) without touching the checkout when it is not on `sync.branch`, has no upstream, has a detached HEAD, or has a merge, rebase, cherry-pick, or revert in progress. A repo with no remote at all is local only instead: sync commits own skills, skips fetch, update, and push, applies, and ends `ok`. Adding a remote without `git push -u` makes it `blocked` (`no-upstream`) until the upstream is set.
2. **Commit own skills.** Sync makes one unsigned commit per changed own skill under `sync.commit`, running git hooks. It skips skills in `sync.manifest`, skills with staged changes, skills edited within `sync.quiet` (default 10m), and any file outside `sync.commit`. Before the branch has its first commit, sync commits nothing; the first commit is yours.
3. **Fetch.** Sync fetches from the upstream remote. If the remote is unreachable, sync ends as `offline` and exits 0.
4. **Update.** Sync fast-forwards when only behind. When both sides have new commits, it runs `git merge-tree --write-tree` in memory, creates the commit with `git commit-tree`, and fast-forwards to it. It never opens a working-tree merge, stashes, or overwrites local or ignored files. Conflicts record affected files and exit 3 as `conflict`; git refusals exit 3 as `blocked`. Both leave the tree untouched.
5. **Push.** Sync pushes only when the remote-to-local diff touches only own skills, without tags. Otherwise it holds the push and `status` reports unpushed commits. A failed push records `push-failed` and continues to step 6.
6. **Apply.** Sync runs `apply` when no apply has run yet, when it committed own skills, when the checkout moved, or when the last apply failed, stopped, or held back. It chooses the profile only now, so a `machines.yaml` the update brought in decides it.

## Platforms, timer, and time limits

`aqt-rig timer on` registers `aqt-rig-sync` to run `sync` every `sync.every`. `init` enables it unless `--no-timer` is passed. Upgrades share this job and run after `upgrade.every`; manual `aqt-rig sync` never upgrades.

| System | Scheduler | When it runs |
|---|---|---|
| Linux | systemd user timer and service in `~/.config/systemd/user` | One minute after starting, then `sync.every` after each run. Runs only while you are logged in, unless lingering is on. `init`, `timer on` and `status` say when it is off and give the `sudo loginctl enable-linger <user>` command. |
| macOS | launchd agent in `~/Library/LaunchAgents` | When loaded, then every `sync.every`. |
| Windows | Task Scheduler task | Every `sync.every` while logged in, on battery too. Missed starts run afterwards. No console window opens. |

The job runs the absolute binary path from `timer on` with `--home` and `--repo`, independent of `PATH`.

Unattended runs enforce these time limits:

- Install step check: 2 minutes.
- Install step command: 30 minutes.
- Upgrade package manager call: 1 hour.

Windows Task Scheduler ends a scheduled sync after 2 hours.

Stopping a timed-out command ends its child processes too. `sync` always applies with the time limits. A manual `apply` or `init` runs steps without them. `upgrade` at a terminal runs without its limit.

## Status and `--brief`

`aqt-rig status` reads local state without fetching. It prints machine, repository, last sync, waiting files, last apply, generated files, skill links, last upgrade, timer, and log path.

A repo without a remote shows `local only, no remote` on the repo line and `"local_only": true` under `repo` in `--json`. That is healthy, and `--brief` says nothing about it.

The timer line is `on`, `off`, `unknown` with the scheduler's error, or `outdated` when the job is loaded but its files differ from what `aqt-rig timer on` would write now. That happens after an upgrade or a move of the binary, a move of the repository, or a change to `sync.every`. Run `aqt-rig timer on` to schedule the job again. On Linux, the line also says when lingering is off, which means the job runs only while you are logged in, and gives the command that runs it at boot:

```text
timer     on; runs only while you are logged in; to run it at boot: sudo loginctl enable-linger deploy
```

`status --json` reports that as `timer.linger`, on Linux only.

`aqt-rig status --brief` prints nothing when healthy. It prints one line when sync stopped as `conflict` or `blocked`, when an apply step failed or stopped, or after three `sync.every` intervals of a failing push, a held push with unpushed commits, or no successful sync. Files that wait for values never make it print, since a machine that may not decrypt the shared values waits for them for good; run `aqt-rig status` to see them.

```text
aqt-rig: sync stopped, conflict in common/agents/skills/review/SKILL.md; run aqt-rig status
```

Add `aqt-rig status --brief` to your shell login profile or run it at agent session start. `aqt-rig status --json` prints full state as JSON with `schema_version` and `snake_case` keys. Among them, `machine.id` and `machine.profile_source` (`assigned`, `remembered`, `legacy` or `default`) say which profile the machine uses and why, `machine.aqt_rig_version` is the running version, and `apply.in_the_way` lists the paths the last apply left in the way, such as a real file where an assigned profile links.

## Reporting to a hub

A fleet hub learns each machine's state from reports. Add a `report` URL to `~/.config/aqt-rig/machine.yaml`, and the token, if the hub wants one, to `~/.config/aqt-rig/report.token` with mode 600:

```yaml
# ~/.config/aqt-rig/machine.yaml
repo: /home/me/.dotfiles
profile: lin
id: m-7f3a
report:
  url: https://hub.tailnet.example/api/report   # https, or http only to localhost
```

`aqt-rig init --id m-7f3a --report-url <url> --report-token-file <path>` writes both files for you, with the token in mode 600, and keeps the checkout a machine already has. A hub's install script should enroll a machine this way rather than write aqt-rig's files.

A problem in `machine.yaml`, such as an `http` URL to another machine or an `id` that is not valid, stops every command that reads it, so a machine never falls back to another profile because aqt-rig could not read its id. No report goes out until you fix it, since the URL is in the file that has the problem.

After every `init`, and every `sync`, `apply` and `upgrade` that is not a dry run, aqt-rig posts what `aqt-rig status --json` prints to that URL, with `Authorization: Bearer <token>`, `X-Aqt-Rig-Event` (`init`, `sync`, `apply` or `upgrade`) and `X-Aqt-Rig-Source` (`scheduled` for the timer, else `manual`). It reports a blocked sync and a config that does not load too. When the status cannot be collected at all, such as with a saved state that does not parse, the body is only `schema_version`, `machine.id`, `machine.aqt_rig_version` and `error`. A report that fails, after 10 seconds or on an answer other than 2xx, prints `report   failed: <reason>`, shows on a `report` line in `aqt-rig status`, and changes no exit code; the next run reports again.

## Extensions

An extension is a program in a TypeScript config repository that runs on each machine after every `sync`, `apply` and `upgrade`, such as one that logs what an upgrade changed or tells you when sync stops. Put it in `extensions/<name>/index.ts`, with a name of lowercase letters, digits and dashes; other folders under `extensions/`, such as `extensions/lib/`, can hold code that extensions import. `readEvent()` from `.rig/aqt-rig.ts` gives the command that just ran and what `aqt-rig status --json` prints after it, typed as `Status`:

```ts
// extensions/changelog/index.ts
import { readEvent } from "../../.rig/aqt-rig.ts";

const { event, status } = await readEvent();
if (event === "upgrade") {
  for (const m of status.upgrade.managers ?? []) for (const c of m.changed ?? []) console.log(`${m.manager} ${c.tool} ${c.from} -> ${c.to}`);
}
```

An empty list in the status is `null`, so the types make you write `?? []`. The `tsconfig.json` that `aqt-rig new` writes includes `extensions/**/*.ts`, so `tsc --noEmit` checks extensions too.

- Commit an extension to run it. aqt-rig installs the extensions of the commit the checkout is on into `~/.local/state/aqt-rig/extensions/`, never from the working tree, so an edit you have not committed does not run.
- It runs with the Node that `runtime.use` in `rig.yaml` names, found with `mise where`; `runtime.install` decides whether aqt-rig may install it. Node runs it directly, without the permission model rig.ts has, so it may read files, run programs and use the network. `AQT_RIG_EVENT`, `DOTFILES` and `HOME` are set, and it has 2 minutes.
- It runs whatever state the run ended in: after a blocked sync and when the config does not load too. It runs before the report, so the hub sees its failures from the same run. A sync the timer started that also upgraded runs it for `sync` and then for `upgrade`.
- One run at a time runs extensions; a run that finds another one running them skips them.
- `extensions: off` in `~/.config/aqt-rig/machine.yaml` turns them off on that machine, and `aqt-rig status` says so. A `machine.yaml` with any problem stops the command before any extension runs.
- It only observes: its exit code changes nothing. A failure prints `extension <name> failed after <event>: <reason>`, shows on an `extension` line in `aqt-rig status` and under `extensions.failed` in `--json`, and clears when it next runs without failing.
- An `aqt-rig` that an extension starts runs no extensions.

## Recovery

Run `aqt-rig status` first to see the state, reason, and affected files.

- **`conflict`.** Both sides changed the same files. Merge them yourself, then run `sync`:

  ```sh
  cd ~/.dotfiles
  git merge origin/main
  # resolve the files git names, then:
  git add common/agents/skills/review/SKILL.md
  git commit --no-edit
  aqt-rig sync
  ```

- **`blocked`.** Sync changed nothing. Fix the reported condition (switch to `main`, finish or abort a merge or rebase, or move or commit a local file in the way) and run `aqt-rig sync`.
- **`push-failed`.** Commits stay local and retry on the next sync. Check git credentials if rejected.
- **`offline` and `error`.** The next sync retries. An interrupted sync ends as `error` (`unfinished`). An interrupted `apply` stops before the next install or after-link step, never mid-linking, and retries on the next sync. `status --brief` warns after three intervals without a successful sync.

Never rebase or force-push the config repository, because rebasing rewrites commits other machines already have.

## Exit codes

| Code | Meaning |
|---|---|
| 0 | Done. Includes `offline` sync, a second sync that found the lock held, and `status` whenever it can read state. |
| 1 | A step or command failed, including `push-failed` and `error`. |
| 2 | Wrong usage. |
| 3 | Sync stopped safely (`conflict` or `blocked`), or `diff --exit-code` found differences. |

## Development

Development tools are pinned in `mise.toml`:

```sh
mise install
mise run check
mise run release-check
```

`mise run check` runs the linter and all tests. CI runs the tests on Linux, macOS, and Windows, and the linter on Linux. `mise run release-check` checks GoReleaser and builds all release archives into `dist/` without publishing.
