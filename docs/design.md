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

0. Stop as `blocked`, touching nothing, when the checkout is not on `sync.branch`, has no upstream, has a detached HEAD, or has a merge, rebase, cherry-pick or revert in progress.
1. Commit changed files under `sync.commit`, one commit per skill. A skill is a folder directly under a `sync.commit` folder; a changed file directly in a `sync.commit` folder counts as outside skills. A skill is skipped and listed as waiting when it is in the manifest, when anything of it is staged (committing would overwrite the staged version), or when it changed within the quiet period. Quiet time counts files and folders, so a fresh deletion waits too; a deleted skill folder is dated by the nearest folder above it. The commit is limited to the skill's folder, so other staged files stay out. It is unsigned, and the owner's hooks run. When the commit fails, the folder is unstaged again, so the next run does not take it for the owner's staging.
2. Fetch the upstream's remote, with prompts disabled and a timeout. Any failed fetch is recorded as `offline` with git's message, and the run exits 0.
3. Behind only: fast-forward. Ahead and behind: test the merge with `git merge-tree --write-tree`, which does not touch the working tree. On a clean test, build the merge commit from that result with `git commit-tree` and fast-forward to it. `sync` never opens a merge in the working tree, so a run cut off half-way cannot leave one behind. A conflict (`merge-tree` exit 1) is recorded as `conflict` with its files. Any refusal from git, for example a local file in the way of an incoming one or `merge-tree` refusing unrelated histories, is recorded as `blocked` with git's message; a refusal while another git command holds the index is `error`, because the next run gets past it. The fast-forward never stashes (`--no-autostash`). Both leave the tree untouched and exit 3.
4. Push only when the difference between the remote branch and the local one touches nothing but own skills. A skill is copied when the manifest lists it in the working tree or in the commit the checkout is on after step 3. Trees are compared with renames split into a deletion and an addition, not commit logs, because a log lists no files for a merge commit. The push sends that exact commit to the upstream's branch on the upstream's remote. Otherwise report how many commits wait for the owner's own push and which files outside own skills hold them. A push that fails is recorded as `push-failed`, never as `ok`, and the run goes on to step 5.
5. Run `apply` when the commit the checkout is on differs from the one the last `apply` recorded, the last `apply` failed or stopped, or the last unattended `apply` had to hold back. An unattended `apply` renders no generated file and runs no install step while any file it reads (a profile, a folder `config.yaml`, a template) has uncommitted changes. It still links skills, reports what it held back, and catches up on a later run.

Any failure nobody planned for, such as git being busy with another command, is saved as `error` with the message. The saved state never stays at `ok` after a run that did not finish: a run saves `error` ("has not finished") as soon as it holds the lock, and replaces it with its result at the end. An `apply` that stops with an error also replaces the last apply result.

Git never waits for anyone: no terminal prompt, an empty `GIT_ASKPASS` (which also skips `core.askPass` and `SSH_ASKPASS`), `GCM_INTERACTIVE=never`, and a timeout on every call. When the ssh command git would use is OpenSSH's `ssh`, whether default, `core.sshCommand`, `GIT_SSH_COMMAND` or `GIT_SSH`, sync keeps it and its arguments and adds `-o BatchMode=yes`; another program, such as plink, runs as configured and the timeout stops it. Credential helpers run as configured.

One run at a time, through an OS lock (`sync.lock` in the state folder) that is released when the process ends. A run that finds it held says so and exits 0.

`--dry-run` takes no lock and saves nothing. It fetches, then prints what it would commit, update, push and apply. The merge test writes its objects to a temporary folder, not the checkout. Instead of git's refusal it predicts a block from incoming files that have local changes, and it does not test the skills it would commit against the merge. `--no-push` does everything except the push.

Each run that is not a dry run appends its lines to `sync.log` in the state folder, which moves to `sync.log.1` past one megabyte.

Exit codes: `ok` and `offline` 0, `conflict` and `blocked` 3, `push-failed`, `error` and a failed `apply` step 1.

The lock, `init`, links, install steps, `upgrade` and the timers are not part of the Python model.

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

`waiting` is worked out from the working tree at the time `status` runs, with the same rules as step 1 of `sync`. `repo` compares with the remote as of the last fetch. `upgrade` shows "never ran here" and `timer` "unknown" until those commands exist.

`--brief` prints one line, and only for four cases: sync stopped (`conflict` or `blocked`), an apply step failed or stopped, a push has failed for three intervals, or no successful sync for three intervals. Intervals are `sync.every`, and they are measured in time, from the first failed push and from the last `ok` (or the first run, when none was ok), so a timer that stopped running counts too. It is for a shell login message and for the line in the shared `AGENTS.md` that tells an agent to run it at session start.

`--json`: `schema_version`, snake_case keys, absolute paths, full commit hashes, a closed `sync.state` (`ok`, `offline`, `conflict`, `blocked`, `push-failed`, `error`, `never`), `last_ok_at` and `last_attempt_at`, apply and upgrade results, skill counts per agent, a structured `reason` (`code`, `message`, `files`), and a `hint` meant for people only. No shell commands inside JSON. The Go types in `internal/status` are the schema, and a test fails when a key changes.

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
