# 0002: History and rollback for one machine

Required 2026-12-23. Nothing of it is built. It starts once the stack of [decision 0001](0001-rust-core.md) and its checks on every system are done, and only in Rust. It turns the recovery part of [the proposal](../proposals/trust-and-recovery.md#recovery-without-machine-snapshots) into a requirement and says what the code has to hold to.

History counts as done when the commands below exist, their state is saved, and the tests at the end pass. Until then no help text, README or release note mentions them.

## What people type

Today a bad change is reverted in Git, for every machine at once. This is for one machine that has to go back while the others stay current.

```sh
aqt-rig history                      # the last runs: when, which revision and profile, how each ended
aqt-rig rollback <run-id> --dry-run  # what would change, and what it cannot bring back
aqt-rig rollback <run-id>            # go back, and hold this machine there
aqt-rig resume                       # leave the hold and follow the branch again
```

## Two sources, neither of them a snapshot

- **Git** holds what was declared. A rollback goes to an exact revision that this machine applied before.
- **The run journal** says which revision that was and how the run ended. It is local, holds the last 30 runs, and never leaves the machine.

An entry has an id, its start and end, the revision, the profile, the aqt-rig version, why the revision was trusted, how many things changed, waited or were refused, and its end: complete, partial, failed or interrupted. It is written before the first change and finished after the last one, so an entry without an end is a run that was cut off.

The ownership records stay the only source for giving a value back. The journal never decides a write.

## Limits people must be able to see

- No secret, no value and no hash of either goes into the journal. Neither does the name of a key in a file that holds a secret.
- A rollback uses the values this machine has today. An older value of a secret is gone.
- It runs no install step, no undo and no package manager, and starts no service. What a step did outside the files stays, and `--dry-run` lists the steps that differ between the two revisions.
- An edit by a person or an app stays, under the same rules as in every apply.
- It never pushes, never rewrites shared history, and never installs an older aqt-rig on its own. When the pin of the old revision asks for one, the rollback refuses and says so.

## The hold

A rollback that the timer undoes an hour later is none. So the machine is held first, and the hold is on disk before anything else changes.

1. Take the run lock. Check that the checkout is clean, the revision is there and still trusted, and its pin accepts this aqt-rig. Check that no [older aqt-rig](#an-older-aqt-rig-during-a-hold) is scheduled.
2. Save the hold: the branch and revision to come back to, the target, and the phase.
3. Withdraw the worker policy, so that no job starts from an older one.
4. Switch to a local branch at the target, without an upstream and with a name that is not the one sync works on.
5. Apply files and links. Save the phase after each step.

While the hold is there, sync, upgrades, shared values, extensions and job admission stop, and `status` and the report say why. Only `resume` ends it. It checks for edits, goes back to the saved branch and its current revision under the usual trust check, applies, and removes the hold last. If any of that fails, the hold stays.

In the code, every unattended run needs a value that only reading the hold can give, and only when there is none. A hold that cannot be read counts as a hold. Each phase is a type of its own, so a switch without a saved hold does not compile, as a write without a claim does not today.

## An older aqt-rig during a hold

A release from before the hold cannot honour it. v0.11.0, run on a checkout on such a local branch, does this:

- `sync` stops as `blocked` with the code `not-on-branch`, and moves and applies nothing.
- The timer's run of `sync` stops the same way, and then still upgrades packages when that is due and starts the extensions.
- `apply` applies the older revision that is checked out.
- It drops what it does not know from `state.json`, so the hold and the journal are files of their own.

The branch is therefore a second line and not the protection. Before a rollback saves its hold, it looks up the timer job and the worker service of this home folder and asks the program each one starts whether it knows holds. When one does not, or cannot be asked, the rollback refuses with the code `old-writer` and changes nothing. It names the job, the program and its version, and says how to go on: install this release with `aqt-rig self-upgrade`, then `aqt-rig timer on`, and update the worker. `status` checks the same during a hold and reports an older program that came back.

An older aqt-rig that a person starts by hand during a hold is not supported, and nothing can stop its `apply`. `resume` compares the live files with the records as always, so it finds what such a run changed.

A later format gets a new version. An aqt-rig that meets a version it does not know treats the machine as held and changes nothing.

## Tests it needs before it counts

- A rollback and a resume that are killed after each change to the disk, and then finished, end like ones that were not.
- The timer fires during each phase, and nothing is synced, upgraded, shared or offered.
- With a timer or a worker service that starts an older release, a rollback is refused as `old-writer` and the disk is as before.
- The binary of the last Go release runs `sync` in each phase of a hold: it stops and moves nothing. It then runs `apply`, Rust resumes, and nothing the owner had is lost.
- The target's signer was removed since, its pin does not fit, or its commit is gone: refused before any change.
- A machine with a secret in every kind of file goes back and forth, and no byte of it is in the journal, the hold, the output or the report.
- An edit made during the hold survives the resume.
- The journal stays at its limit, and a damaged entry hides no other.
