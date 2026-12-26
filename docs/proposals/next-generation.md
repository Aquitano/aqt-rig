# Rig for the whole machine

**Proposal for the next implementation cycle** · Based on [v0.10.0](https://github.com/Aquitano/aqt-rig/tree/3f001fc9497b96822862de8b6abd68758414c056), with the [core experiments](evidence/README.md) repeated against [v0.11.0](https://github.com/Aquitano/aqt-rig/tree/bad20214c1bd9e36b62c7da64ac74b1fc6927428). The [spec](../spec.md) describes the checked-out release. All new behavior below is proposed.

## The decision

> [Decision 0001](../adr/0001-rust-core.md) replaced the choice of Go below with Rust on the same day.

Keep TypeScript for describing a machine. Keep one native implementation for Rig and the Argus worker, starting with their existing Go code. Keep Argus on TypeScript, Effect and SQLite. Use Rust to test where stronger types would prevent real mistakes. Give Elixir a separate scheduling experiment only when there is a coordination problem to measure.

The biggest change is **what it means to own something**. A desktop app owns most of its settings. Rig may own just the theme. A worker's job list is different. Removing a command must revoke permission to start it. The same file extension tells us nothing about which rule applies.

### What changes for the owner

Start with the [three-job Argus module](../../hub/rig/modules/argus.ts). The owner wants to keep monitoring a machine and withdraw all work. Today and in the proposed version the edit is the same.

```ts
// Before, from the public example, with unrelated options omitted
argus(m, {
  url: "https://hub.example.org",
  projects: {
    "aqt-rig": {
      repo: "~/code/aqt-rig",
      jobs: {
        test: { command: ["go", "test", "./..."] },
        typecheck: { command: ["go", "test", "-run", "^$", "./..."] },
        build: { command: ["go", "build", "./cmd/aqt-rig"] },
      },
    },
  },
});

// After, monitoring only
argus(m, { url: "https://hub.example.org" });
```

| After that edit and a successful apply | What happens |
| --- | --- |
| Current module | The CLI reports a complete run. The file stays byte-identical. With a readable project, the worker still offers all three jobs. |
| Whole-document experiment, starting fresh | The worker offers zero jobs. Switching an existing file to this mode without migration still leaves three offers. |
| Proposed managed worker | The worker offers zero jobs and rejects late assignments for removed commands. Already running jobs finish under the previous policy unless cancelled. |

The [implementation brief](worker-and-forge.md) replaces the module's use of shared JSON settings and imperative service installation. It includes a real migration, validation and a separate check at job start. **General `m.json` and `m.toml` keep their current release behavior.** Existing library modules are copies in config repos. A binary upgrade alone cannot repair them.

For an affected installation today, withdraw the project in Argus to prevent new assignments. For immediate containment, also stop the worker and check active jobs. Review the actual policy before re-enabling it. An empty `projects` object in TypeScript is insufficient on an existing installation. No machine was changed by this research.

## Three operations with different owners

| Operation | Source of truth | What counts as success |
| --- | --- | --- |
| Rig reconciles a machine | An approved declaration, local values, observed resources and ownership records | Each resource is verified, deliberately kept, waiting, held or failed. |
| Sync exchanges edits | Git plus the receiving machine's local trust policy | One candidate checkout is accepted or held. An accepted commit can still be only partly applied. |
| Forge runs a finite job | Locally authorized recipe, exact input, approved worker and expiring assignment | A command outcome and a separate delivery outcome for its requested files. |

Rig works offline without Argus. Argus can observe and coordinate. It can also propose Git changes when given repository credentials. It does not get to decide what a machine trusts. The two native binaries share validation, paths, verified downloads, process control and redaction. Each gets only the operations and credentials appropriate to its job.

## How a run works

**Sync today.** [The current loop](https://github.com/Aquitano/aqt-rig/blob/b69126428e1d8c9c724a17e579af086ef4a3e319/internal/sync/sync.go) loads local settings and builds local declarations for skill roots and marked links, checks checkout readiness, commits eligible local changes, fetches, verifies and updates, ensures the hook, pushes eligible changes, applies, then shares preferences. A checkout without a remote uses the local path. An offline fetch ends sync without applying. The release pin can stop an update earlier. Preserve these distinctions.

**Proposed admission.** Check the machine's hold, enrolled source and release compatibility before allowing a candidate to influence the live checkout. Use the already admitted source for local discovery. Check the incoming tree and its dependencies in a non-live view first. Only the accepted version reaches the following stages. Explicit local authoring can preview a draft and identify it as such. [Trust and recovery](trust-and-recovery.md) defines the limits of this rule, including direct skill links and [v0.11.0's opt-in timer upgrades](trust-and-recovery.md#upgrades-and-holds).

1. **Build declarations.** Evaluate `rig.ts` deterministically using repo inputs and the built-in helper. Produce ordered calls with source positions, resource identities, policy, references and explicit prerequisites. A machine fact remains a reference except for the profile's OS. Today's [Build](https://github.com/Aquitano/aqt-rig/blob/b69126428e1d8c9c724a17e579af086ef4a3e319/internal/rigts/rigts.go) can also invoke Varlock for editor types. Keep that I/O separate from pure evaluation and behind admission.
2. **Resolve for one machine.** Choose the profile, read the required values through Varlock and evaluate conditions. A false condition can release ownership. A missing value waits and preserves the whole affected file. A refused use of a secret fails. Distinguish all three.
3. **Observe and decide.** Load records, inspect the live resources and compute proposed changes. Record the observed inputs for consent. Keep the existing single terminal question where applicable. A timer or JSON caller never answers it. A changed observation invalidates a previous yes.
4. **Execute in stages.** Respect declaration order. Group parts of one file at its first call, deciding releases before writes within the file. Preserve existing ordering for undo, kind changes, stale links, file releases and skill discovery. Re-observe after earlier writes and opaque commands. A failed prerequisite blocks its dependents. Independent operations may continue.
5. **Verify and record.** Save the verified result and what remains outstanding. Show the accepted Git commit separately from the last fully applied revision and failed or waiting resources. The worker's current `configHead` merely reports a checkout. It cannot certify application.

`plan` describes declarations. `diff` and `apply --dry-run` predict machine changes. Apply and preview share the decision function at each stage. If a previous command must run before the next observation is knowable, preview labels the dependent result contingent. A preview is never a replayable authorization. A dry run executes no installers or undos.

### What the types must guarantee

The following is a language-independent sketch. The [decision matrix](evidence/behavior-table.md) defines the actual ownership rules.

```text
resolve   → Declared(value) | Released | Waiting(names) | Refused(reason)
observe   → MissingFile | MissingKey | Present(value) | Obstruction(entry)
          | ShapeBlocked(detail) | Unreadable(error) | Unknown(reason)
decide    → Settle(record) | Write(observed, target, record intent)
          | MoveAside(observed, destination, target, consent, record intent)
          | GiveBack(observed, before) | Release(record)
          | Keep(reason) | Hold(reason)
execute   → Verified | Raced | Failed | RecoveryRequired
```

Only a known observation and a resolved declaration or release can enter a mutating decision. An unreadable path has a concrete inspection error. Unknown means the answer cannot yet be determined, for example after an unexecuted step. Neither is evidence of absence. A blocked shape permits no replacement. An obstruction may move only where the resource policy and consent permit it.

A file is one transaction with an ordered set of address changes and file-level metadata. There is no global transaction over a machine. A pure decision requests a write. Only successful persistence of the pending records can produce a claim for that file. Recheck the live snapshot, make the write once, verify it, then establish the new base. If the **last save** fails, retain the claim. The [recovery table](evidence/behavior-table.md#interruption-and-failure) covers the other failure points.

Keep constructors private, give decisions one variant each, and exhaustively dispatch outcomes. Go can reduce invalid combinations and validate external data. It cannot generally forbid copying and using a claim twice. Rust's consuming transitions did prevent that mistake in the experiment. Neither compiler can tell whether a filesystem changed, a lease expired or a persisted record was truncated. Those checks remain at runtime.

### What stays in TypeScript

Keep `rig`, `profile`, plain module functions, OS narrowing, typed data imports, `m.when`, `m.match`, `local`, `enforce`, `sync` and public versus secret references. Keep inference with `as const satisfies ArgusOptions` and `keyof`. Do not introduce a second module framework. Conflicting unconditional declarations already report locations. A scoped `m.when` override remains legitimate.

Borrow three ideas from [Effect 4.1.1](../../hub/package.json).

- Compose small typed functions. At an operation that needs a resource, require evidence such as a verified executable and a validated policy. Let the module that supplies them discharge those requirements.
- Represent mutually exclusive cases as unions. A step without `undo` cannot specify `strictUndo`, even `false`. Keep the runtime guard for untyped inputs. [The authoring fixture](evidence/testdata/authoring.ts) demonstrates this change without changing the shipped helper.
- Decode once at a boundary and retain the validated type. In Argus, success requires exit code zero. Other terminal outcomes require a validated nonzero code. The [Effect prototype](evidence/testdata/completion.ts) uses the existing wire format. A brand on its own does no validation.

Keep Effect services and runtime scheduling in the Hub. The embedded configuration language deliberately has no npm resolver. Unknown cross-call conflicts, numeric bounds, malformed files and stale permissions still need validation outside TypeScript.

### Growing beyond dotfiles

Add resources in response to specific needs. The worker gives us an executable, policy and user service. A later pinned tool or package should expose detection, desired version, installation, verification and explicit removal policy. An opaque step still has its check and optional undo. An ambiguous interrupted install needs a fresh check or human review. Keep current per-user scope. Any future system-wide operation needs a separate local grant for that operation, independent of the repo and of Forge jobs.

## Which stack earns the work

| Boundary | Recommendation | What would change it |
| --- | --- | --- |
| Configuration | Keep TypeScript and the embedded runtime | Another implementation must preserve real declarations, diagnostics, deterministic execution, import rules and resource limits. |
| Machine and worker | Keep Go and share native packages | A demonstrated safety or performance improvement that survives the [replacement tests](evidence/README.md#conditions-for-replacing-a-native-component). If a rewrite wins, move both clients of the same domain together. |
| Argus | Keep TypeScript, Effect and SQLite on one service | Measure scheduling latency, lease loss, write contention and restart recovery first. A database bottleneck and a supervision problem call for different changes. |
| Coordination experiment | Elixir/OTP behind the same HTTP protocol | Compare a replay of the same workload and process failures. Keep worker machines outside the Erlang cluster. |

The [Rust experiment](evidence/README.md) matched the projected Go outcomes on 23,392 synthetic cases. The narrower type guarantees are useful. A full rewrite also has to reproduce diagnostics and editing behavior. QuickJS with Go-prepared source matched seven profiles but missed exact positions and three locale cases. Both TOML fixtures changed layout. The evidence supports keeping Go for production today.

In the [Argus experiment](evidence/README.md#argus-scheduling), a losing claim with two eligible workers took 128 µs on a simulated fleet of 10 and 3,606 µs on a fleet of 500. An empty claim took about 10 µs at both sizes. The first experiment to run on a busy deployment is to narrow the fleet scan before ranking offers. Measure queue delays and missed leases with real traffic before considering a runtime change.

[OTP supervision](https://www.erlang.org/doc/system/sup_princ.html) is attractive when many independent sessions need bounded restarts. A supervisor can restart a coordinator. It cannot determine whether a remote command already ran. Persisted assignments and safe replay are still required. Test BEAM against the same SQLite-backed workload before changing persistence. Keep PostgreSQL as a separate decision if one writer or one service instance becomes a measured constraint.

## Implementation order

Each item is independently reviewable. The first two tracks can proceed in parallel. Production work begins with the repository's before-and-after examples, tests and release notes for breaking changes.

1. **Protect existing machines.** Harden the four [inspection failures](evidence/behavior-table.md#when-rig-cannot-tell) and close the [skill dependency gap](trust-and-recovery.md#keep-skills-out-of-configuration). Give the guard its own compatibility release. These fixes have no dependency on a rewrite.
2. **Make worker permissions revocable.** Land the [worker pilot](worker-and-forge.md#first-implementation) with shared validation, a whole policy, a safe upgrade and a service that requires verified inputs. Include race, crash and cross-version tests. Keep the Hub wire format stable.
3. **Make decisions explicit in Go.** First land the P1 boundary fixture and its compile-fail checks. Then move one file policy at a time behind the typed decision interface. Run the existing scenarios and the measured baseline. Explain every intentional difference. Add the narrower TypeScript step type alongside its consumer.
4. **Add modest recovery.** Ship version-aware readers before writing a new state generation. Add the local run log and a held rollback only after interrupted migration, downgrade and exact-source tests pass. Complete the P4 protocol compatibility fixtures before any new worker or report field. Optional signed skills are independent, gated by the [trust matrix](trust-and-recovery.md#acceptance-tests).
5. **Expand Forge only after isolation.** Prove a disposable execution boundary, then add recipe matching, unpublished inputs, preparation and results. Grow other machine resources one at a time. Reconsider Rust or OTP independently if measurements justify either.

## What we took from other systems

| Source | Decision for Rig |
| --- | --- |
| [Ansible check and diff](https://docs.ansible.com/projects/ansible/latest/playbook_guide/playbooks_checkmode.html) | Say which effects are predictable. Hide sensitive diffs, and do not infer later results from steps that never ran. |
| [OpenTofu planning](https://opentofu.org/docs/cli/commands/plan/) and [locking](https://opentofu.org/docs/language/state/locking/) | Retain a single local writer and compare observations again. Never save a fully resolved plan just because its printed form is redacted. |
| [Nix profiles](https://nix.dev/manual/nix/2.35/package-management/profiles) and [NixOS rollback](https://nixos.org/manual/nixos/stable/) | Give the user a named, earlier target and a deliberate switch back. Mutable home files and opaque commands limit what Rig can recover. |
| [Rust enums](https://doc.rust-lang.org/book/ch06-01-defining-an-enum.html) | Give each outcome only the data that makes it valid. Use ownership for one-time transitions where the benefit is demonstrable. |

The [glossary](../../GLOSSARY.md) defines the terms. The [evidence notes](evidence/README.md) separate measurements, review findings and outstanding release tests.
