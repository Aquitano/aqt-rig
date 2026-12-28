# Sync

## What one run does

1. Stops as `blocked`, touching nothing, when the checkout is not on `sync.branch`, has a detached HEAD, has a merge, rebase, cherry-pick or revert in progress, or has a remote the branch does not track.
2. Commits each changed own skill, one commit per skill, once its files have not changed for 10 minutes, the quiet period. An own skill is a folder that holds a `SKILL.md`, directly under the folder that `skills: { from }` of `agents()`, or an `m.skills` call, names in `rig.ts`, or in a group there. It commits a repo file or folder that a link marks with `m.link(target, source, { sync: true })` the same way. When an app saved a new file in place of such a link, sync copies it into the repo and links it again, unless the repo's file may have changed since (see Paths in the way in `files.md`). Only a link takes `sync`. While `rig.ts` does not build, sync stops here as `config-invalid` and commits, fetches and pushes nothing. Fix what `aqt-rig validate` lists; when the fix is on the remote, tell the owner to take it in with `git pull --ff-only`.
3. Fetches. When the remote cannot be reached, the run ends `offline` and the next one tries again.
4. Fast-forwards, or builds a merge commit without touching the working tree. Two machines that changed the same files end as `conflict`, and nothing in the working tree changes. With `signers` in `machine.yaml`, config that no trusted key signed stops it first (see Signed config).
5. Pushes when the difference to the remote touches only own skills and files marked `sync: true`. Any other change waits for the owner's own push.
6. Applies when the checkout moved, or the last apply failed, held back or waited for values. An unattended apply writes no file and runs no step while an input such as `rig.ts` differs from HEAD: it links skills and waits until each input matches HEAD.
7. Otherwise checks the settings: it writes only the `m.json` and `m.toml` files, so an enforced key an app changed is put back within one sync interval, with no new commit. It runs no step, makes no link and saves no apply result, so `apply` in `status --json` still describes the last full apply. `sync --json` reports it under `result.settings`, and a file that fails there makes sync exit 1. When one of those files' targets still holds a link or a file of another kind that aqt-rig recorded, as after an apply of a draft, sync runs a full apply instead, which settles it.
8. Shares what apps changed at keys that `sync()` wraps: one commit to `preferences/`, pushed before the checkout moves to it, so every machine takes the value on its next sync. A config commit of this machine that is not pushed holds it, and so does `--no-push`. With `commit.gpgSign` set in git config, git signs that commit, and a signature that fails holds the value. The timer signs only with SSH through git's own `ssh-keygen` on Linux and macOS, from a key file without a passphrase and without the SSH agent, and holds any other signed share as `sign-by-hand` for a sync someone starts at a terminal. `sync.shared_settings` in `status --json` and `sync --json` names each key and what became of it.

A repo without a remote is local only: sync commits own skills and applies, fetches and pushes nothing, and ends `ok`. Until the first commit it commits nothing.

Only the timer's sync runs `aqt-rig upgrade`, when `upgrade.managers` in `rig.yaml` names a package manager and the last upgrade is older than `upgrade.every`. Without that key the timer upgrades nothing, and `aqt-rig upgrade` run by hand upgrades mise and Homebrew formulae. An `aqt-rig sync` you run never upgrades; `aqt-rig sync --dry-run` says whether an upgrade is due when `upgrade.managers` names a package manager.

## Signed config

When `signers` in `machine.yaml` names an SSH allowed signers file, sync takes in a change to a file outside skill folders, such as `rig.ts`, a module, `rig.yaml`, `.env.schema` or an extension, only in the tree of a commit a key in that file signed. Skill commits and sync's own merges pass unsigned, but a `SKILL.md` added unsigned to a folder that already holds files is config, like the rest of that folder. Otherwise sync stops as `blocked` with `sync.reason.code` `update-refused`, takes in nothing, applies nothing and pushes nothing. It also stops so when the file cannot be read, git is older than 2.34, or `ssh-keygen` is not on the tool path.

1. Read `sync.reason.message`. It names the unsigned commit and the files it changes, or the cause.
2. When it names a cause, tell the owner what to fix.
3. When it names a commit, tell the owner. Only a person who reviewed the commit and holds a trusted key continues sync, by signing a commit that holds the config the update would give, merged with the machine's own commits if it has any. When the machine has none, an empty signed commit on top does it: `git commit --allow-empty -S`. Never sign, pull or merge it yourself: the check exists because anyone who can push could have made it.

## Files sync leaves alone

`status --json` lists them in `waiting.files`, each with `why` (see `codes.md`). A file with `why` `quiet` is committed by a later run. `outside-skills`, `copied-skill` and `staged` are for the owner to commit. `nested-repo` is a folder with a `.git` of its own, which sync never commits; tell the owner.

## Own skills and copied skills

A skill listed in the manifest, `common/agents/upstream-skills.json`, is copied from another repository, and sync never commits it. To change it, change the skill in its source repository, then copy it here again and update the manifest entry in the same commit. Never edit the copy alone.

## Resolve a conflict

Use plain git in the checkout `repo.path` of `aqt-rig status --json` names, then let sync go on in that checkout:

```sh
cd "<repo.path>"
git merge '@{upstream}'
# edit each file git names: keep both machines' changes unless one clearly replaces the other
git add <each resolved file>
git commit --no-edit
aqt-rig sync --repo "<repo.path>"
```

`aqt-rig sync` pushes the merge when it changes only own skills, and exits 0. Then `aqt-rig status --json` shows `sync.state` `ok`. Never rebase and never force-push the repo.

## A rollback hold

Rig can put this machine at an earlier revision with `aqt-rig rollback`, and holds it there. `sync`, `apply` and most other commands that change the machine then exit 3 until `aqt-rig resume`. A rollback that was cut off can leave a detached HEAD, which `resume` puts right.

1. Before you switch a branch or repair a detached HEAD, check for a hold. Look for `rollback` in `status --json`. Go 0.11.1 honors the hold but cannot display it. Check for `~/.local/state/aqt-rig/rollback.json` there. Older versions ignore the hold.
2. While there is one, leave the checkout alone and tell the owner. Never edit or remove `rollback.json`, also when a command calls it damaged.
3. `aqt-rig history` lists the runs, and `aqt-rig rollback <run-id> --dry-run` previews one. Neither changes the machine. These commands require 0.12.0 or later.
4. Run `aqt-rig resume` only when the owner wants the current branch again, and `aqt-rig rollback <run-id>` only when they ask for that run. When either refuses, show the owner its lines and do not work around it.

## The pinned release

`rig: "<version>"` in `rig.yaml` names the one aqt-rig release every machine applies the repo with, and `rig: ">=<version>"` the lowest one. `machine.aqt_rig_pin` in `status --json` is the pin this machine has to meet; after a held sync it is the pin of the incoming commit. `machine.aqt_rig_pin_verdict` says how this aqt-rig stands to it (see `codes.md`).

On `mismatch` or `too-old`, `health` has `rig-version-held`, and sync stops as `blocked` with `sync.reason.code` `rig-version`. `init`, `apply`, `apply --dry-run` and `diff` exit 3 and apply nothing, and no extension runs. Sync's own commits stay local and unpushed until then.

1. Tell the owner to run `aqt-rig self-upgrade <version>` with a release the pin allows. It installs that release through mise and moves the timer to it. Exit code 3 means that the pin refuses the release, or that mise did not install this aqt-rig, and then its lines are the steps for the owner. With `self_upgrade: on` in `machine.yaml`, the timer's sync does this itself on its next run when the pin needs a newer release than `machine.aqt_rig_version`, so wait for that run first. It never goes back to an older release: for that the owner runs the command. When `self_upgrade` in `status --json` is set, that install failed: report its `error` to the owner. The timer's sync tries again a day after `self_upgrade.at`.
2. Once `machine.aqt_rig_pin_verdict` is `matches` or `satisfied`, run `aqt-rig sync` to take in what the hold kept back. When it runs a newer release than the timer's job, or the job's binary is gone, it moves the job to it and prints a `timer` line. If `timer.state` in `status --json` is still `outdated` after that, tell the owner to run `aqt-rig timer on`.
3. Run `aqt-rig skill install --local` (or `--global`) to update an installed copy of this skill to the new release.

Never edit or remove `rig:` to match this machine. Only the owner changes the pin, with `aqt-rig pin <version>` or `aqt-rig pin --min <version>`.
