# aqt-rig

`aqt-rig` makes a machine match a private config repository: it runs install steps, renders generated files, and links files and agent skills from your home folder into the repository. A timer then keeps the skills you edit on one machine in step with every other machine, and upgrades the tools mise and Homebrew installed.

The full specification is [docs/design.md](docs/design.md).

## Install

Download the archive for your system from the [releases page](https://github.com/Aquitano/aqt-rig/releases), unpack it, and put `aqt-rig` on your `PATH`. On Linux:

```sh
tar -xzf aqt-rig_1.0.0_linux_amd64.tar.gz aqt-rig
mkdir -p ~/.local/bin && mv aqt-rig ~/.local/bin/
```

On Windows, unpack the `.zip` into a folder on your `PATH`.

With Go 1.27 or later:

```sh
go install github.com/Aquitano/aqt-rig/cmd/aqt-rig@latest
```

With mise, which installs from the GitHub releases:

```sh
mise use -g --pin github:Aquitano/aqt-rig@latest
```

Keep the version pinned. The scheduled job runs the binary by its full path, and mise keeps each version in a folder of its own, so an unpinned `aqt-rig` would move away from the job at the next `aqt-rig upgrade`.

To move to a new version, or after you move `aqt-rig` anywhere else, install it and run `aqt-rig timer on` again. The job then runs the new binary.

## Quick start

These steps take an empty machine to a running timer, starting from the example config repository in [examples/config-repo](examples/config-repo).

1. Make the example your own repository and push it to your git host:

   ```sh
   cp -r examples/config-repo ~/my-config
   cd ~/my-config
   git init -b main
   git add -A
   git commit -m "Start from the aqt-rig example"
   git remote add origin git@github.com:you/my-config.git
   git push -u origin main
   ```

2. Set the machine up. `init` clones the repository into `~/.dotfiles`, remembers the profile for your OS, applies it, and schedules `sync`, which also runs `upgrade` when one is due:

   ```sh
   aqt-rig init git@github.com:you/my-config.git
   ```

   You see one line per step, file, link and agent, then a `timer` line for `aqt-rig-sync`, and last `done     this machine is set up`.

3. Check the machine:

   ```sh
   aqt-rig status
   ```

   The `apply` line says `ok, just now`, the `skills` line says `2 linked into agents, 2 into claude`, and the `timer` line says `on`.

Run step 2 on every other machine. An edit to a skill in `~/.dotfiles/common/agents/skills/review` then reaches the other machines without a pull or a push: the first sync after the quiet period commits and pushes it, and the next sync on each other machine takes it in.

On a Linux machine that nobody logs in to, such as a server, run `loginctl enable-linger` once. Without it, systemd runs the job only while you are logged in.

## Commands

Every command takes `--repo PATH`, `--home PATH` and `--no-color`. The repository defaults to `AQT_RIG_REPO`, then to the one `machine.yaml` remembers, then to `~/.dotfiles`. The home folder defaults to your own.

| Command | What it does | Example |
|---|---|---|
| `init [<git-url>] [--profile NAME] [--no-timer]` | Clones the repository when the folder is missing, writes `~/.config/aqt-rig/machine.yaml`, applies, and turns the timer on. Without `--profile` it keeps the profile the machine remembers. | `aqt-rig init --no-timer` |
| `apply [--dry-run] [--overwrite <file>...]` | Makes this machine match the checkout as it is: install steps, generated files, links, skill links, after-link steps. | `aqt-rig apply --dry-run` |
| `diff [<file>] [--exit-code]` | Shows how generated files differ from their templates. A file that holds a secret shows no diff. | `aqt-rig diff gitconfig` |
| `sync [--dry-run] [--no-push]` | Commits own skills, takes in the remote's changes, pushes own skills, and applies. The timer runs it, and the timer's sync also upgrades once `upgrade.every` has passed. A dry run is a forecast, and the real run decides. | `aqt-rig sync --dry-run` |
| `status [--json] [--brief]` | Says what this machine knows about itself, without fetching. `--brief` prints one line, and only when something needs you. | `aqt-rig status --brief` |
| `upgrade [--dry-run]` | Upgrades the tools mise and Homebrew installed, within the versions their own files allow. | `aqt-rig upgrade --dry-run` |
| `timer on\|off` | Schedules `sync`, or removes the job. | `aqt-rig timer off` |

`aqt-rig --version` prints the version, the commit and the build date.

`upgrade` leaves a tool where it is when you pin it where it is declared: give it a full version in the mise file, such as `gh = "2.102.0"`, or run `brew pin <formula>`.

## The config repository

### `rig.yaml`

`rig.yaml` sits at the root of the repository. Every key is optional.

| Key | Default | Meaning |
|---|---|---|
| `sync.branch` | `main` | The branch sync works on. On any other branch, sync stops as `blocked`. |
| `sync.every` | `1h` | How often the timer runs sync. At least `1m`. |
| `sync.commit` | `[common/agents/skills]` | Folders sync may commit by itself. Each folder directly under one that holds a `SKILL.md` is a skill. |
| `sync.manifest` | `common/agents/upstream-skills.json` | Lists the skills copied from other repositories. Sync never commits them. |
| `sync.quiet` | `10m` | Sync commits a skill only after it went this long without a change. |
| `upgrade.every` | `weekly` | How long an upgrade stays current: `daily` is a day, `weekly` seven days. The timer's first sync after that runs `upgrade`. |
| `upgrade.managers` | `[mise, brew-formulae]` | The package managers `upgrade` runs. A manager that is not installed is skipped. |

### Profiles and folder configs

A folder that holds a `config.yaml` is a folder config. Every other `.yaml` file in such a folder is a profile, named after the file. A profile names its OS and the folders it includes, in order:

```yaml
# base/win.yaml
os: windows          # linux, mac or windows
include: [base]
vars:                # optional values for templates
  editor: code
```

A machine without a remembered profile uses `lin`, `mac` or `win` for its OS.

A folder's `config.yaml` has these keys, all optional. Paths are relative to the folder. When a later folder declares the same target, its source wins.

```yaml
# base/config.yaml
install:                       # runs with bash when the check fails, which is `command -v <name>` unless given
  - name: git
    run: echo "install git with your package manager"
link:                          # a link in the home folder to a file in the repository
  ~/.editorconfig: editorconfig
generate:                      # renders the template into out/ and links the target to it
  ~/.gitconfig: gitconfig.template
clean: [~/.config]             # folders whose dead links into the repository are removed
after-link: []                 # steps that run after the links
```

A check also runs in a dry run, so it must not change anything.

Templates use `{{ name }}`, `{{ name|default }}`, and whole-line `{{ if os == "windows" }}`, `{{ elif os == "mac" }}`, `{{ else }}` and `{{ end }}`. The values are `os`, `user`, the profile's `vars`, and the per-machine values in `secrets.yaml` at the root of the repository. Keep `secrets.yaml` out of git. At a terminal, `apply` asks for a missing value and saves it there. A value whose name contains `token`, `password` or `secret` never appears in any output.

When an app edits a generated file, `apply` keeps the edit. For JSON it merges the template's changes key by key. `aqt-rig diff` shows what differs, and `aqt-rig apply --overwrite <file>` replaces the file with the template.

### Skills

Each folder in `common/agents/skills` that holds a `SKILL.md` is a skill. `common/agents/skill-profiles.json` names the agents, and `apply` links each skill into `~/.<agent>/skills`:

```json
{
  "claude": {"exclude": []},
  "agents": {"exclude": ["pdf-*"]},
  "requires": {"pdf-tools": "pdftotext"}
}
```

`exclude` lists name patterns an agent leaves out. `requires` links a skill only where its command is on the tool path.

## How sync decides what to commit and push

Each run goes through these steps:

1. Sync stops as `blocked`, touching nothing, when the checkout is not on `sync.branch`, has no upstream, has a detached HEAD, or has a merge, rebase, cherry-pick or revert in progress.
2. It commits each changed own skill in a commit of its own. It leaves a skill alone when the manifest lists it, when part of it is staged, or when it changed within `sync.quiet`. It never commits a file outside the `sync.commit` folders.
3. It fetches. When the remote cannot be reached, the run ends as `offline` and exits 0.
4. It fast-forwards, or merges in memory when both sides have new commits. A conflict or a refusal from git ends the run as `conflict` or `blocked`, with the working tree untouched.
5. It pushes only when everything between the remote branch and the local one is own skills. Otherwise `status` says how many commits wait for your own push.
6. It applies when the checkout moved, or when the last apply failed or was held back.

## When `status` reports a stopped sync

Run `aqt-rig status` first. Its `sync` line names the state, the reason and the files.

**`conflict`**. This machine and the remote changed the same files. Merge them yourself, then let sync continue:

```sh
cd ~/.dotfiles
git merge origin/main
# fix the files git names, then:
git add common/agents/skills/review/SKILL.md
git commit --no-edit
aqt-rig sync
```

**`blocked`**. Sync changed nothing because of what the reason names. Fix that and run `aqt-rig sync`. For example, run `git switch main` when the checkout is on another branch, finish or abort a merge or rebase in progress, or commit or move a local file that is in the way of an incoming one.

**`push-failed`**. The commits stay local, and the next sync tries the push again.

**`offline`** and **`error`**. The next sync tries again. A sync you interrupt ends as `error` too, with the code `unfinished`, and an `apply` you interrupt stops at the next install or after-link step, never halfway through linking, and runs again on the next sync. `aqt-rig status --brief` prints a line once no sync succeeded for three intervals.

Never rebase the config repository. A rebase rewrites commits the other machines already have.

## Exit codes

| Code | Meaning |
|---|---|
| 0 | Done. Also a sync that was `offline`, and `status` whenever it can read the state |
| 1 | A step or command failed |
| 2 | Wrong usage |
| 3 | Sync stopped safely and needs you (`conflict`, `blocked`). Also `diff --exit-code` with differences |

## For coding agents

[skills/aqt-rig/SKILL.md](skills/aqt-rig/SKILL.md) teaches an agent to read `status --json`, act on each sync state, and resolve a skill conflict.

## Development

```sh
mise install
mise run check
mise run release-check
```
