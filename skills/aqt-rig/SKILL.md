---
name: aqt-rig
description: Operate aqt-rig, which keeps this machine and its agent skills in step with a config repository. Use when `aqt-rig status --brief` printed a line, when a sync stopped, when a skill edit did not reach another machine, or before changing files in the config repository.
---

# aqt-rig

`aqt-rig` links this machine's agent skills and dotfiles to a config repository, usually `~/.dotfiles`. A timer runs `aqt-rig sync` every hour: it commits edited own skills, takes in the remote's changes, pushes own skills, and applies. When the last upgrade is older than `upgrade.every`, that sync also runs `aqt-rig upgrade`. Edit skills in place, and sync commits and pushes the edit for every other machine.

A machine without a config repository starts one with `aqt-rig new <dir>`, which writes the example, builds its lock file and runs `git init`. Run it with `--yes` and the flags for what the owner asked, since at a terminal it otherwise opens a form; `aqt-rig new --help` lists the flags. A command works on the repo `--repo` or `$AQT_RIG_REPO` names, else on the current folder or the nearest folder above it that holds a `rig.yaml`, else on the repo `machine.yaml` remembers, else on `~/.dotfiles`. So after `cd <dir>`, `aqt-rig apply --dry-run` previews and `aqt-rig init` sets the machine up, remembers the repo and turns the timer on. The first commit and a private remote are the owner's. Until a remote exists the repo is local only: sync commits own skills and applies, fetches and pushes nothing, and ends `ok`.

## Read the state first

```sh
aqt-rig status --json
```

It never fetches and changes nothing. Read these keys:

- `sync.state` and `sync.reason` (`code`, `message`, `files`): what the last sync did and why it stopped.
- `repo.unpushed`, `repo.behind`, `repo.unpushed_own_skills_only`: the checkout compared with the remote as of the last fetch.
- `repo.local_only`: the repo has no remote, so nothing travels to other machines. That is no fault.
- `waiting.files`: changed files sync leaves alone, each with `why`.
- `apply.state`, `timer.state`, `upgrade.state`.

`hint` fields are for people. Act on `state` and `reason.code`.

When `timer.state` is `outdated`, the scheduled job differs from the one `aqt-rig timer on` would schedule now, for example because an upgrade moved the binary. Tell the owner that `aqt-rig timer on` schedules it again. On Linux, when `timer.linger` is `false`, the job runs only while the owner is logged in. Tell the owner that `sudo loginctl enable-linger <user>` runs it at boot. It needs root, so leave it to the owner.

## What each sync state means

| `sync.state` | Meaning | What you do |
|---|---|---|
| `ok` | The last run finished. | Nothing. |
| `never` | Sync has not run on this machine. | Run `aqt-rig sync`. When `timer.state` is `off`, tell the owner that `aqt-rig timer on` schedules it. |
| `offline` | The remote could not be reached. | Nothing. The next run retries. |
| `push-failed` | The commits stay local. | Nothing, unless `sync.reason.message` names a rejected credential. Then tell the owner. |
| `error` | Sync stopped on something it did not expect, such as git being busy, or it was interrupted or cut off (`reason.code` `unfinished`). | Run `aqt-rig sync` once more. If it fails the same way, report `reason.message` to the owner. |
| `blocked` | Sync touched nothing. `reason.code` says why: `not-on-branch`, `detached-head`, `no-upstream`, `operation-in-progress`, `update-refused`. | Fix the named cause, for example `git switch main` or finish the merge in progress, then run `aqt-rig sync`. `no-upstream` means a remote exists but the branch does not track it; ask the owner before `git push -u origin main`. Ask the owner before you discard any of their work. |
| `conflict` | This machine and the remote changed the same files, listed in `reason.files`. | Resolve the conflict as below. |

`waiting.files` with `why` `outside-skills`, `copied-skill` or `staged` are for the owner to commit. Sync commits a file with `why` `quiet` on its own once the quiet period has passed.

## Resolve a skill conflict

Use plain git in the config repository, then let sync continue:

```sh
cd ~/.dotfiles
git merge origin/main
# edit each file git names: keep both machines' changes unless one clearly replaces the other
git add <each resolved file>
git commit --no-edit
aqt-rig sync
```

`aqt-rig sync` pushes the merge when it changes only own skills, and exits 0. Check `aqt-rig status` afterwards: `sync` says `ok`.

## Work with the repository the way sync expects

- Merge. Never rebase the config repository, and never force-push it. Other machines already have its commits.
- Edit an own skill in place and leave the commit to sync. A skill listed in the manifest (`sync.manifest` in `rig.yaml`, by default `common/agents/upstream-skills.json`) is copied from another repository, and sync never commits it. Never edit the copy without its manifest entry: change the skill in its source repository, then copy it here again and update the manifest in the same commit.
- Run `aqt-rig apply --dry-run` to see what apply would change. Run `aqt-rig apply --overwrite <file>` only when the owner asks for that file. It replaces an app's edits with the template.
- When apply reports a path as in the way (a link into another folder, a real file or a real folder), leave it. Only the owner can replace it, by answering the question `aqt-rig apply` asks in a terminal or by running `aqt-rig init`. Either moves real files and folders aside to a `.pre-aqt-rig` path. For a generated file, the report says what a yes would do with the content the link points to.
- On a Windows account that may not make file links, `status` lists copies under `links.copied`. Such a file is a copy, not a link: an edit to it reaches the repo's working tree only when `aqt-rig apply` runs, and then waits there to be committed like any edit. When apply says the copy and the repo both changed, ask the owner which side to keep.
- A generated file that waits for values is not a failure. `status` lists it as waiting for values, and the values line of `apply` says which value is missing or invalid. An invalid value is fixed in `.env.local` by the owner; never read or edit that file yourself.
- Profiles live in `rig.ts` and the modules it imports, and `default` there names each OS's profile; `.rig/rig.lock.yaml` is what `aqt-rig build` wrote from them on this machine. It is never committed, each machine builds its own, and nobody edits it by hand. After you change a `.ts` file, run `mise exec -- tsc --noEmit` in the repository (its `mise.toml` pins `node` and `"npm:typescript"`, and mise installs them on first use), `aqt-rig apply --dry-run` (which plans from the TypeScript and writes nothing), then `aqt-rig build`, and commit only the TypeScript. When `status` says the lock file could not be built, fix what the reason names in the TypeScript, or ask the owner. A `rig.lock.yaml` at the repository root is left from an older aqt-rig; `validate` says to remove it with `git rm rig.lock.yaml`. `.rig/aqt-rig.ts` and `.rig/types/` are not committed; `aqt-rig build` writes them for `tsc`. A module imports `module` from `./$rig.ts`, which types its link and generate sources as the files of its folder that git does not ignore, so when `.rig/types/` is missing, as in a fresh clone, or after you add a file or a folder, run `aqt-rig build` before `tsc`. When `tsc` rejects a source, fix the path or add the file; never link a file git ignores. A source computed from text needs `as Source`, and `aqt-rig validate` then checks that it exists. When a push fails with `aqt-rig: refused the push of ...`, the `rig.ts` of the pushed commit does not build: fix the error it names, commit the fix, and push again; never push with `--no-verify`.
- `rig.yaml` holds only `hooks`, `sync`, `upgrade` and `skills.source`; `validate` names any other key there and where it goes in `rig.ts`. Templates use the names `.env.schema` declares, such as `{{ GIT_EMAIL }}`, plus the built-ins `os` and `user`. A value is sensitive unless the schema marks it `@sensitive=false`.
- After you edit `rig.yaml`, a `.ts` file or a template, run `aqt-rig build`, then `aqt-rig validate`, which reads the lock file the build wrote. Which agent gets which skill is the `skills` block in `rig.ts`; a leftover `common/agents/skill-profiles.json` is a problem to move into it. It runs nothing and prints every problem as `file:line: message`, with `did you mean` for a close misspelling. Fix each one and run it again until it exits 0. `--json` prints the same problems as a list of `file`, `line` and `message`.
- `.env.local` holds this machine's own values and stays out of git. Never print it. A value every machine shares lives encrypted in `secrets.sops.json`. Never read, print or write their values, and never run `varlock load` without `--agent`, since its summary shows the start of sensitive values. To add a value, declare it in `.env.schema`; for a shared one, ask the owner to run `aqt-rig secret set <name>`, and for a machine's own, to run `aqt-rig apply` in a terminal. Run `aqt-rig secret check` after changing templates, profiles or the schema. When sync stops as `conflict` on `secrets.sops.json`, keep one side with `git checkout --ours` or `--theirs` and ask the owner to set the other side's values again.
- Run `aqt-rig upgrade` only when the owner asks. `aqt-rig upgrade --dry-run` is always safe. Only the timer's sync upgrades; an `aqt-rig sync` you run does not. `aqt-rig sync --dry-run` says whether an upgrade is due.

## Exit codes

0 done (also `offline`), 1 failed, 2 wrong usage, 3 sync stopped and needs the owner (`conflict`, `blocked`).
