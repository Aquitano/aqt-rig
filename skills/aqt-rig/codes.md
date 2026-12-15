# Codes and states

Every value below is stable and closed: act on it. A `message`, `hint` or line `text` beside it is for people and may change between releases.

## Exit codes

| Code | Means | What you do |
|---|---|---|
| 0 | Done. Also a sync that ended `offline`, and `status` whenever it can read the state. | Nothing. |
| 1 | A step or the command failed. | Read the `fail` lines and `error`, fix what they name, and run the command again. |
| 2 | Wrong usage, such as a missing flag, or a command that would ask a question without a terminal. | Read `aqt-rig <command> --help` and pass the flags it needs. |
| 3 | Stopped safely and needs a person: `sync` on `conflict` or `blocked`; `init`, `apply` or `diff` on a checkout whose pin this release does not meet; `apply`, `sync`, `timer on`, `tools`, `upgrade` or `module add` on a repo found from the current folder that was not chosen, and `init` there while `machine.yaml` remembers another repo; `validate` that found no problem in such a repo, where Varlock, git and tsc did not run; `diff --exit-code` or `plan --from <profile> --exit-code` with differences; `module add` or `module update` with something only a person can merge. | For sync, act on `sync.reason.code`. For a pin, follow the pinned release in `sync.md`. For a repo that was not chosen, pass `--repo <path>` when the owner means that repo. Otherwise read the command's lines. |

## `health.verdict`

| Verdict | Means |
|---|---|
| `ok` | No findings. |
| `attention` | The machine follows its config, but something needs a person. |
| `failing` | The machine does not follow its config. |

## `health.findings[].code`

Findings come worst first. Start with the first one.

| Code | Severity | Means | What you do |
|---|---|---|---|
| `sync-stopped` | failing | `sync.state` is `conflict`, `blocked` or `error`, so this machine takes in nothing new. | Act on `sync.reason.code` below. |
| `rig-version-held` | failing | This aqt-rig does not meet the release `rig:` in `rig.yaml` pins, so sync and apply hold back. | Follow the pinned release in `sync.md`. |
| `apply-failed` | failing | The last apply failed or stopped. `apply.failed` lists what failed. | Run `aqt-rig apply --dry-run`, fix what its `fail` lines name, then run `aqt-rig apply`. |
| `repo-unreadable` | failing | `repo.error` or `waiting.error` is set: git could not read the checkout, `rig.yaml` does not load, or the repo was not chosen, so `status` ran no git. | Read the error. Run `aqt-rig validate` for a `rig.yaml` problem, and pass `--repo <path>` for a repo that was not chosen. |
| `skills-unreadable` | failing | `skills.error` is set. | Read `skills.error`, and fix or report the folder it names. |
| `file-failing` | failing | A generated file is `unreadable` or `cannot-render` in `files.differ`, so the next apply fails on it. | Act on its `difference` below. |
| `push-failing` | attention | Pushing own skills has failed for three sync intervals. | Read `sync.reason.message`. A rejected credential is for the owner. |
| `push-held` | attention | Sync has held unpushed commits for three sync intervals, because they change files other than own skills. | Tell the owner that those commits wait for their own `git push`. |
| `apply-held` | attention | Unattended applies have held back for three sync intervals, because an input such as `rig.ts` differs from HEAD. | Tell the owner which files `aqt-rig apply --dry-run` names. Sync applies again once each is committed or restored. |
| `sync-overdue` | attention | No sync has succeeded for three sync intervals. | Read `timer.state` and `sync.state`, then run `aqt-rig sync`. |
| `in-the-way` | attention | A link, a generated file or a skill link is in the way, or an agent's skills folder links somewhere else. | Leave it, and tell the owner. Only a person at a terminal replaces it (see `files.md`). |
| `undo-waiting` | attention | An unattended apply left the undo of a step, listed in `apply.undo_waiting`. | Show the owner the list. `aqt-rig apply` run by hand runs the undos. |
| `waiting-for-values` | attention | A generated file waits for values. | Follow `values.md`. |
| `files-unchecked` | attention | `files.error` is set: status could not compare the files with the config, such as for an unknown profile or values that do not load. | Read `files.error`, then run `aqt-rig validate`. |
| `timer-off` | attention | Nothing syncs this machine on a schedule. | Tell the owner that `aqt-rig timer on` schedules it. |
| `timer-outdated` | attention | The scheduled job differs from the one `aqt-rig timer on` would schedule now, such as after an upgrade moved the binary. | Tell the owner that `aqt-rig timer on` schedules it again. |
| `timer-unknown` | attention | The scheduler could not say whether the timer is on. | Report `timer.error` to the owner. |
| `linger-off` | attention | On Linux, the job runs only while the owner is logged in. | Tell the owner that `sudo loginctl enable-linger <user>` runs it at boot. It needs root, so leave it to them. |
| `extension-failed` | attention | An extension failed in its last run, as `extensions.failed` lists. | Report its name and error to the owner. |
| `upgrade-failed` | attention | The last upgrade failed while `rig.yaml` schedules upgrades. `upgrade.failed` names the package managers. | Run `aqt-rig upgrade --dry-run` to see why. Run `aqt-rig upgrade` only when the owner asks. |
| `report-failed` | attention | The last report to the URL `machine.yaml` names did not arrive. | Report `report.error` to the owner. |

## `sync.state`

| State | Means | What you do |
|---|---|---|
| `ok` | The last run finished. | Nothing. |
| `offline` | The remote could not be reached. | Nothing. The next run tries again. |
| `conflict` | This machine and the remote changed the same files, which `sync.reason.files` lists. | Resolve the conflict as `sync.md` says. |
| `blocked` | Sync stopped before it took anything in. Commits it already made of own skills or marked files stay local and unpushed. | Act on `sync.reason.code` below. |
| `push-failed` | The commits stay local. | Nothing, unless `sync.reason.message` names a rejected credential. Then tell the owner. |
| `error` | Sync stopped on something it did not expect, or did not finish. | Act on `sync.reason.code` below. |
| `never` | Sync has not run on this machine. | Run `aqt-rig sync`. When `timer.state` is `off`, tell the owner that `aqt-rig timer on` schedules it. |

## `sync.reason.code`

| Code | Means | What you do |
|---|---|---|
| `not-on-branch` | The checkout is not on `sync.branch`. | Switch back with `git switch <branch>`, then run `aqt-rig sync`. Ask the owner before you discard any of their work. |
| `detached-head` | HEAD is detached. | Switch to `sync.branch` with `git switch <branch>`, then run `aqt-rig sync`. |
| `no-upstream` | A remote exists, but the branch does not track it. | Ask the owner before you run `git push -u origin <branch>`. |
| `operation-in-progress` | A merge, rebase, cherry-pick or revert is open in the checkout. | Finish it, or ask the owner before you abort it. Then run `aqt-rig sync`. |
| `fetch-failed` | The fetch failed, so the state is `offline`. | Nothing. The next run tries again. |
| `conflict` | The tested merge conflicts on `sync.reason.files`. | Resolve the conflict as `sync.md` says. |
| `update-refused` | Git refused to update the checkout, such as for a local file in the way of an incoming one, and `sync.reason.message` holds git's text. Or `machine.yaml` names `signers`, and incoming config is not signed by a key that file trusts, or this machine cannot check signatures; the message names the commit and its files, or the cause. | Fix what git names. Ask the owner before you move or delete their file. For a signature, never sign, pull or merge the commits yourself, and never edit `signers`: report the commit to the owner, as Signed config in `sync.md` says. |
| `rig-version` | The incoming `rig.yaml` pins a release this aqt-rig does not meet. | Follow the pinned release in `sync.md`. |
| `push-failed` | The push failed. | Nothing, unless `sync.reason.message` names a rejected credential. Then tell the owner. |
| `unfinished` | The run was interrupted or cut off. | Run `aqt-rig sync` once more. If it stops the same way, report `reason.message` to the owner. |
| `config-invalid` | The config, `machines.yaml` included, does not load, so apply could not run. When `rig.ts` does not build, sync also committed, fetched and pushed nothing. | Run `aqt-rig validate` and fix each problem it lists. When the fix is on the remote, sync cannot take it in: tell the owner to run `git pull --ff-only` in the checkout. |
| `profile-unknown` | The profile this machine should use is not declared in `rig.ts`. | Run `aqt-rig profiles` and tell the owner which profile is missing. |
| `unexpected` | A failure nobody planned for, such as git being busy. | Run `aqt-rig sync` once more. If it fails the same way, report `sync.reason.message` to the owner. |

## `waiting.files[].why`

| Why | Means | What you do |
|---|---|---|
| `copied-skill` | A file of a skill the manifest lists as copied from another repository. | Leave it for the owner. Change the skill in its source repository (see `sync.md`). |
| `quiet` | A file that changed within the quiet period. | Nothing. Sync commits it once the quiet period has passed. |
| `staged` | Something of the skill or file is staged. | Leave it for the owner to commit. |
| `outside-skills` | A file outside the folders sync commits, or in a folder without `SKILL.md`. | Leave it for the owner to commit. |
| `nested-repo` | The folder holds a git repository of its own, which sync never commits. | Tell the owner. It waits until the inner `.git` is removed. |

## `apply.state`

| State | Means | What you do |
|---|---|---|
| `ok` | The last apply finished. | Nothing. |
| `failed` | The last apply ran, and what `apply.failed` lists failed. | Run `aqt-rig apply --dry-run`, fix what its `fail` lines name, then run `aqt-rig apply`. |
| `held-back` | An unattended apply linked skills only, because an input such as `rig.ts` differs from HEAD. | Nothing while the owner edits. Sync applies again once each input matches HEAD. |
| `error` | The last apply stopped before it finished, such as on a config that does not load. | Run `aqt-rig validate`, then `aqt-rig apply --dry-run`. |
| `never` | No apply ran on this machine. | Run `aqt-rig apply --dry-run`. `aqt-rig init` sets the machine up. |

## `files.differ[].difference`

| Difference | Means | What you do |
|---|---|---|
| `differs` | The file holds something other than what the profile wants. | Run `aqt-rig diff <file>`. When apply keeps a key or file someone changed, show the owner and leave it. |
| `not-generated` | aqt-rig has not written the file yet. | Run `aqt-rig apply --dry-run`, then `aqt-rig apply`. |
| `waits-for-values` | A value the file needs is missing or invalid. | Follow `values.md`. |
| `cannot-render` | What the profile wants for the file cannot be written. | Run `aqt-rig apply --dry-run` for the reason, and fix the call in the TypeScript. |
| `unreadable` | The file on disk cannot be read, or does not parse. | Report the file to the owner, or fix its syntax when they ask. |
| `in-the-way` | A link to somewhere else, or a folder, is at the file's path. | Leave it, and tell the owner (see `files.md`). |

## `skills.agents[].not_linked[].why`

| Why | Means | What you do |
|---|---|---|
| `command-missing` | The skill needs a command, named in `command`, that is not on the tool path. | Tell the owner which command is missing. |
| `in-the-way` | Something else is at the link's path. | Leave it, and tell the owner. |
| `not-linked-yet` | The next apply links it. | Nothing, or run `aqt-rig apply`. |

## `timer.state`

| State | Means | What you do |
|---|---|---|
| `on` | The scheduler runs sync every `sync.every`. | Nothing. |
| `outdated` | The scheduled job differs from the one `aqt-rig timer on` would schedule now. | Tell the owner that `aqt-rig timer on` schedules it again. |
| `off` | Nothing syncs this machine on a schedule. | Tell the owner that `aqt-rig timer on` schedules it. |
| `unknown` | The scheduler could not be asked, or this machine has none. | Report `timer.error`, when it is set, to the owner. |

## `upgrade.state`

| State | Means | What you do |
|---|---|---|
| `ok` | The last upgrade finished. | Nothing. |
| `failed` | A package manager failed in the last upgrade. `upgrade.failed` names it. | Run `aqt-rig upgrade --dry-run` to see why. |
| `never` | No upgrade ran on this machine. | Nothing. The timer's sync runs one when it is due, if `upgrade.managers` in `rig.yaml` names a package manager. |

## `machine.aqt_rig_pin_verdict`

| Verdict | Means | What you do |
|---|---|---|
| `unpinned` | `rig.yaml` pins no release. | Nothing. |
| `matches` | This aqt-rig is the release `rig.yaml` pins. | Nothing. |
| `mismatch` | This aqt-rig is another release than the one `rig.yaml` pins, so sync and apply hold back. | Follow the pinned release in `sync.md`. |
| `satisfied` | This aqt-rig is at or above the minimum `rig.yaml` pins. | Nothing. |
| `too-old` | This aqt-rig is below the minimum `rig.yaml` pins, so sync and apply hold back. | Follow the pinned release in `sync.md`. |
| `dev` | This aqt-rig is a build that is no release. It applies with a warning. | Nothing. |

## `aqt-rig module outdated` state

| State | Means | What you do |
|---|---|---|
| `current` | The copy is as it was copied, and this aqt-rig ships the same module. | Nothing. |
| `behind` | The copy is as it was copied, and this aqt-rig ships another version of the module. | With the owner's agreement, run `aqt-rig module update <module>` and show them the plan it prints (see `agents.md`). |
| `edited` | The repo changed the copy, and this aqt-rig ships the module it was copied from. | Nothing. The copy is the repo's own. |
| `edited-and-behind` | The repo changed the copy, and this aqt-rig ships another version of the module. | Tell the owner. `aqt-rig module update <module>` prints the diff and exits 3, since only a person can merge the two. |
| `unknown` | This aqt-rig ships no module of that name. | Nothing. The copy stays as it is. |
