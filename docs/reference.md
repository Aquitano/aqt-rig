# `aqt-rig` reference

This document covers installation, config repository format, commands, sync rules, generated files, timers, status, recovery, and exit codes. For the full specification, see [docs/design.md](design.md). For a working starter repository, see [examples/config-repo](../examples/config-repo).

## Install

Until the first release, install from source with Go 1.27 or later:

```sh
go install github.com/Aquitano/aqt-rig/cmd/aqt-rig@latest
```

From the first release on, the [releases page](https://github.com/Aquitano/aqt-rig/releases) publishes archives for Linux, macOS, and Windows, each for amd64 and arm64. Unpack the archive for your platform and place `aqt-rig` on your `PATH`. On Linux:

```sh
tar -xzf aqt-rig_<version>_linux_amd64.tar.gz aqt-rig
mkdir -p ~/.local/bin && mv aqt-rig ~/.local/bin/
```

On Windows, unpack the `.zip` archive into a folder on your `PATH`.

mise can also install from GitHub releases:

```sh
mise use -g --pin github:Aquitano/aqt-rig@latest
```

Keep the version pinned in mise. The scheduled job invokes the binary by its absolute path, and mise installs each version into a separate directory, so an unpinned `aqt-rig` would move away from the job during the next `aqt-rig upgrade`. After you upgrade or move `aqt-rig` to a new path, run `aqt-rig timer on` again so the scheduled job points at the new binary.

## Quick start from the example repository

1. Write the example into a new git repository, then commit it and push it to your remote:

   ```sh
   aqt-rig new ~/.dotfiles
   ```
2. Preview what `aqt-rig` would do without changing anything:

   ```sh
   aqt-rig --repo <path-to-repo> apply --dry-run
   ```

3. Set the machine up. `init` uses the checkout at the repository path (`--repo`, `AQT_RIG_REPO`, `machine.yaml`, else `~/.dotfiles`), or clones it there from the URL on a machine that has none, saves the profile for your OS in `~/.config/aqt-rig/machine.yaml`, applies it, and registers the hourly sync job:

   ```sh
   aqt-rig init <git-url>
   ```

4. Inspect the machine state:

   ```sh
   aqt-rig status
   ```

Run `aqt-rig init <git-url>` on every other machine. Edits to an own skill under `~/.dotfiles/common/agents/skills/` then commit and push on the first sync after the quiet period, and each other machine takes them in on its next sync.

## Config repository layout

This is the structure of [examples/config-repo](../examples/config-repo):

```text
config-repo/
├── rig.yaml                     settings for sync and upgrade
├── .gitignore                   keeps out/ and secrets.yaml out of git
├── base/
│   ├── config.yaml              install steps, links, and generated files
│   ├── editorconfig             linked to ~/.editorconfig
│   ├── gitconfig.template       rendered into out/, then linked to ~/.gitconfig
│   ├── lin.yaml                 profile for Linux
│   ├── mac.yaml                 profile for macOS
│   └── win.yaml                 profile for Windows
└── common/agents/
    ├── skill-profiles.json      which agent gets which skills
    ├── upstream-skills.json     skills copied from other repositories
    └── skills/
        ├── review/SKILL.md      your own skill, which sync commits and pushes
        └── pdf-tools/SKILL.md   a copied skill, which sync never commits
```

Machine-local files live outside the repository:

- `~/.config/aqt-rig/machine.yaml` stores the repository path and profile for this machine.
- `~/.local/state/aqt-rig/` stores saved results, generated file bases, recorded links, lock files, `sync.log`, and on Windows the Task Scheduler XML definitions.

## `rig.yaml`

`rig.yaml` sits at the root of the repository. Every key is optional, and a repository without `rig.yaml` uses these defaults.

| Key | Default | Meaning |
|---|---|---|
| `sync.branch` | `main` | The branch sync works on. On any other branch, sync stops as `blocked`. |
| `sync.every` | `1h` | How often the timer runs sync. Minimum is `1m`. |
| `sync.commit` | `[common/agents/skills]` | Folders sync may commit by itself. Each folder directly under one that holds a `SKILL.md` is a skill. |
| `sync.manifest` | `common/agents/upstream-skills.json` | Lists skills copied from other repositories. Sync never commits them. |
| `sync.quiet` | `10m` | Sync commits a skill only after it has gone this long without a change. |
| `upgrade.every` | `weekly` | How long an upgrade stays current. `daily` is one day and `weekly` is seven days. After a run in which a manager failed, the next try comes after one day at most. The timer's first sync after that runs `upgrade`. |
| `upgrade.managers` | `[mise, brew-formulae]` | Package managers `upgrade` runs, in order. A manager that is not installed is skipped. |

## Profiles and folder configs

A folder that holds a `config.yaml` is a folder config. Every other `.yaml` file in that folder is a profile, named after the file. A profile sets its OS and the ordered list of folders it includes:

```yaml
os: windows          # linux, mac, or windows
include: [base]
vars:                # optional values for templates
  editor: code
```

A machine without a remembered profile uses `lin`, `mac`, or `win` for its OS.

A folder's `config.yaml` supports five optional keys. Paths are relative to the folder. When a later folder in `include` declares the same target, its source wins.

```yaml
install:                       # runs with bash when the check fails; default check is `command -v <name>`
  - name: git
    run: echo "install git with your package manager"
link:                          # links a path in the home folder to a file in the repository
  ~/.editorconfig: editorconfig
generate:                      # renders the template into out/ and links the target to it
  ~/.gitconfig: gitconfig.template
clean: [~/.config]             # folders whose dead links into the repository are removed
after-link: []                 # steps that run after linking finishes
```

Install checks also run during `--dry-run`, so checks must not modify the machine.

## Skills and `skill-profiles.json`

Each folder directly under `common/agents/skills` that holds a regular file named `SKILL.md` is a skill. `common/agents/skill-profiles.json` names the agents, and `apply` links each matching skill into `~/.<agent>/skills`:

```json
{
  "claude": {"exclude": []},
  "agents": {"exclude": ["pdf-*"]},
  "requires": {"pdf-tools": "pdftotext"}
}
```

Every top-level key other than `requires` is an agent name. `exclude` lists glob patterns of skill names that agent skips. `requires` maps a skill name to a command that must exist on the extended tool path before `apply` links that skill.

## Templates and secrets

Templates render with `{{ name }}`, `{{ name|default }}`, and whole-line `{{ if os == "windows" }}`, `{{ elif os == "mac" }}`, `{{ else }}`, and `{{ end }}` directives.

Template variables come from three sources:

1. Built-ins `os` and `user`.
2. Per-machine values in `secrets.yaml` at the root of the repository.
3. The profile's `vars`, which override `secrets.yaml`.

Keep `secrets.yaml` out of git. At a terminal, `apply` prompts for any missing variable without a default and saves the answer to `secrets.yaml`. Without a terminal, no command prompts.

Any variable whose name contains `token`, `password`, or `secret` is treated as secret. At a terminal, secret input is not echoed, secret values never appear in command output, and `aqt-rig diff` hides the diff for any file that holds a secret, or whose template or stored base uses one.

## Generated files

`apply` renders each template into `out/` in the repository and links the target in your home folder to the rendered file.

Because apps edit their own settings files, `aqt-rig` stores the last template rendering as a base and compares three versions on each run: the live file, the new template rendering, and the stored base.

- When only the template changed, `apply` rewrites the file.
- When only the live file changed, `apply` keeps the app's edit and reports it.
- When both changed and the file is JSON, `apply` merges key by key against the base. A key only the app changed keeps the app's value. A key only the template changed takes the template's value. A key both changed keeps the app's value and is reported.
- When both changed and the file is not JSON, `apply` keeps the live file and reports that a template update is waiting.

Run `aqt-rig diff [<file>]` to inspect differences, and `aqt-rig apply --overwrite <file>` to replace a generated file with its template.

## Commands

Every command accepts `--repo PATH`, `--home PATH`, `--no-color` and `--help`. The repository defaults to `AQT_RIG_REPO`, then the path stored in `machine.yaml`, then `~/.dotfiles`. The home folder defaults to your own. `aqt-rig --version` prints the version, commit, and build date.

| Command | What it does | Example |
|---|---|---|
| `new [<dir>]` | Writes [examples/config-repo](../examples/config-repo) into `<dir>`, or into the repository path above, and runs `git init` on `sync.branch`. It refuses a folder that is not empty and commits nothing. | `aqt-rig new ~/.dotfiles` |
| `init [<git-url>] [--profile NAME] [--no-timer]` | Clones the repository when the folder is missing, writes `~/.config/aqt-rig/machine.yaml`, applies, and turns the timer on. Without `--profile`, it keeps the profile the machine remembers. | `aqt-rig init --no-timer` |
| `apply [--dry-run] [--overwrite <file>...]` | Makes this machine match the checkout as it is: install steps, generated files, links, skill links, and after-link steps. | `aqt-rig apply --dry-run` |
| `diff [<file>] [--exit-code]` | Shows how generated files differ from their templates. A file that holds a secret shows no diff. | `aqt-rig diff gitconfig` |
| `sync [--dry-run] [--no-push]` | Commits own skills, takes in the remote's changes, pushes own skills, and applies. The timer's sync also upgrades once `upgrade.every` has passed. A dry run is a forecast and changes nothing besides fetching. | `aqt-rig sync --dry-run` |
| `status [--json] [--brief]` | Reports what this machine knows about itself without fetching. `--brief` prints one line only when something needs you. | `aqt-rig status --brief` |
| `upgrade [--dry-run]` | Upgrades the tools mise and Homebrew installed, within the versions their own files allow. | `aqt-rig upgrade --dry-run` |
| `timer on\|off` | Schedules `sync`, or removes the job. | `aqt-rig timer off` |

To hold a tool at its current version during `upgrade`, pin it where it is declared. Set a full version in your mise config, such as `gh = "2.102.0"`, or run `brew pin <formula>`.

## How sync stays safe

Because `sync` runs unattended every hour, it enforces strict limits on what it touches.

- **It commits only your own skills.** A skill is a folder with a `SKILL.md` directly under a `sync.commit` folder. Sync never commits files outside those folders and never commits skills listed in `sync.manifest`. Each skill gets its own unsigned commit, and your git hooks run.
- **It waits until you stop editing.** Sync skips any skill modified within `sync.quiet`, 10 minutes by default, and skips any skill that has staged changes so it never overwrites what you staged.
- **It never opens a merge in your working tree.** When only the remote has new commits, sync fast-forwards. When both sides have new commits, sync tests the merge in memory with `git merge-tree --write-tree`, builds the merge commit with `git commit-tree`, and fast-forwards to it. An interrupted run cannot leave a half-done merge behind. Sync never stashes and never overwrites local files, including ignored files.
- **A conflict stops the run.** Sync records the conflicting files, leaves the working tree untouched, and exits 3. After you merge by hand, the next sync continues normally.
- **It pushes only when all unpushed changes are own skills.** If any unpushed commit touches a file outside own skills, sync holds the push and `status` reports how many commits wait for your push. Sync never pushes tags.
- **It never waits for a person.** Git runs with prompts disabled and a timeout on every call. An OS lock in `sync.lock` allows only one sync at a time; a second sync reports that the lock is held and exits 0.

### Steps of one sync run

1. Sync stops as `blocked` and touches nothing when the checkout is not on `sync.branch`, has no upstream, has a detached HEAD, or has a merge, rebase, cherry-pick, or revert in progress.
2. Sync commits each changed own skill in its own commit. It skips skills in `sync.manifest`, skills with staged changes, and skills modified within `sync.quiet`. It never commits files outside `sync.commit`.
3. Sync fetches from the upstream remote. When the remote cannot be reached, the run ends as `offline` and exits 0.
4. Sync fast-forwards, or merges in memory when both sides have new commits. A conflict ends the run as `conflict` and a refusal from git ends it as `blocked`, leaving the working tree untouched.
5. Sync pushes only when the difference between the remote branch and the local branch touches nothing but own skills. Otherwise `status` reports how many commits wait for your push.
6. Sync runs `apply` when no apply has run on this machine yet, when it committed own skills, when the checkout moved, or when the last apply failed, stopped, or held back.

Every non-dry sync run appends its output to `~/.local/state/aqt-rig/sync.log`, which rotates to `sync.log.1` once it passes 1 megabyte.

## Platforms, timer, and time limits

`aqt-rig timer on` registers one job named `aqt-rig-sync`, which runs `sync` every `sync.every`. `init` turns it on unless you pass `--no-timer`. Upgrades have no separate job. The timer's sync runs `upgrade` when the last upgrade is older than `upgrade.every`. A manual `aqt-rig sync` never upgrades.

| System | Scheduler | When it runs |
|---|---|---|
| Linux | A systemd user timer and service in `~/.config/systemd/user` | One minute after the timer starts, then `sync.every` after each run. Runs only while you are logged in unless lingering is enabled with `loginctl enable-linger`. |
| macOS | A launchd agent in `~/Library/LaunchAgents` | When the agent loads, then every `sync.every`. |
| Windows | A Task Scheduler task | Every `sync.every` while you are logged in, on battery too. A start missed while the machine was off runs afterwards. No console window opens. |

The scheduled job runs the absolute path of the binary that ran `timer on`, with `--home` and `--repo`, so it does not depend on `PATH`.

Unattended runs stop a hanging command after these limits:

- An install step check stops after 2 minutes.
- An install step command stops after 30 minutes.
- A package manager call during an upgrade stops after 1 hour.

On Windows, Task Scheduler also ends a scheduled sync after 2 hours.

Stopping a timed-out command also ends every child process it started. `sync` always applies with these limits. A manual `apply` or `init` runs steps without them, and `upgrade` at a terminal runs without its limit.

## Status and `--brief`

`aqt-rig status` reads local state and never fetches. It prints one section each for the machine, repository, last sync, files waiting for you to commit, last apply, generated files, skill links, last upgrade, timer, and log path.

`aqt-rig status --brief` prints nothing when everything is healthy. It prints one line when sync stopped as `conflict` or `blocked`, when an apply step failed or stopped, or when any of three conditions has lasted three `sync.every` intervals: a failing push, a held push with commits still unpushed, or no successful sync at all.

```text
aqt-rig: sync stopped, conflict in common/agents/skills/review/SKILL.md; run aqt-rig status
```

Because a healthy machine prints nothing, you can put `aqt-rig status --brief` in your shell login profile or run it at the start of an agent session. `aqt-rig status --json` prints the full state as JSON with `schema_version` and `snake_case` keys.

## Recovery for each sync state

Run `aqt-rig status` first. Its `sync` line reports the state, reason, and affected files.

- **`conflict`.** This machine and the remote changed the same files. Merge them yourself, then let sync continue:

  ```sh
  cd ~/.dotfiles
  git merge origin/main
  # resolve the files git names, then:
  git add common/agents/skills/review/SKILL.md
  git commit --no-edit
  aqt-rig sync
  ```

- **`blocked`.** Sync changed nothing because of the named reason. Fix that condition and run `aqt-rig sync`. For example, run `git switch main` when the checkout is on another branch, finish or abort a merge or rebase in progress, or commit or move a local file in the way of an incoming one.
- **`push-failed`.** Your commits stay local, and the next sync retries the push. Check your git credentials if the reason names a rejected credential.
- **`offline` and `error`.** The next sync tries again. An interrupted sync ends as `error` with reason code `unfinished`. An interrupted `apply` stops before the next install or after-link step, never halfway through linking, and runs again on the next sync. `aqt-rig status --brief` warns once no sync has succeeded for three intervals.

Never rebase or force-push the config repository. Rebasing rewrites commits that your other machines already have.

## Exit codes

| Code | Meaning |
|---|---|
| 0 | Done. Also a sync that ended as `offline`, a second sync that found the lock held, and `status` whenever it can read the state. |
| 1 | A step or command failed, including `push-failed` and `error`. |
| 2 | Wrong usage. |
| 3 | Sync stopped safely and needs you, meaning `conflict` or `blocked`. Also `diff --exit-code` when differences exist. |

## Development

Development tools are pinned in `mise.toml`:

```sh
mise install
mise run check
mise run release-check
```

`mise run check` runs the linter and all tests. CI runs the tests on Linux, macOS, and Windows, and the linter on Linux. `mise run release-check` checks the GoReleaser configuration and builds all release archives into `dist/` without publishing.
