# Codes and states

Every value below is stable: act on it. Each set is closed unless its section says it is open, and an open section says what a value it does not list means. A `message`, `hint` or line `text` beside it is for people and may change between releases.

## Exit codes

| Code | Means | What you do |
|---|---|---|
| 0 | Done. Also a sync that ended `offline`, and `status` whenever it can read the state. | Nothing. |
| 1 | A step or the command failed. | Read the `fail` lines and `error`, fix what they name, and run the command again. |
| 2 | Wrong usage, such as a missing flag, or a command that would ask a question without a terminal. | Read `aqt-rig <command> --help` and pass the flags it needs. |
| 3 | Stopped safely and needs a person: `sync` on `conflict` or `blocked`; a command that changes the machine while a rollback holds it; `init`, `apply` or `diff` on a checkout whose pin this release does not meet; `self-upgrade` to a release the pin does not allow, to an older one the pin does not name, or when mise did not install this aqt-rig; `apply`, `sync`, `timer on`, `tools`, `upgrade`, `self-upgrade` or `module add` on a repo found from the current folder that was not chosen, and `init` there while `machine.yaml` remembers another repo; `validate` that found no problem in such a repo, where Varlock, git and tsc did not run; `diff --exit-code` or `plan --from <profile> --exit-code` with differences; `apply --require-values` when a file or step waits for values or Varlock gave none; `module add` or `module update` with something only a person can merge. | For sync, act on `sync.reason.code`. For a rollback hold, follow that section in `sync.md`. For a pin, follow the pinned release there. For a repo that was not chosen, pass `--repo <path>` when the owner means that repo. Otherwise read the command's lines. |

## `error_code`

Read `error_code` when present. A release pin can set it even when the command explained the refusal in `lines` and omitted `error`. Other failures can omit the code. This set is open: a later release can add a code, and a code not listed here means the same as no code.

| Code | Means | What you do |
|---|---|---|
| `usage` | Wrong usage, exit code 2. | Read `aqt-rig <command> --help` and pass the flags it needs. |
| `lock-held` | Another aqt-rig run holds the lock. | Run the command again when that run ends. |
| `profile-unknown` | The repo does not declare the profile this machine uses. | Tell the owner. Only `aqt-rig init --profile <name>` gives the machine another profile. |
| `unknown-file` | `--overwrite` or `diff` named a path that is no generated file. | Name the file by its target, as `~/.gitconfig`, or by its absolute path. |
| `rig-version` | The checkout requires a different Rig release, or does not allow the one `self-upgrade` was asked for. | Follow the pin in `rig.yaml`. |
| `config-invalid` | The configuration could not be loaded. | Run `aqt-rig validate`. |
| `no-repo` | Rig could not find a repository or the selected folder has no `rig.yaml`. | Pass `--repo <path>`, or start one with `aqt-rig new`. |
| `repo-not-chosen` | The command changes the machine only from a repo the user chose, and this one was found from the current folder. | Pass `--repo <path>` when the owner means that repo. |
| `interrupted` | The run was interrupted. | Run the command again. |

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
| `rig-version-held` | failing | This aqt-rig does not meet the release `rig:` in `rig.yaml` pins, so sync and apply hold back. The message also says why the timer's sync could not install that release, when it tried. | Follow the pinned release in `sync.md`. |
| `apply-failed` | failing | The last apply failed or stopped. `apply.failed` lists what failed. | Run `aqt-rig apply --dry-run`, fix what its `fail` lines name, then run `aqt-rig apply`. |
| `repo-unreadable` | failing | `repo.error` or `waiting.error` is set: git could not read the checkout, `rig.yaml` does not load, or the repo was not chosen, so `status` ran no git. | Read the error. Run `aqt-rig validate` for a `rig.yaml` problem, and pass `--repo <path>` for a repo that was not chosen. |
| `skills-unreadable` | failing | `skills.error` is set. | Read `skills.error`, and fix or report the folder it names. |
| `file-failing` | failing | A generated file is `unreadable` or `cannot-render` in `files.differ`, so the next apply fails on it. | Act on its `difference` below. |
| `push-failing` | attention | Pushing own skills has failed for three sync intervals. | Read `sync.reason.message`. A rejected credential is for the owner. |
| `push-held` | attention | Sync has held unpushed commits for three sync intervals, because they change files other than own skills. | Tell the owner that those commits wait for their own `git push`. |
| `apply-held` | attention | Unattended applies have held back for three sync intervals, because an input such as `rig.ts` differs from HEAD. | Tell the owner which files `aqt-rig apply --dry-run` names. Sync applies again once each is committed or restored. |
| `sync-overdue` | attention | No sync has succeeded for three sync intervals. | Read `timer.state` and `sync.state`, then run `aqt-rig sync`. |
| `in-the-way` | attention | Something is in the way of a link, a generated file or a skill link, also a file an app put in place of a link since the last apply, or an agent's skills folder links somewhere else. | Leave it, and tell the owner. Only a person at a terminal replaces it (see `files.md`). |
| `undo-waiting` | attention | An unattended apply left the undo of a step, listed in `apply.undo_waiting`. | Show the owner the list. `aqt-rig apply` run by hand runs the undos. |
| `waiting-for-values` | attention | A generated file waits for values. | Follow `values.md`. |
| `files-unchecked` | attention | `files.error` is set: status could not compare the files with the config, such as for an unknown profile or values that do not load. | Read `files.error`, then run `aqt-rig validate`. |
| `timer-off` | attention | Nothing syncs this machine on a schedule. | Tell the owner that `aqt-rig timer on` schedules it. |
| `timer-outdated` | attention | The scheduled job differs from the one `aqt-rig timer on` would schedule now, such as one the owner edited, or one an `apply` or `sync` started by hand did not move after an upgrade. | Tell the owner that `aqt-rig timer on` schedules it again. |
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
| `detached-head` | HEAD is detached. | Check for a rollback hold first (see `sync.md`), and under one switch nothing. Otherwise switch to `sync.branch` with `git switch <branch>`, then run `aqt-rig sync`. |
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

## `sync.shared_settings[].state`

Each entry is a key that `sync()` wraps whose value an app changed on this machine, as `file` and `key`. No entry holds the value.

| State | Means | What you do |
|---|---|---|
| `shared` | The last sync committed and pushed the app's value, and every machine takes it on its next sync. | Nothing. |
| `conflict` | The repo's value changed too, so the app's value stays on this machine only. | Tell the owner. `aqt-rig apply --overwrite <file>` takes the repo's value, and only the owner decides that. |
| `held` | The last sync did not share the value, for the `reason` below. | Act on the reason. |

## `sync.shared_settings[].reason`

| Reason | Means | What you do |
|---|---|---|
| `config-unpushed` | This machine has config commits that sync does not push, and a shared value goes out only after them. | Tell the owner that those commits wait for their own `git push`. |
| `no-push` | The sync ran with `--no-push`. | Nothing. The next sync without it shares the value. |
| `push-failed` | The push of the value failed. | Nothing. The next sync tries again. |
| `not-allowed` | The app's value is not one that `sync()` allows at that key. | Tell the owner. Add the value to the choices in `rig.ts`, or set the app back. |
| `no-commit` | The repo has no commit yet. | Nothing until the owner's first commit. |
| `sign-by-hand` | git config sets `commit.gpgSign`, and the timer signs only through git's own `ssh-keygen` from a key file without a passphrase or agent: here git config names OpenPGP or X.509, a `gpg.ssh.program` or `gpg.ssh.defaultKeyCommand`, or a key that needs a passphrase or the agent, or the machine runs Windows. | Tell the owner. `aqt-rig sync` that the owner starts at a terminal signs and shares it. Do not run it yourself: without a terminal the signature fails as `sign-failed`, and with one the signer may wait for a passphrase. |
| `sign-failed` | git config sets `commit.gpgSign`, and git could not sign the commit, as when the key needs a passphrase and no agent holds it. Sync never shares the value unsigned instead. | Tell the owner. The next sync tries again once git can sign without asking. |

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
| `differs` | The file holds something other than what the profile wants. | Run `aqt-rig diff <file>`. The next apply or sync puts back an enforced key someone changed. When apply keeps a key or file someone changed, show the owner and leave it. |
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

## `apply` `items[].kind`

`apply --json` lists in `result.items` what the run decided, or a dry run would, for each target, in order (see `files.md`).

| Kind | Means |
|---|---|
| `file` | A generated file. `target` is as `rig.ts` writes it, `path` absolute. |
| `link` | A link from the home folder into the repo. |
| `skill` | A skill link, with the `agent` whose folder holds it. |
| `skills-folder` | An agent's skills folder as a whole, which failed before any of its skill links. |
| `step` | An install step, by its name in `target`. |
| `clean` | A `clean` call whose condition kept it from running, with its `folders`. |

## `apply` `items[].action`

| Action | Means | What you do |
|---|---|---|
| `none` | The target already is as the profile wants. | Nothing. |
| `create` | Apply writes or links what is not there yet. | Nothing. |
| `update` | Apply writes a new value or points a link at the repo again. | Nothing. |
| `keep` | Apply keeps what is there, for the `reason`. | See the reason. |
| `give-back` | Apply gives back what was there before it wrote, since the plan no longer declares it. | Nothing. |
| `remove` | Apply removes a link or file it made, or a dead link. | Nothing. |
| `forget` | Apply drops its record and leaves what is at the path. | Nothing. |
| `run` | A step's check fails, so its command runs. | Read the step's check and command before a run. |
| `undo` | A step the plan no longer declares is undone. | Nothing. |
| `skip` | Apply leaves the target out, for the `reason`. | See the reason. |
| `wait` | The target needs values or a manual undo. | Check `reason`. |
| `fail` | The target fails, for the `reason`. | Run `aqt-rig apply --dry-run` and read its `fail` lines. |

## `apply` `items[].reason`

A key given back has its own `reason`: `line-gone`, `condition-false` or `other-profile`. A key apply puts back has `reset`. This set is open: a later release can add a reason. A reason not listed here adds nothing, so act on the item's `action` or the key's `outcome`, which stay closed.

| Reason | Means | What you do |
|---|---|---|
| `changed-outside` | An app changed what aqt-rig wrote at a key with the mode `local`. An enforced key never reports it. | Leave it. `aqt-rig diff <file>` shows it to the owner. |
| `reset` | An app changed an enforced key, and apply puts back the declared value. The key's `outcome` is `wrote`. | Nothing. If the app's value should stay, wrap the key in `local()` (see `files.md`). |
| `conflict` | Both an app and the config changed the value. | Show the owner `aqt-rig diff <file>`. Only they choose `--overwrite`. |
| `own-value` | The file held its own value before aqt-rig wrote there, or an app changed it before the key was enforced. | Leave it. A yes at a terminal, or `--overwrite`, replaces it. |
| `blocked` | The shape of the file keeps a key out. | Tell the owner; it is cleared by hand. |
| `in-the-way` | Something else is at the path. | Leave it, and tell the owner (see `files.md`). |
| `overwrite` | `--overwrite` named the file. | Nothing. |
| `waits-for-values` | A value the target needs is missing or invalid; `missing` names it. | Follow `values.md`. |
| `condition-false` | An `m.when` does not hold here, or no longer holds for a key apply gives back. | Nothing. |
| `exposes-value` | A sensitive value would reach a step's env or a condition. | Fix the call in the TypeScript (see `values.md`). |
| `check-failed` | The step's check fails. | Nothing. |
| `check-not-run` | The repo was not chosen, so the step's check did not run. | Pass `--repo <path>` when the owner means that repo. |
| `undo-by-hand` | An unattended run leaves the undo for `aqt-rig apply` run by hand. | Tell the owner. |
| `source-missing` | The link's source is not in the repo. | Fix the call or add the file. |
| `cannot-render` | What the profile wants cannot be written into the file. | Fix the call in the TypeScript. |
| `unreadable` | The file or its records cannot be read, or the file does not parse. | Report the file to the owner. |
| `raced` | The file changed while apply ran. | Nothing. The next run decides it again. |
| `not-applied` | The file or its records could not be written. | Run `aqt-rig apply` again. |
| `line-gone` | The line that set it is gone from `rig.ts`. | Nothing. |
| `other-profile` | The machine took another profile, which does not declare it. | Nothing. |
| `not-declared` | The profile no longer asks for the link. | Nothing. |
| `dead-link` | A dead link into the repo in a folder `clean` lists. | Nothing. |
| `outside-home` | A record or a skills folder leads out of the home folder. | Tell the owner. |
| `kind-unsettled` | What aqt-rig made at the path as another kind could not be given back. | Run `aqt-rig apply --dry-run` and read its `fail` lines. |
| `command-missing` | The skill needs a command that is not on the tool path. | Tell the owner which command is missing. |
| `folder-is-link` | The agent's skills folder is a link, so no skill is linked into it. | Tell the owner (see `SKILL.md`). |
| `error` | The target failed with an error, which the lines name. | Run `aqt-rig apply --dry-run` and read its `fail` lines. |

## `apply` `items[].keys[].outcome`

`diff --json` names the same outcome as `then_code` of each leaf. This set is open: a later release can add an outcome, and an outcome not listed here means the same as `failed`.

| Outcome | Means |
|---|---|
| `wrote` | Apply writes the value, or puts it back when the key's `reason` is `reset`. |
| `found` | The file already holds the value, which aqt-rig now records. |
| `settled` | The key is as it should be. |
| `gave-back` | Apply gives back what was there before aqt-rig wrote. |
| `released` | The plan no longer declares it, and it stays as it is. |
| `own-value` | The file holds its own value, which apply keeps. |
| `changed-outside` | An app changed what aqt-rig wrote at a local key, which apply keeps. |
| `conflict` | An app and the config changed it, and apply keeps the app's. |
| `changed-since` | An app changed it since aqt-rig wrote it, and it is the app's from now on. |
| `failed` | The store could not be written. |
| `raced` | The store changed during the run. |
| `blocked` | The shape of the file keeps the key out. |

## `apply` `incomplete[]`

`result.complete` is false when `result.incomplete` names a part of the run that was not evaluated, so `items` may not say all an apply would do. This set is open: a later release can add a gap, which still makes `complete` false.

| Gap | Means | What you do |
|---|---|---|
| `values-unread` | Rig could not determine which values were available. | In a repo that was not chosen, pass `--repo <path>`. Otherwise read the `values` lines. |
| `checks-not-run` | A step's check did not run in a repo that was not chosen. | Pass `--repo <path>` when the owner means that repo. |
| `held-back` | An unattended run linked skills only. | Nothing while the owner edits. |
| `records-unread` | Rig could not read the records of previously managed files. | Check access to the state folder. |
| `skills-unread` | The skills of the profile could not be read. | Read the `skills` lines. |
| `stopped` | The run stopped with an error before it finished. | Read `error` and `error_code`. |
