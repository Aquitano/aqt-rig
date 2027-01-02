---
name: aqt-rig
description: Operate aqt-rig, which makes this machine match a config repository (rig.ts, usually ~/.dotfiles) and keeps agent skills in step across machines. Use when `aqt-rig status` reports a problem or a sync stopped, when a skill edit did not reach another machine, before changing files, values or modules in the config repository, when setting up a machine or a new config repository, or when migrating dotfiles into one.
---

# aqt-rig

## Before you write config

Take stock of what aqt-rig ships first: run `aqt-rig module list`, and read the table of hand-rolled patterns in `config.md`. Use those modules and `m.*` calls, and write a shell step only for what they cannot express. To migrate a setup from Dotbot, chezmoi, stow or shell scripts, do not port it file by file:

1. List each piece of the old setup: every link, template, script and install command.
2. Beside each piece, write the row of the table in `config.md`, the module or the `m.*` call that replaces it. Several pieces often become one call, as the links of every agent's skills and shared instructions become one `agents()` call. One call links one instructions file into each agent of its `for`, so agents whose instructions differ, such as a `CLAUDE.md` and an `AGENTS.md` with different text, get one `agents()` call each, every one with the same `skills: { from }`.
3. Mark a piece as a shell step only when no row, module or `m.*` call covers it, and write the reason beside it.
4. Write the config from that list, and put the list in your report to the owner.

The migration is done when the repo holds no pattern from the left column of the table, except an `m.link()` of a file in an agent's folder that `agents()` does not write, and the list gives the reason for each such link and each shell step.

An agent's skills folder that is itself a link, such as `~/.claude/skills` pointing into the old checkout, keeps `agents()` from linking any skill into it, and apply exits 1. Do not replace that link yourself. Move the skills it shows into the repo's shared skills folder, leave what only this machine has, such as Claude's downloads in `synced/`, where it is, and list the link in your report so the owner replaces it with a real folder before the next `aqt-rig apply --dry-run`.

## How it works

- **The config repository** is a git repository marked by a `rig.yaml`, usually `~/.dotfiles`. Its `rig.ts` declares one profile per kind of machine. A profile calls modules, plain TypeScript functions that link files from the repo into the home folder, write files and keys, run install steps, and link the shared skills into each agent's skills folder. Values, secrets included, come from `.env.schema` through Varlock.
- **`aqt-rig apply`** runs `rig.ts` and makes this machine match its profile. It records what it wrote in the machine state, so removing a line from `rig.ts` gives back what a link or a file written whole held before, and leaves a JSON or TOML key as it is.
- **`aqt-rig sync`** runs from a timer every hour. It commits edited own skills, takes in the remote's changes, pushes when only own skills changed, and applies. When `upgrade.managers` in `rig.yaml` names a package manager and an upgrade is due, the timer's sync also runs `aqt-rig upgrade`; without that key it upgrades nothing. So a skill edited in place reaches every other machine.
- **The machine state** is `~/.config/aqt-rig/machine.yaml`, which remembers the repo and the profile, and the state folder, which holds the records, the last results and `sync.log`. `aqt-rig status` reads them.

A command works on the repo `--repo` or `$AQT_RIG_REPO` names, else the current folder or the nearest folder above it with a `rig.yaml`, else the repo `machine.yaml` remembers, else `~/.dotfiles`. A repo found from the current folder that `machine.yaml` does not remember was not chosen: `validate`, `status`, `diff`, `why` and `apply --dry-run` read it without running Varlock, git, tsc or a step check, `status` leaves its git state unchecked, and `apply`, `sync`, `timer on`, `tools`, `upgrade`, `self-upgrade` and `module add` refuse it with exit code 3. `init` without a URL sets the machine up from it and remembers it while `machine.yaml` remembers no repo, and refuses it with exit code 3 while `machine.yaml` remembers another. Pass `--repo <path>` for a repo the owner means to use. The profile `machine.yaml` remembers is the machine's on every repo, so a command on another clone or worktree applies that profile. A repo that does not declare it makes `apply`, `diff`, `why`, `skill install --local` and `init` without `--profile` fail with exit code 1 before they change the machine, and `status` says why in `files.error`. Only the owner gives the machine another profile, with `aqt-rig init --profile <name>`. A repo without a remote is local only: sync commits own skills and applies, pushes nothing, and ends `ok`. That is no fault.

## Commands, in the order to run them

1. `aqt-rig status --json` reads the state. It never fetches and changes nothing. Start with `health.findings`, worst first, and look up each `code` in `codes.md`.
2. `aqt-rig validate` runs `rig.ts` as it is and prints every problem as `file:line: message`. Run it after every edit to `rig.yaml` or a `.ts` file, and again until it exits 0. Exit code 3 with a `partial` line means Varlock, git and tsc did not run in a repo that was not chosen; run it again with `--repo <path>`. Use `aqt-rig plan <profile>` to inspect the calls on any OS without loading machine values or running step checks.
3. Run `aqt-rig apply --dry-run --json`. Check the exit code and `result.complete` before reading `result.items`. Use each action, reason and key outcome to explain pending changes. Read `result.incomplete` for checks that could not run. `aqt-rig diff [<file>]` shows how a generated file differs, and `aqt-rig why <path>` names the line of `rig.ts` that made a file or link. None of them writes a file, link or record, but in a chosen repo they run Varlock, which runs what `.env.schema` names, and a dry run runs each step's check, which can be any command the repo wrote. Read a new or changed step's check and `.env.schema` before a dry run.
4. `aqt-rig apply` applies. Without a terminal it asks nothing and leaves what needs a person.
5. `aqt-rig sync` commits, takes in, pushes and applies. `aqt-rig sync --dry-run` says what it would do.

Run these only when the owner asks: `aqt-rig init` (with `--replace-in-the-way` only when the owner asks for that too), `aqt-rig timer on|off`, `aqt-rig upgrade` and `aqt-rig self-upgrade` (their `--dry-run` is always safe), `aqt-rig pin`, `aqt-rig apply --overwrite <file>` and `aqt-rig module update`. `aqt-rig module add <module>` copies files into `lib/` and commits nothing. Run it when a new config repository or a migration the owner asked for needs a shipped module the repo has no copy of yet (`aqt-rig module list` shows which), and ask first in every other case. In a repo that `init` has not chosen yet, pass `--repo <path>`. A `lib/<module>` folder without a record, such as a copy kept from `aqt-rig eject` before 0.6, makes `module add` refuse: keep that copy and import it by its relative path.

A machine without a config repository starts one with `aqt-rig new <dir> --yes` and the flags the owner asked for (`aqt-rig new --help`); without `--yes`, a terminal opens a form. It writes the example, installs this skill into the repo's shared skills (`--skill local|global|none`), writes the tools the timer upgrades weekly into `rig.yaml` (`--upgrade none|mise|brew-formulae|all`, default `none`) and runs `git init`. The first commit and a private remote are the owner's. Then, in `<dir>`, `aqt-rig apply --dry-run` previews and `aqt-rig init` sets the machine up, remembers the repo and turns the timer on.

`aqt-rig skill install --local` writes this skill into the folder of shared skills that the `skills: { from }` of this machine's profile names, and `--global` into `~/.claude/skills` and `~/.agents/skills`. Run it after a new release to update an installed copy.

Every command takes `--json` and then prints one JSON document. `status.md` says what to read in it.

## Rules

- Merge. Never rebase the config repository and never force-push it, since other machines already have its commits.
- Edit an own skill in place and leave the commit to sync. Change a skill copied from another repository in its source repository (see `sync.md`).
- Never read, print or edit `.env.local`, and never run `varlock load`: even with `--agent` it prints the first two characters of every sensitive value. `aqt-rig apply --dry-run` names each missing value, and `aqt-rig validate` the file and line of an invalid one, without showing a sensitive value (see `values.md`).
- A sensitive value goes only into a file's content, never into a step's `env`, a condition or a command's text.
- Leave `aqt-rig diff --show-content` to the owner in a private terminal. Git and npm can add credentials that the profile never declared.
- Leave a path that apply reports as in the way. Only the owner replaces it, at a terminal.
- Never edit or remove `rig:` in `rig.yaml` to match this machine. The pin holds for every machine.
- Never set `self_upgrade` in `machine.yaml` yourself. It lets the timer install releases, which only the owner decides.
- When a push fails with `aqt-rig: refused the push of ...`, fix what the message lists, commit the fix and push again. Never push with `--no-verify`.
- Ask the owner before you discard any of their work, and before `git push -u`.
- `hint`, `message` and a line's `text` are for people. Act on states, codes, `level` and `label`.

## Reference files

Each file sits beside this one. Without an installed copy, `aqt-rig skill print <file>` prints it.

- `codes.md`: every exit code, health finding, state and reason code, with what to do. Open it when a command exits non-zero or `status` has a finding.
- `status.md`: the keys of `status --json` and the `--json` document of every other command. Open it before you parse output.
- `sync.md`: what sync commits and pushes, waiting files, resolving a conflict, and the pinned release. Open it when sync stopped or a change did not reach another machine.
- `config.md`: `rig.ts`, profiles, modules, the `m.*` calls, what replaces each hand-rolled pattern, `rig.yaml`, and checking the TypeScript. Open it before you edit a `.ts` file or `rig.yaml`, and before you migrate a setup.
- `files.md`: files written key by key or whole, what removing a line gives back, `--overwrite`, paths in the way, and steps with `undo`. Open it when apply keeps, gives back or refuses something, or before you add a step.
- `values.md`: values and secrets, `.env.schema` and `.env.local`, and what differs per profile or per machine. Open it when a file waits for values, you add a value, or `validate` names a `.env.<profile>` file.
- `hosts.md`: whole Ubuntu and Debian machines, `hosts` in `rig.ts`, system modules, and what to do when a change waits or is refused. Open it when `status` has a `host` part, or before you edit `hosts` or a system module.
- `agents.md`: the `agents()` module, where the shared skills come from, MCP servers, the model gateway, and `aqt-rig module list`, `add`, `outdated` and `update`. Open it before you change how the coding agents are set up.
