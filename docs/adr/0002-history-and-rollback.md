# 0002: History and rollback for one machine

Required 2026-12-23. The run journal, `history`, `rollback --dry-run`, a local rollback hold and `resume` are built, [as below](#what-is-built), only in Rust. The hold is intentionally small. It records the checkout, branch, target revision and profile, and whether the checkout is switching, and blocks `sync`, `apply` and `init` until `resume` reapplies the current branch. Once that run completes without a stopped phase or a failed file or link, `resume` clears the hold. Ordinary partial outcomes such as waiting values, a path in the way or an undo that waits are reported and do not keep a hold after the branch is restored. This turns the recovery part of [the proposal](../proposals/trust-and-recovery.md#recovery-without-machine-snapshots) into a requirement and says what the code has to hold to.

History counts as done when the commands below exist, their state is saved, and the tests at the end pass.

## What is built

`crates/rig-state` keeps the journal in `runs/` of the state folder, one file for each run, and `aqt-rig` writes it for every apply of a whole checkout. A run that repeats the one before it and changed nothing takes its place, so an hourly sync does not push out the last good run. An interrupted run that still saved its result counts as failed.

`rollback <run-id> --dry-run` reads the revision from Git without touching the checkout and shows which calls and steps differ and what would refuse it. On a machine with `signers` it checks [the signature of the target](#the-target-on-a-machine-with-signers). Without `--dry-run`, a clean checkout with no changed install steps is detached at the recorded commit, the normal Rust engine applies it, and the original branch is restored. The branch and shared history are unchanged. A durable hold is written before the detached checkout, so `sync`, `apply` and `init` stop until `resume` reapplies the current branch. `status` shows the hold. A target with changed install steps still refuses before any write.

## What people type

Today a bad change is reverted in Git, for every machine at once. This is for one machine that has to go back while the others stay current.

```sh
aqt-rig history                      # the last runs: when, which revision and profile, how each ended
aqt-rig rollback <run-id> --dry-run  # what would change, and what it cannot bring back
aqt-rig rollback <run-id>            # hold this machine and apply the earlier revision
aqt-rig resume                       # reapply the current branch and leave the hold
```

## Two sources, neither of them a snapshot

- **Git** holds what was declared. A rollback goes to an exact revision that this machine applied before.
- **The run journal** says which revision that was and how the run ended. It is local, holds the last 30 runs, and never leaves the machine.

An entry has an id, its start and end, the revision, the profile, the [compiled revision](0003-compiled-revisions.md), the aqt-rig version, why the revision was trusted, how many things changed, waited or were refused, and its end: complete, partial, failed or interrupted. It is written before the first change and finished after the last one, so an entry without an end is a run that was cut off. An entry says whether the checkout held just that revision. That compares what every file held when the plan was read from it, on disk and in that commit, since git lists no ignored file and no edit in one it was told to skip, and an edit can be gone again before git looks. A rollback refuses a run that is not exact, and stops before it applies when the checkout keeps such an edit.

`git replace` can show another commit, tree or file under the id that an entry names. So whether a run was exact is asked about the objects as Git stored them, in the same `git status` and the same comparison of the files the plan was read from that an apply runs anyway. An unattended apply holds back by that comparison too, in Go as well. A rollback refuses while any object is replaced, on a machine with `signers` or without, and looks again once the target is checked out. It also refuses when the release that wrote the saved plan now reads another one from that commit, which covers history from before this check. A replacement that only gives a commit other parents leaves its runs exact, but still has to go before a rollback.

An unattended sync that held back the whole plan cannot be a rollback target, even when Git calls the checkout clean. Earlier builds could mark such a run exact. Rig refuses a partial run without a compiled plan ID because it cannot distinguish that case from a run that applied some changes. For a complete run without an ID, Rig warns and uses Git.

A run ID starts with a UTC second, such as `20261223T231841Z`. More runs in that second get `-02`, `-03` and so on. The next ID follows the newest one even when the clock goes back. The `started` field keeps the actual time. Combining or expiring runs never frees an ID for a different revision. A file whose ID disagrees with its name is reported as damaged. Pruning leaves damaged entries, entries from a newer version and unrelated files alone.

The ownership records stay the only source for giving a value back. The journal never decides a write.

## Limits people must be able to see

- No secret, no value of the machine and no hash of either goes into the journal. Neither does the name of a key in a file that holds a secret. The compiled revision an entry names is a file of its own and repeats what the config repo says, such names included.
- A rollback uses the values this machine has today. An older value of a secret is gone.
- A link leads into the checkout, and that is back on its branch after a rollback. So a linked file and a linked folder, such as a skill, keep the content of the current branch. `rollback` and its `--dry-run` name every link whose content differs between the two revisions.
- A rollback runs no install step, no undo and no package manager, and starts no service. A target with a changed step is refused. When the current config cannot be read, there is nothing to compare with, so the rollback goes on and says that it does not know which steps differ. What a step did outside the files stays, and `--dry-run` lists the steps that differ between the two revisions.
- An edit by a person or an app stays, under the same rules as in every apply.
- A worker takes its policy as soon as the file changes, so an earlier one could let a job run again that was withdrawn since. A rollback therefore never changes `~/.config/argus/worker.json` or `~/.config/argus/rig-worker.json`, whatever the checkout declares: the last apply may have come from another revision. It is refused in each of these cases:
  - Applying the target would write, remove, give back or ask to replace a policy on this machine. A policy that is gone counts, and so does one whose value is missing, since nobody can tell what it would say. So does a skill whose link the target would make, replace or remove where the worker reads its policy through that skill.
  - The target declares a policy in another way than the current config, or only one of the two does. A link that leads there counts, since it shows the target while the rollback applies it.
  - A link on this machine, also one that no config declares, leads the worker to a file in the checkout that differs between the two commits or that only one of them has. Git alone would change it.
  - The current config cannot be read, and the target declares a policy or Rig cannot confirm that both policy files are absent.

  An unchanged policy allows rollback, even when another skill in the same folder changes. Rig checks these cases before switching revisions. It checks the first case again with the target's values before making any change. If this check refuses, history records the failed attempt. Rig restores the branch and clears the hold. It leaves the last apply intact so the next scheduled sync does not retry install steps on an unchanged checkout. After a successful check, rollback still skips both policy paths. A worker launched with a custom `--config` path is outside this check.
- It never pushes, never rewrites shared history, and never installs an older aqt-rig on its own. When the pin of the old revision asks for one, the rollback refuses and says so. The temporary checkout is restored even when apply fails.

## The target on a machine with `signers`

The target has to be the current commit or one before it, and a key in the signers file of today has to have signed that commit itself. It goes through the check that sync uses: the signers file alone says which key counts, and any signature that is not SSH is none. That also refuses a key that was removed since the run, a missing signers file, a git before 2.34 and a missing `ssh-keygen`. A grafts file can show another history, so here a rollback refuses while one is there, as it does everywhere for `git replace`.

Sync admits more: an unsigned commit that only changes a skill, or one whose config equals that of a signed one. A rollback cannot use that rule, since it compares with what the checkout already had, and here the whole tree of the target replaces the current one. So a run whose commit is an unsigned skill commit or merge that sync made is no target. The way back is the nearest run on a signed commit.

## The hold

A rollback that the timer undoes an hour later is none. So the machine is held first, and the hold is on disk before anything else changes.

1. Take the run lock and the locks for upgrades, extensions, global skill installs, timer changes and saving report results. Refuse if another writer holds any of them. Check that the checkout is clean, the revision is there and still trusted, and its pin accepts this aqt-rig.
2. Save the hold: the branch, target revision and profile.
3. Switch to a detached checkout at the target and apply files and links through the normal Rust engine.
4. Restore the original branch. The hold remains until `resume` succeeds.

A post-checkout hook, or the owner, can move the checkout at any of these steps. Git then still reports success. So the rollback looks where HEAD is after each switch and once more before it applies, and `resume` does the same. When HEAD is neither at the target nor on the branch, they apply nothing more, leave the checkout where it was put, keep the hold and print the command that brings it back.

While the hold is there, sync stops before fetch, upgrades or extensions, and still sends its report. Every other command that takes the run lock or the lock of upgrades refuses and names `resume`. `timer on` refuses too, and no run moves the job. The worker's separate activation remains unchanged, so this local rollback does not silently authorize an older worker policy. Only `resume` ends it. It brings the checkout back to the saved branch, applies it and removes the hold last. A release that the branch does not pin exits 3 before it applies, and the hold stays. If checkout restoration, configuration loading, a phase or a file or link write fails, the hold stays, except for an install step: the rollback ran none, and with the hold no later apply could try it again. Waiting values, paths in the way and undo-waiting steps do not count as failures. An answer that let aqt-rig replace a file does not outlive the rollback that gave the file back. `resume` keeps the file and names it, and a later normal apply can ask again, as when a line goes from `rig.ts` and comes back.

The hold says that the checkout is switching from before the first checkout until the branch is back. When a rollback was killed in between, git may have written some files of the other commit. Nothing tells those files from an edit someone made since. So `resume` changes and removes none of them. While git reports a change in a file that differs between the two commits, it names the file, keeps the hold, and prints the steps that put exactly the named files back. They touch no other file and make no commit. Sync would publish the change otherwise. Files that neither commit holds, and submodules, do not count.

Rust's `lock_to_write` and Go's `LockToWrite` take the writer's lock before checking the hold. Rollback holds all six locks while saving the marker. An upgrade also checks before reading the manager list, since `upgrade: { managers: [] }` exits before taking a lock.

The timer has its own lock because launchd can start sync during registration. Apply keeps the run lock while a step or its undo runs, but releases the skills lock so the step can run `skill install --global`. It waits for the installer to finish both folders before continuing. During a hold, Rig still sends configured reports and leaves the saved result unchanged.

Two things go on during a hold, so that it can end. `timer off` works. `self-upgrade` by hand goes to a newer release that the pin allows, since `resume` runs only on a release that the branch pins. It refuses an older one, which may not know of holds, and leaves the job, which `resume` moves once the hold is gone. The timer's sync installs no release. A hold that begins between its sync and its install is no failed install, so the next sync tries again.

A damaged marker, one of a later version and a link that leads nowhere are holds, with exit code 3 like a good one. `resume` cannot go back by them. It keeps the marker and says what to do by hand, or that a later release has to resume.

The hold names the full commit ID and the original local branch. A tag of the same name cannot stand in for that branch. When the checkout may still be switching, `resume` also requires the commit to exist and refuses Git replacements. Otherwise a comparison against a moving name such as `HEAD` could hide files left by the interrupted switch. Once the branch is back, `resume` can apply it even if Git has since pruned the historical commit.

## An older aqt-rig during a hold

Both preview and rollback check Rig's saved sync job, even if it is disabled. Missing definitions are allowed. A partial set of files, a link, an unreadable or changed definition, a different executable path or an unexpected systemd command blocks rollback with `old-writer`. Run `aqt-rig timer off` or register the current binary with `aqt-rig timer on` first. The check never runs the executable named by a different job. It cannot find jobs under other names, a scheduler registration whose files have all disappeared, or older processes already running.

Rust and Go 0.11.1 stop the same commands when `rollback.json` exists. Go has no `resume`, does not read what the marker holds and does not show it in `status`, so its message names the release that rolled back. A release made before this handshake does not know the marker and can still run during a hold. The release cutover must stop old timers and services before enabling rollback unattended. `resume` still compares the live files with the records, so it finds what an unsupported writer changed.

A later format gets a new version. An aqt-rig that meets a version it does not know treats the machine as held and changes nothing.

## What the tests cover

- [History](../../crates/aqt-rig/tests/history.rs) checks that a missing commit and an incompatible target pin stop both preview and rollback before the checkout moves. On Unix it interrupts both Git switches and runs a second scheduled sync while each checkout is in progress.
- The same suite rotates a synthetic secret used in text, INI, Git config, JSON and TOML on Unix. It checks the live files, permissions, history, compiled plans, hold, command output and report bodies. The private ownership records must still hold the values needed for recovery.
- [Upgrade](../../crates/aqt-rig/tests/upgrade.rs) runs Go and Rust on the same home, checks what happens to owner edits and verifies that Go 0.11.1 respects a hold until Rust resumes.
- [Journal](../../crates/rig-state/tests/runs.rs) checks retention, damaged entries, interrupted runs and IDs after the clock moves back.

## Remaining hardening before switching the default

- Interrupt rollback and resume at each remaining write boundary. An interruption inside Git can still need the owner to restore named files before continuing.
- Exercise the timer, upgrades and worker admission at every phase on each operating system. Verify the live scheduler registration as well as the saved job. Stop older scheduled copies before allowing a hold.
- Identify the version of a worker that is already running. A replaced executable can leave the older process finishing a job.
