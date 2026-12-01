# `aqt-rig` design

The project and its command are both `aqt-rig`. The shorter `rig` is taken: Homebrew has a formula and Debian a package of that name.

This design went through three independent reviews before any code existed, and its `sync` and `apply` rules were run as a Python model first (`sim/sim.py`, 57 checks across 28 scenarios on three simulated machines). The Go tests port those scenarios.

## Scope of version 1

1. Set up a machine from a profile: install steps, generated files, links, skill links.
2. Keep the owner's own skills in step on every machine without manual pulls or pushes.
3. Upgrade mise tools and Homebrew formulae on a schedule.

Out of scope: deploying Docker stacks, a package list format of its own, secrets beyond today's per-machine values file.

## Commands

```
aqt-rig init [<git-url>] [--profile NAME] [--repo PATH] [--no-timer]
aqt-rig apply [--dry-run] [--overwrite <file>...]
aqt-rig sync [--dry-run] [--no-push]
aqt-rig status [--json] [--brief]
aqt-rig diff [<file>] [--exit-code]
aqt-rig upgrade [--dry-run]
aqt-rig timer on|off
```

Global: `--help`, `--version`, `--repo PATH` (also `AQT_RIG_REPO`), `--no-color`.

No command asks a question when there is no terminal.

## Files

```
~/.dotfiles/rig.yaml             repo-wide settings; the Python installer never reads it
~/.dotfiles/<folder>/*.yaml      profiles and folder configs, unchanged from today
~/.config/aqt-rig/machine.yaml      repo path and profile of this machine
~/.local/state/aqt-rig/         mode 700: last results, the last rendering of each generated file, links rig made, logs
```

```yaml
# rig.yaml
sync:
  branch: main
  every: 1h
  commit: [common/agents/skills]                       # paths sync may commit by itself
  manifest: common/agents/upstream-skills.json         # skills listed here are never committed by sync
  quiet: 10m                                           # a skill is committed only after 10 minutes without a change
upgrade:
  every: weekly
  managers: [mise, brew-formulae]
```

Folder `config.yaml` files keep exactly today's keys, so `./install` and `aqt-rig` can run side by side during the port. Install steps already install the mise, Brewfile, winget and apt lists.

## `aqt-rig init`

Clones the repo when a URL is given and the folder is missing, otherwise uses the checkout that exists. Writes `machine.yaml`, runs `apply`, turns the timers on unless `--no-timer`.

- Without `--profile` it keeps the profile the machine already remembers, and only falls back to the OS default on a machine that has none.
- Changing the profile removes the links the old profile made. `aqt-rig` records every link it creates.

## `aqt-rig apply`

Makes this machine match the checkout as it is. No git.

- Order: install steps, generated files, links, skill links, after-link steps. A step whose check passes is skipped.
- Generated files: `aqt-rig` stores, per file, the template as it last rendered it (the base). The stored base is the rendering, not the merged file: a scratch test showed that storing the merged file drops the app's edits on the next run.
  - File equals base, template changed: rewrite.
  - File differs from base, template unchanged: an app edited it. Keep it, report it.
  - Both changed, JSON file: merge by key against the base. A key only the app changed keeps the app's value, a key only the template changed takes the template's, a key both changed keeps the app's value and is reported.
  - Both changed, other file: keep it, report that a template update is waiting.
  - JSON values are compared by type as well as value: `true` and `1` differ.
  - A live JSON file that does not parse is kept as it is. The failure is recorded and retried on the next run.
  - If an app replaced the link in the home folder with a real file, that file is the live version: `aqt-rig` moves it into `out/`, restores the link, and treats it as an app edit. (Not tested.)
  - `--overwrite <file>` replaces named files with the template. There is no blanket `--yes`.
  - Templates keep today's syntax (`{{ name|default }}`, `{{ if os == "mac" }}`), and files still render into `out/` with links from home, so Python and Go output can be compared byte for byte during the port.
- A real file where a link should go is never replaced without a terminal. It is reported.
- Steps run with the extended tool path (mise shims, Homebrew, WinGet links) from a terminal and from a timer alike.
- A failed step is reported and retried on the next run.
- Ends with a reminder when own skills are uncommitted: `2 own skills not committed; aqt-rig sync pushes them`.

## `aqt-rig sync`

What the timer runs every hour.

0. Stop as `blocked`, touching nothing, when the checkout is not on `sync.branch`, has no upstream, has a detached HEAD, or has a merge or rebase in progress.
1. Commit changed files under `sync.commit`, one skill at a time. A skill is skipped and listed as waiting when it is in the manifest, when anything of it is staged (committing would overwrite the staged version), or when it changed within the quiet period. Quiet time counts files and folders, so a fresh deletion waits too. The commit is limited to those paths, so other staged files stay out. It is unsigned.
2. Fetch, with prompts disabled and a timeout. No network: record `offline`, exit 0.
3. Behind only: fast-forward. Ahead and behind: test the merge with `git merge-tree`, which does not touch the working tree. On a clean test, build the merge commit from that result with `git commit-tree` and fast-forward to it. `sync` never opens a merge in the working tree, so a run cut off half-way cannot leave one behind. A conflict is recorded as `conflict` with its files. Any refusal from git, for example a local file in the way of an incoming one, is recorded as `blocked` with git's message. Both leave the tree untouched and exit 3.
4. Push only when the difference between the remote branch and the local one touches nothing but own skills, judged by the manifest as it is after step 3. Trees are compared, not commit logs, because a log lists no files for a merge commit. Otherwise report how many commits wait for the owner's own push. A push that fails is recorded as `push-failed`, never as `ok`.
5. Run `apply` when the checkout moved, a step failed last time, or the last unattended `apply` had to hold back. An unattended `apply` renders no generated file and runs no install step while any file it reads (a profile, a folder `config.yaml`, a template) has uncommitted changes. It still links skills, reports what it held back, and catches up on a later run.

Any failure nobody planned for, such as git being busy with another command, is saved as `error` with the message. The saved state never stays at `ok` after a run that did not finish.

One run at a time, through an OS lock that is released when the process ends. The lock, `init`, links, install steps, `upgrade` and the timers are not part of the Python model.

## `aqt-rig status`

Reads local state, never fetches, exits 0 whenever it can read.

```
$ aqt-rig status
machine   pc (profile win, windows)
repo      ~/.dotfiles on main, 5 commits not pushed (all skills, the next sync pushes them)
sync      never ran here
waiting   63 files in skills copied from other repos, 3 files outside skills
          sync never commits these, commit them yourself
apply     ok, 2 days ago
files     all generated files match their templates
skills    113 linked into claude, 113 into agents
          not linked: bank (command bank not on PATH)
upgrade   never ran here
timer     off: aqt-rig timer on
logs      ~/.local/state/aqt-rig/sync.log
```

`--brief` prints one line, and only for four cases: sync stopped, an apply step failed, a push has failed for three intervals, or no successful sync for three intervals. It is for a shell login message and for the line in the shared `AGENTS.md` that tells an agent to run it at session start.

`--json`: `schema_version`, snake_case keys, absolute paths, full commit hashes, a closed `sync.state` (`ok`, `offline`, `conflict`, `blocked`, `push-failed`, `error`, `never`), `last_ok_at` and `last_attempt_at`, apply and upgrade results, skill counts per agent, a structured `reason`, and a `hint` meant for people only. No shell commands inside JSON.

## `aqt-rig diff`

Shows how generated files differ from their templates. A file that holds a secret shows no diff at all. Exits 0, or 3 with `--exit-code` when something differs.

## `aqt-rig upgrade`

Runs `mise upgrade` and `brew upgrade --formula`. A tool is held back by pinning it where it is declared: a fixed version in `tools.toml`, or `brew pin`.

## `aqt-rig timer on|off`

A systemd user timer on Linux, a launchd agent on macOS, a Task Scheduler task on Windows. `status` reads the scheduler's live state.

## Exit codes

| Code | Meaning |
|---|---|
| 0 | Done. Also `offline`, and `status` whenever it can read |
| 1 | A step or command failed |
| 2 | Wrong usage |
| 3 | `sync` stopped safely and needs the owner. Also `diff --exit-code` with differences |
