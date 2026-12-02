# `aqt-rig` design

`aqt-rig` configures a machine from one git repository on Linux, macOS, and Windows. It runs install steps, renders templates, links dotfiles and agent skills, syncs your own skills every hour, and upgrades mise tools and Homebrew formulae on a schedule.

## Pieces

A config repository holds `rig.yaml` with the profiles, folder `config.yaml` files, templates, `.env.schema` with every value the templates use, and shared agent skills. Machine-specific values stay out of git in `.env.local` at the repository root. Per-machine configuration lives in `~/.config/aqt-rig/machine.yaml`, which stores the repository path and active profile. Saved run results, template bases, recorded links, locks, and `sync.log` live in `~/.local/state/aqt-rig/`.

```text
┌────────────────────────────────────┐   ┌─────────────────────────────────┐
│ Config repository                  │   │ Machine config and state        │
│  rig.yaml: profiles, sync, upgrade │   │  ~/.config/aqt-rig/machine.yaml │
│  .env.schema, secrets.sops.json    │   │  ~/.local/state/aqt-rig/        │
│  folder config.yaml files          │   │    state.json, bases/, *.lock,  │
│  templates, common/agents/skills/* │   │    sync.log                     │
│  skill-profiles.json               │   │  .env.local (repo, ignored)     │
│  upstream-skills.json              │   └────────────────┬────────────────┘
└─────────────────┬──────────────────┘                    │
                  │                                       │
                  └───────────────────┬───────────────────┘
                                      ▼
                       ┌─────────────────────────────┐
                       │           aqt-rig           │
                       └──────────────┬──────────────┘
                                      │
          ┌───────────────────────────┼───────────────────────────┐
          ▼                           ▼                           ▼
┌───────────────────┐       ┌───────────────────┐       ┌──────────────────┐
│ Home folder       │       │ Generated files   │       │ Scheduler job    │
│  dotfiles links   │       │  written to their │       │  aqt-rig-sync    │
│  ~/.<agent>/      │       │  home targets     │       │  systemd,        │
│    skills/* links │       │  bases saved in   │       │  launchd, or     │
│                   │       │  state folder     │       │  Task Scheduler  │
└───────────────────┘       └───────────────────┘       └──────────────────┘
```

A profile in `rig.yaml` selects an OS and an ordered list of folders. When two folders declare the same target path, the later folder wins. `aqt-rig` records every home link it creates or replaces in `state.json`, so switching profiles removes links the old profile made while leaving links created outside `aqt-rig` untouched.

## One apply run

`aqt-rig apply` makes the machine match the current checkout without fetching, committing, or merging. It records the starting `HEAD` commit so commits arriving mid-run still trigger a later apply.

```text
┌────────────────────────────────────────────────────────────────────────┐
│ prepare: load profile, folder configs, and HEAD commit                 │
└───────────────────┬────────────────────────────────────┬───────────────┘
                    │ normal run, or clean inputs        │ unattended +
                    ▼                                    │ uncommitted
┌──────────────────────────────────────────┐             │ config/template
│ 1. install steps                         │             ▼
│    check first; run with bash if failed  │   ┌─────────────────────────┐
└───────────────────┬──────────────────────┘   │ held back               │
                    ▼                          │  run skill links only   │
┌──────────────────────────────────────────┐   │  record held-back files │
│ 2. link unit (not split by interrupt)    │   └────────────┬────────────┘
│    a. create, relink, clean home links   │                │
│    b. link skills into ~/.<agent>/skills │                │
└───────────────────┬──────────────────────┘                │
                    ▼                                       │
┌──────────────────────────────────────────┐                │
│ 3. after-link steps                      │                │
│    skipped if any link failed            │                │
└───────────────────┬──────────────────────┘                │
                    ▼                                       │
┌──────────────────────────────────────────┐                │
│ 4. generated files                       │                │
│    load values: one varlock load over    │                │
│    .env.schema, .env.local, shared       │                │
│    values; profile vars win; ask for     │                │
│    missing ones; render templates into   │                │
│    home targets                          │                │
└───────────────────┬──────────────────────┘                │
                    ▼                                       │
┌──────────────────────────────────────────┐                │
│ 5. remind if own skills are uncommitted  │                │
└───────────────────┬──────────────────────┘                │
                    │                                       │
                    └───────────────────┬───────────────────┘
                                        ▼
┌────────────────────────────────────────────────────────────────────────┐
│ save apply result (and recorded links if a unit ran) to state.json     │
└────────────────────────────────────────────────────────────────────────┘
```

Install steps and after-link steps run in bash on an extended tool path that includes mise shims, Homebrew, and WinGet links. Generated files come last, so a `varlock` and `sops` that an after-link step installs can load their values on a new machine; a step whose check reads a generated file sees it one run later. An interrupt stops `apply` between phases, never halfway through one. In an unattended run, uncommitted edits to `rig.yaml`, a folder `config.yaml`, a template, `.env.schema`, or `secrets.sops.json` cause `apply` to hold back and update only skill links.

## One sync run

`aqt-rig sync` keeps your own skills aligned across machines while leaving every other git change to you. It takes `sync.lock`, marks the run unfinished in `state.json`, and replaces that mark when it finishes.

```text
┌─────────────────────────────────────┐
│ take sync.lock (if held, exit 0)    │
│ mark run unfinished in state.json   │
└──────────────────┬──────────────────┘
                   ▼
┌─────────────────────────────────────┐   wrong branch, detached HEAD,
│ 0. ready check                      ├──▶no upstream, or git op open:
└──────────────────┬──────────────────┘   stop as blocked (exit 3)
                   ▼
┌─────────────────────────────────────┐
│ 1. commit changed own skills        │   skips manifest, staged, and
│    one commit per quiet skill       │   skills edited within sync.quiet
└──────────────────┬──────────────────┘
                   ▼
┌─────────────────────────────────────┐   remote unreachable:
│ 2. git fetch upstream               ├──▶stop as offline (exit 0)
└──────────────────┬──────────────────┘
                   ▼
┌─────────────────────────────────────┐   merge-tree exit 1:
│ 3. update checkout                  ├──▶stop as conflict (exit 3)
│    behind only: fast-forward        │
│    both ahead: merge-tree in memory │   git refusal (file in the way):
│    then commit-tree + fast-forward  ├──▶stop as blocked (exit 3)
└──────────────────┬──────────────────┘
                   ▼
┌─────────────────────────────────────┐   diff touches other files:
│ 4. push gate (reload rig.yaml)      ├──▶hold push and report count
│    diff remote..local trees         │
│    own skills only: push (no tags)  │   push fails: record push-failed
└──────────────────┬──────────────────┘   (exit 1) and continue to step 5
                   ▼
┌─────────────────────────────────────┐
│ 5. run unattended apply if needed   │   runs if never applied, skills
│    save final state to state.json   │   committed, HEAD moved, or last
└─────────────────────────────────────┘   apply failed or held back
```

A repo with no remote at all passes step 0 as local only: sync runs step 1, skips steps 2 to 4, runs step 5, and ends `ok`. Before the branch has its first commit, step 1 commits nothing. Step 1 commits only folders directly under `sync.commit` that contain a regular `SKILL.md` file and are not listed in `sync.manifest`. Step 3 never opens a merge in the working tree, never stashes, and never overwrites local or ignored files. When `git merge-tree --write-tree` finds a conflict, `sync` records the conflicting paths, leaves the working tree untouched, and exits 3. Step 4 compares the remote and local trees rather than commit logs, because a commit log lists no files for a merge commit.

## Generated files

Templates render straight into their targets in the home folder. Desktop applications often rewrite their own settings files, so `aqt-rig` stores the last rendered template as a base in `~/.local/state/aqt-rig/bases/` and compares three versions on each run.

```text
┌────────────────────┐   ┌────────────────────┐   ┌──────────────────────┐
│ Template in repo   │   │ Stored base        │   │ Live file at target  │
│ rendered with vars │   │ last rendering in  │   │ (or what a link into │
│ into new text      │   │ state/bases/<name> │   │ the repo holds)      │
└─────────┬──────────┘   └─────────┬──────────┘   └──────────┬───────────┘
          │                        │                         │
          └────────────────────────┼─────────────────────────┘
                                   ▼
                 ┌───────────────────────────────────┐
                 │ compare live, rendered, and base  │
                 └─────────────────┬─────────────────┘
                                   │
       ┌───────────────────────────┼──────────────────────────┐
       ▼                           ▼                          ▼
┌─────────────────┐       ┌──────────────────┐       ┌───────────────────┐
│ Only template   │       │ Only live file   │       │ Both changed      │
│ changed         │       │ changed          │       │                   │
│                 │       │                  │       │ non-JSON: keep    │
│ rewrite file    │       │ keep live file   │       │ live, report wait │
│ update base     │       │ report app edit  │       │                   │
└─────────────────┘       └──────────────────┘       │ JSON: merge by    │
                                                     │ key against base  │
                                                     └─────────┬─────────┘
                                                               ▼
                                          ┌──────────────────────────────┐
                                          │ JSON key merge rules         │
                                          │  app only:      keep app     │
                                          │  template only: use template │
                                          │  both changed:  keep app,    │
                                          │                 report key   │
                                          │  base = new rendering        │
                                          └──────────────────────────────┘
```

The stored base always holds the template rendering, never the merged file, so future template updates keep earlier application edits. JSON merges recurse on objects, treat arrays and scalars as single values, and compare numbers as written rather than as floating point. A link at a target that points into the repository, such as one into the `out/` folder earlier versions rendered into, holds the live version: `apply` replaces it with a real file holding that content. A link to anywhere else, or a folder, is in the way and kept until someone answers yes at a terminal.

## Timer and upgrades

`aqt-rig timer on` registers one job named `aqt-rig-sync` that invokes the binary by its absolute path with `--home`, `--repo`, and `sync --scheduled`. Upgrades have no separate timer.

```text
┌────────────────────────────────────────────────────────────────────────┐
│ Scheduler job: aqt-rig-sync (every sync.every, default 1h)             │
│  Linux: systemd user timer   macOS: launchd   Windows: Task Scheduler  │
│  runs: <abs-path>/aqt-rig --home <home> --repo <repo> sync --scheduled │
└───────────────────────────────────┬────────────────────────────────────┘
                                    ▼
┌────────────────────────────────────────────────────────────────────────┐
│ 1. sync (holds sync.lock, appends to sync.log)                         │
│    unattended limits: 2m check, 30m step; 2h Task Scheduler cap (Win)  │
└───────────────────────────────────┬────────────────────────────────────┘
                                    │ unless lock held, state I/O failed,
                                    │ or run interrupted
                                    ▼
┌────────────────────────────────────────────────────────────────────────┐
│ 2. check if upgrade is due                                             │
│    never ran, or elapsed >= upgrade.every (daily 1d / weekly 7d),      │
│    or elapsed >= 1d after a run where a manager failed                 │
└───────────────────┬────────────────────────────────────┬───────────────┘
                    │ not due                            │ due
                    ▼                                    ▼
       ┌─────────────────────────┐          ┌────────────────────────────┐
       │ exit with sync's code   │          │ 3. upgrade (upgrade.lock)  │
       └─────────────────────────┘          │    mise, brew-formulae     │
                                            │    1h limit per call       │
                                            │    read before and after   │
                                            │    append to sync.log      │
                                            │    keep sync's exit code   │
                                            └────────────────────────────┘
```

A manual `aqt-rig sync` never runs `upgrade`. During an upgrade, `aqt-rig` reads installed tool versions before and after calling `mise` and `brew`, logs each changed version to `sync.log`, and keeps `sync`'s exit code even if a package manager fails.

See [docs/spec.md](spec.md) for every rule and [docs/reference.md](reference.md) for configuration keys and commands.
