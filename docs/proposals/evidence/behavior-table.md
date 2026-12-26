# Ownership and failure cases

[Proposal](../next-generation.md) · [Current contract](../../spec.md#writing-and-giving-back) · [Probe results](README.md)

## Rules to preserve

| Observation or change | What Rig should do |
| --- | --- |
| First write into an existing regular file, including JSON or TOML | Save the ownership record and keep a separate first-write copy beside the file at a free `.pre-aqt-rig` path. A successful copy stays for the owner. |
| A value already matches | Record what was found. A later first replacement must preserve what actually preceded that replacement. |
| Whole text, INI or Git config changes outside Rig | Keep the local edit, reporting drift or conflict. Explicit overwrite can discard the edit. |
| Whole file released | Restore the record's `before` only while the live file still matches `base`. Remove a Rig-created file when appropriate. Keep outside changes. The first-write copy is independent of give-back. |
| Entire declared file is missing | Recreate from the declaration, preserving an earlier `before`. A missing file differs from a missing key. |
| A key disappears from an existing document | Use the key's policy and ownership record. An adopted enforced key is restored. A local deletion is an outside edit. Preserve unrelated keys. |
| JSON or TOML scalar, list or wrapped tree | Scalars default to enforced and lists to local. The nearest `enforce`, `local` or `sync` wrapper wins. Enforcing a tree applies to declared leaves only. |
| A declared key is released | Stop managing it and leave its current value. Only make room for a different declared path if Rig created the obstructing leaf and the live value still matches its base. Stage that release first. |
| An app and the repo both changed a shared key | Preserve the app value locally, report the conflict without printing values and decline to share it. A preference is one Git file per key. |
| A field is omitted or `undefined` | No declaration for that field. JSON `null` and `[]` are values. TOML rejects null. A missing machine reference waits for the entire file. |
| A managed file meets a nonempty object at a required leaf | Preserve the object even with consent or overwrite. A shape mismatch differs from a movable obstruction. |
| A real file or folder obstructs a link | Hold without consent. With consent move it aside and record the location. Restore only where safe. Never write into the configuration repo through a linked ancestor. |
| A dead link or link into the repo is in the way | Keep the existing replacement rules. Skill links have stricter ownership, including the documented same-name move exception. |
| A condition is false, unknown or would expose a secret | A known false condition can release a declaration. Missing facts or values wait. Refuse an exposure and record the error without revealing the value. |
| A step disappears | Undo only what Rig installed and only with a recorded undo. Scheduled sync defers removal. Preserve strict undo metadata across failed upgrades. Proposed rollback runs no step or undo. |

Do not add a generic deletion operator to solve policy revocation. A complete worker policy belongs to one owner. A shared application document can have many. See the [worker pilot](../worker-and-forge.md).

## When Rig cannot tell

The following rows name deliberate changes. The existing contract already protects many ordinary errors, such as unreadable generated files. Narrow each regression test to the affected path. Use injected faults or temporary inaccessible paths so tests can run on all three platforms.

| Code and current behavior | Proposed observable regression test |
| --- | --- |
| [Step execution](https://github.com/Aquitano/aqt-rig/blob/b69126428e1d8c9c724a17e579af086ef4a3e319/internal/steps/steps.go) treats any `Lstat` error on `exists` or `isLink` as a failed predicate. The separate public `Runner.Check` already distinguishes errors. | Deny inspection of an existing path. Neither check starts the install command. A genuinely absent path still permits it. |
| [Skill discovery](https://github.com/Aquitano/aqt-rig/blob/b69126428e1d8c9c724a17e579af086ef4a3e319/internal/config/tree.go) can return no entries after a listing failure. The resulting plan may remove a recorded link. | Deny access to a group containing an installed skill. Preserve the link and its record. Reconcile once inspection succeeds. Prevent a partial listing from proving deletion or authorization. |
| [Link inspection](https://github.com/Aquitano/aqt-rig/blob/b69126428e1d8c9c724a17e579af086ef4a3e319/internal/links/links.go) can turn errors into `Nothing` or an empty snapshot. | Fail inspection or reading a link at planning and again before execution. No create, cleanup, replacement, stale consent or record deletion. |
| [Record loading](https://github.com/Aquitano/aqt-rig/blob/b69126428e1d8c9c724a17e579af086ef4a3e319/internal/state/state.go) can treat malformed JSON as no record. | Truncate a known record or mismatch its saved target. Direct lookup and enumeration report the fault. Preserve the live file and all recoverable history. Never adopt the live content as a fresh original. |

On uncertainty the affected operation reports a hold or failure. Stop the whole run before mutation when corrupt records prevent establishing ownership or the affected scope. For a known managed worker, keep admission closed while its authority is uncertain. Distinguish the existing `settings-only` sync shortcut from a full apply and exercise both.

## Interruption and failure

[The current engine](https://github.com/Aquitano/aqt-rig/blob/b69126428e1d8c9c724a17e579af086ef4a3e319/internal/engine/run.go) stages all released addresses before declared ones, saves records around a single store write and settles a pending value on the next run. The proposed executor must preserve the following distinctions.

| Last known state | Required behavior |
| --- | --- |
| Saving the claim failed | Do not write. Surface the persistence error. |
| Claim saved, process interrupted | Compare live content with pending content. Only a match establishes a new base. Preserve `before`. |
| Entry changed after consent | Do not overwrite it. Report the race and discard consent. Restore the prior settled records if this run had already claimed the write. |
| Definite write failure before replacement | Restore the prior settled records. Account for any moved-aside folder and copy. A failure restoring records requires recovery. |
| Write succeeded, process interrupted or final save failed | Keep the saved claim, including the original and pending values. The next run reconciles what was written. Reverting to an empty record here loses the original. |
| Outcome of an external effect is uncertain | Re-observe before retrying. Hold an ambiguous, non-idempotent step for review. A file claim cannot undo arbitrary shell effects. |
| Base saved, process interrupted | A repeat converges without a second destructive write. A later give-back can still recover the original. |

**One intended difference from the current baseline.** With a blocked declaration the current Go path may settle pending state or clear enforcement. The Rust comparison projects this behavior separately. The proposed decision holds that address and preserves its record until the shape is inspectable and acceptable. Block dependent changes in the same store. Do not silently change the fingerprint to adopt this policy.

A store record also carries file creation, any moved-aside path and whether secret content has ever been written or was about to be written. Preserve the secret mark while the file remains. A preview, log, extension payload or report never receives private originals, secrets or plain hashes of secret values.
