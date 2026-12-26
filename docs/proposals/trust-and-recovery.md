# Which changes a machine may accept

[Design proposal](next-generation.md) · The [signed configuration rules today](../spec.md#signed-config) are narrower than the target described here.

## A practical setup for two machines

An agent host can edit a shared skill, let the ordinary timer commit it, and have the desktop receive it automatically. That path stays available. Put configuration signing credentials on the trusted side. On every receiver that must distinguish the two writers, enroll a reviewed source and use a local configuration signer list. Protect the Git branch and signing account independently.

| Input | Current receiver with `signers` | Recommended policy |
| --- | --- | --- |
| Eligible skill folder | Can travel unsigned, including a new skill in a new folder | Keep direct exchange. No per-machine identity is implied. |
| `rig.ts`, modules, scripts, schema, extensions, pins and other configuration | The changed configuration paths must agree with the newest trusted signed trees | Keep this rule. Verify before activation and restrict dependencies as described below. |
| A link marked `sync: true` | Eligible for outgoing sync, still configuration on receipt | Keep the distinction. A linked file may be code. |
| `preferences/` | Configuration, one Git file per shared key | Keep it on the configured branch, normally `main`. Preserve choice validation, conflicts and push-before-advance. |
| Local trust roots, enrollment, holds and job isolation limits | Some controls already live in `machine.yaml` outside the repo | Keep all receiver grants outside repo control and protect them with the OS. |

Without `signers` every push writer effectively has configuration authority. The Hub's optional [GitHub integration](../../hub/README.md#connect-the-data-sources) can have contents-write permission. Creating review branches in application code does not restrict a stolen token. Restrict its repository, protect the target ref and enforce admission locally.

**Direct skill updates imply trust in the instructions agents read.** An agent following those instructions with the owner's permissions could still change files or use credentials. Keep signing keys, accessible signing agents and privileged tokens out of these sessions. Use a separate account or VM for less-trusted work. Anyone with unrestricted access as the receiver's user can potentially change that user's policy. Neither signatures nor the type system fixes this.

There is no reliable per-machine blocklist for unsigned contributions. To recover from a harmful skill, stop the relevant writer's push access, pause consumption where needed, correct the tree with a reviewed Git revert, then resume. If writers share a credential, rotate it or pause all affected access. Already loaded instructions and their effects need separate review.

## Keep skills out of configuration

An independent review reproduced a signed configuration reading JSON from an unsigned skill. The existing guide forbids that dependency, but [the import resolver](https://github.com/Aquitano/aqt-rig/blob/b69126428e1d8c9c724a17e579af086ef4a3e319/internal/rigts/engine.go) accepts ordinary in-repo JSON. A pre-push check alone cannot protect the receiver.

```ts
// Before, a skill writer can change the setting
import defaults from "./common/agents/skills/review/defaults.json";

// After, the owner moves that file to a configuration path
import defaults from "./config/review-defaults.json";

// The same call in either case
profile("linux", m => m.json("~/.review.json", defaults));
```

These are alternative imports. This example replaces a demonstrated dependency on skill contents. The same guard must also reject linking a parent such as `common/agents` when it contains a writable skill tree. Keep the intended `m.skills` links.

**Proposed guard rollout**

1. Add an audit to `validate` that names the consumer, source line and overlapping path. Inventory existing public examples and opt-in owner repos before the breaking release. No private config is needed for the published test. Move real configuration inputs outside skill roots, split parent links and update module copies as required.
2. On enrollment, take the normalized set of permitted skill roots from a reviewed local policy. For already-enrolled machines, obtain it from a reviewed prior configuration. Require local approval of a new root or a change that would reclassify trusted inputs. This avoids relying on unverified code to declare which files may execute. Keep [today's marker and group checks](https://github.com/Aquitano/aqt-rig/blob/b69126428e1d8c9c724a17e579af086ef4a3e319/internal/sync/verify.go) for deciding which changes may be unsigned. Reserve whole skill roots for dependency checks, even where individual files inside still require configuration signatures.
3. For each candidate use the union of previous and candidate roots during transitions. Reject config overlap in either direction at a path-component boundary. Check normalized repo paths, platform case aliases, link chains, junctions and ancestors. On ambiguity or inspection failure, hold. A newly added `SKILL.md` cannot exempt existing config. Reject escaping or unprovable skill links before automatic consumption.
4. Enforce at the resolver before evaluating imported code or parsing data. Cover static, computed, caught and missing imports, build and editor inputs, `script()`, `unchanged()`, linked sources and marked links, extension entry points and statically resolved dependencies, and schema files and declared includes. A caught forbidden import must still fail validation. Supply a skill-free view where a loader has implicit searches. Inspect every profile, including conditional paths. Apply at pre-push, enrollment, update, manual activation and rollback. Recheck the exact candidate before moving the live checkout.
5. The guard blocks known dependencies. Arbitrary shell, Varlock commands, plugins and Node extensions can read files dynamically with the current user's rights. No static scanner can prove independence. Trusted owners must review opaque programs. A deployment needing enforced separation must isolate or disable such programs. Do not promise that accepting a skill is safe for an unrestricted same-user agent.

Preferences can also serve as imports today. Defer independent preference writers. Before granting that permission, isolate the folder from all executable and build inputs using the same dependency rules, constrain the target and key to an existing declaration, and accept only its listed values. Preserve `sync("dark", ["dark", "light"])` and the current three-way conflict rule.

## Admit one checkout

A receiver evaluates a **candidate** derived from the tracked local state and fetched commit, including the exact tree of a tested merge. For a merge, record both parents and verify that the final tree matches the tested tree. Check source, pin, permissions, dependencies and local drift before switching. Revalidate the checkout after the switch and before applying. A failed authorization keeps the previous checkout, including its skill links. It cannot safely expose only part of one candidate. Local edits and any earlier automatic local commits remain local. The checkout move itself is not a transaction over everything already linked into a home directory.

**Preserve the current signature rule.** From the incoming history, take trusted signed commits with no newer trusted signed descendant. For each changed configuration path, require its final contents or deletion to agree with every such newest tree. A later trusted signature can approve earlier unsigned work. A subsequent unsigned skill-only commit can be the tip. A conflicting merge result needs fresh approval. This rule verifies configuration content, and does not attribute every edit to its original writer.

**Known limit.** A Git commit signature covers the commit, not the name of the branch or remote. A signed experiment descending from the accepted tip can still be replayed onto `main`. Ancestry detects some rewinds only. For the first release treat a signing key as approving configuration wherever that key is trusted. Use separate keys for experimental work and enforce branch protection. Never report ref-specific authorization on this basis.

If ref-specific approval becomes necessary, require an additional approved statement binding repository identity, target ref, exact configuration commit and policy version. Store the last accepted basis locally and reject stale statements, history rewrites and unenrolled sources. Permit a skill-only tail only after comparing its effective config with the approved tree. Use established signature verification. This extension needs separate rollout and replay tests.

**Optional signed skills come later.** Use an independent list of skill keys. Putting a skill key in the configuration signer file grants it configuration authority. In strict mode require separate authorization for the skill projection of a candidate and the configuration projection. A mixed commit or merge must satisfy both. On either failure, hold the entire candidate. Enrollment starts from a reviewed exact snapshot. Key removal affects future admission and requires review of any affected active tree. A signing failure never falls back to unsigned. Leave strict mode off where unattended signing cannot work, including today's Windows timer, or require manual signed publication.

Current `init` trusts the first clone, a manual `git pull` bypasses sync verification and live links can expose manual edits immediately. In the proposed enrolled mode, remember the repository, ref, accepted commit, policy revision and trust basis for each scope. An unexpected HEAD or dirty configuration cannot become the trusted base just because it is local. Stop automated activation and require review or a clean return to the enrolled source. Explicit local preview stays available. A managed checkout with separate OS permissions is necessary to prevent another process changing live links directly.

## Acceptance tests

| Case | Evidence today | Required result |
| --- | --- | --- |
| Untrusted config and skills in one update, later signed repair and unsigned tail | [Probe](https://github.com/Aquitano/aqt-rig/blob/b69126428e1d8c9c724a17e579af086ef4a3e319/docs/proposals/evidence/testdata/sync_test.go), s65–s66 | Keep the whole old checkout, then accept the repaired tree including skills. |
| Older signed contents reintroduced, newest signed trees disagree, or merge invents content | s67, s69 | Hold changed config until a trusted tree agrees. |
| Unreadable signer file or withdrawn configuration key | s68 and probe | No incoming activation. |
| Newly created skill, existing config reclassified as a skill, case rename and grouped marker | s70, s71, s74 | Allow genuine skills. Hold reclassification and ambiguous aliases. |
| Signed preference and failed signing | s80, s81 | Honor local signing policy. Never publish an unsigned fallback after signing failed. |
| Signed config consumes unsigned data, scripts, parent link, extension or schema | Import reproduced in review. Other paths require fixtures. | Fail validation and admission before the incoming checkout is live. |
| Signed descendant replayed from an experiment | Reproduced in review | Existing policy accepts the signature. A future ref-bound mode must reject it without the matching statement. |
| First clone, manual pull, dirty input, offline fetch, changed roots, revoked skill key and unsigned history | Partial coverage in current scenarios | Add enrollment and whole-candidate tests before enabling the new policy. Offline changes never silently enroll a source. |
| Local and remote skill edits race, same-file conflict, merge and restart | Existing sync scenarios, strict mode untested | Preserve both edits or stop for Git conflict resolution. No forced update or partial acceptance. |

## Recovery without machine snapshots

[Decision 0002](../adr/0002-history-and-rollback.md) makes this part a requirement, and holds where the two differ.

Keep a bounded local list of recent runs, initially the last 30. Store the exact source, profile, binary version, trust basis, changed addresses, waits, refusals and completion state. Record only non-sensitive metadata. Identify an incomplete run separately from a fully applied revision. A prior run is a pointer to a declaration. It cannot reconstruct old secrets, installed packages, external side effects or every historical file.

Today users can revert Git commits and apply them fleet-wide. The following **proposed** commands cover a different case. A desktop needs an earlier known-good profile while the other machines stay current.

```sh
aqt-rig history
aqt-rig rollback <run-id> --dry-run
aqt-rig rollback <run-id>
aqt-rig status
aqt-rig resume
```

- Resolve the ID to an exact local commit and profile. Require a clean, enrolled checkout, current trust and dependency checks, a compatible release pin and a readable state generation. Hold if the commit is unavailable or requires an incompatible binary. Never install an older binary automatically. Show the proposed link and skill changes before switching.
- Acquire the normal writer lock. Save a durable hold with the original branch and tip, target and transition phase **before** checkout changes. Use a local rollback branch at the target, without an upstream. No detached HEAD, force update or publication. A normal sync already refuses the wrong branch. The new hold also blocks the timer before build, automatic commits, upgrade, sharing and extension execution. Report the hold in status and in supported reports. Interrupted switches resume from the recorded phase only after checking HEAD and the files.
- Reconcile files, keys and links under normal ownership and drift rules with today's machine values. Keep newly added document keys on release, except the existing make-room rule. Keep local edits. Do not run steps, undo, package changes or service installs. Suspend managed job admission before switching. An old configuration must never silently re-enable a withdrawn job. Existing direct skill links now expose the older tree, and incoming skills pause on this machine. Varlock can still execute trusted schema commands, so re-review the target's value sources.
- A missing value or incomplete rollback leaves a visible hold. Resume checks for manual edits, returns to the saved branch without discarding changes, verifies its current source and previews normal reconciliation. A failed resume stays held. Only an explicit successful resume permits normal sync and service admission again. Use a new reviewed Git revert for a fleet change, including a shared preference. Never rewrite shared history.

### Upgrades and holds

[v0.11.0](https://github.com/Aquitano/aqt-rig/blob/v0.11.0/docs/spec.md#the-pinned-release) adds `aqt-rig self-upgrade` and a machine-local `self_upgrade: on` option. Only scheduled sync can automatically install a newer pinned release. It uses a committed pin after the incoming signature check, or the current checkout's committed pin. A manual self-upgrade can also install an older release if an exact pin requires it.

Keep the opt-in. Check enrollment and any rollback or migration hold before interpreting a pin, installing a binary, moving a timer or handing off to another binary. Recheck at handoff and in the receiving process. An unexpected local HEAD cannot supply an automatic upgrade. A signed pin may select a compatible reader for a new format. That reader must still verify the candidate and dependencies before activation. Never let a pin bypass minimum state-reader requirements. During rollback, reject a self-upgrade that would change the binary or timer. Keep read-only diagnostics available.

Test a timer racing the hold, a previously scheduled retry, an incompatible exact downgrade, a manual checkout change and a macOS timer still handing off from its old path. A hold must survive all five. No real package manager or scheduler is needed for these tests.

### Changing local state

The current binary cannot be retrofitted to reject a future format. A `schema_version` field alone would not protect a machine. First ship a bridge that reads the old layout, knows how to stop on a newer generation and can still write the old layout. Upgrade and pin compatible Rig versions, stop old timers and services, and verify launch paths before changing layout. An old development build can bypass the release pin. Remove it from scheduled paths.

Under the lock, validate every legacy record and pending claim, back up the old state with private permissions, write a separate versioned generation, verify a read-back and atomically select it. Preserve the old generation until migration is verified. Refuse mismatched targets, unknown versions and incomplete conversion. Test interruption before and after each durable step. Keep old writers disabled. A downgrade after new writes needs a tested reverse conversion or reconciliation against the live files with a compatible reader. Restoring a stale backup alone is unsafe.

Existing records may contain real secrets in protected files, mode `0600`. Preserve equivalent access controls for backups and temporary files. Avoid value fingerprints in reports and approval files. Use run-local opaque identifiers and re-read the privately held observations. If the run ends, ask for new consent. A log or ordinary hash of a short secret would leak information.
