# 0003: Keep what each run applied

Decided 2026-12-25, only in Rust. It adds to the run journal of [decision 0002](0002-history-and-rollback.md).

## What it is

`rig.ts` runs again on every command, so nothing said what a past run had applied except its Git commit. Now each whole-checkout run also keeps the plan it applied, a **compiled revision**: the calls of its profile as `aqt-rig plan <profile> --json` prints them, the commit, whether the checkout held just that commit, and the release that compiled it.

- It is one file in `revisions/` of the state folder, with mode 600, named by the SHA-256 of its bytes. It never changes, and a damaged one shows.
- Rig saves the plan before writing its ID to the journal entry as `compiled`. After each run it removes plans that no retained entry names. If a journal entry is damaged or from a newer release, Rig keeps the plans until it can tell which ones are still in use.
- It holds text of the config repo and the names of values, as the plan does. It holds no value of the machine. It is no source for a give-back and decides no write.
- Git stays the source of a rollback. Rig builds the plan from the commit again and compares it with the saved plan. A newer release might interpret the same `rig.ts` differently. If they differ and the same release wrote the saved one, that commit is not what the run applied, and the rollback refuses. If another release wrote it, or the saved plan is missing or damaged, both the preview and rollback warn before applying. The JSON result has the reason as `drift`. A separate `unread` field explains why Rig could not compare against the current config.
- A run must name a full commit ID. A branch, a tag or an abbreviation could lead to another commit later. If an intact saved plan and the journal disagree about the commit, the profile or whether local edits were present, both preview and rollback refuse before switching revisions.

## What people type

| Before | After |
|---|---|
| `aqt-rig plan linux` shows the calls | The same |
| Nothing names what a profile declares at a commit | `aqt-rig revision linux` prints the name, and with `--json` all of it |

`revision` only reads. Two machines on one commit, one release and one profile get the same name. In a repo nobody chose it runs no git, so it names no commit.

## What was left out

- **A cache.** Running `rig.ts` takes a few milliseconds in the Rust program, so no command reads a compiled revision instead of running it.
- **A list of dependencies between calls.** Calls run in the order `rig.ts` makes them, and nothing would read the list.
- **Sending it to Argus.** The report stays as it is.
