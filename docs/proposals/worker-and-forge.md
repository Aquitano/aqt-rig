# A revocable worker policy and a path to Forge

[Design proposal](next-generation.md) · [Current worker module](../../hub/rig/README.md) · [Current protocol](../../hub/protocol.md)

## First implementation

**Success means that a removed job cannot start after its withdrawal takes effect on the machine.** Use the [existing TypeScript example](../../hub/rig/modules/argus.ts). Remove just `build` and the remaining offers should be `test` and `typecheck`. Replace the call with `argus(m, { url: "https://hub.example.org" })` and the worker should send telemetry with no jobs. Removing the entire module must also stop admission, even while unattended sync defers service uninstall.

Today [the module](../../internal/rigts/lib/argus/index.ts) uses `m.json`. A shared document releases deleted keys in place. The command arrays are local by default. An old recipe or an outside edit can therefore survive. The [CLI](https://github.com/Aquitano/aqt-rig/blob/b69126428e1d8c9c724a17e579af086ef4a3e319/docs/proposals/evidence/testdata/cli_test.go) and [worker](https://github.com/Aquitano/aqt-rig/blob/b69126428e1d8c9c724a17e579af086ef4a3e319/docs/proposals/evidence/testdata/worker_test.go) probes measured three offers after the monitoring-only edit, zero with whole-document ownership from the start, and three after a naïve change of file kind. Wrapping the object in `enforce()` would still leave omitted keys behind.

### One declaration, three prerequisites

The copied library module keeps `argus(m, options)`. Internally it lowers to a managed worker declaration. It replaces the existing step chain for that module version. Keep separately configured standalone workers and general settings behavior intact.

1. **Validate the entire policy.** Encode the complete document after resolving public references such as `turnstashId`. Read the token through its file path only. Factor [the worker decoder](https://github.com/Aquitano/aqt-rig/blob/b69126428e1d8c9c724a17e579af086ef4a3e319/internal/worker/config.go) into a small shared Go package used by both binaries. Validate origins, names, 1–64 slots, at most 256 jobs, nonempty command arguments, timeout 1–86,400 seconds, volume and reserve. Reject unknown or duplicate fields and ambiguous keys. Provide early TypeScript diagnostics for literal mistakes and retain native checks for every input. An omitted or empty project set grants zero jobs.
2. **Verify the executable.** A pinned download must have the expected digest at the moment it becomes the installed copy. Check the installed bytes too. `release: "path"` is an explicit choice of a locally trusted binary. Resolve it once, verify managed-mode support and bind that installation to the chosen bytes. Never silently fall back from a bad pin to PATH.
3. **Activate the service.** Require the validated desired policy, verified installation and a verified user-service registration. A failed download or unresolved policy cannot enable a later step. The current module rechecks digests in shell and PowerShell because independent steps can continue after failure. Model that dependency directly.

A first version needs only these three dependencies, with the controller responsible for their order. Avoid a new general-purpose scheduler in Rig.

### Local authority and the moment of withdrawal

- A Rig-managed registration starts the worker in managed mode. Only that mode consumes a private, versioned activation record. It contains a fresh generation ID, the approved non-secret policy identity and expected installation identity. No token bytes or secret-derived fingerprints. The generation changes even if the same bytes return after a suspension. A missing, malformed, suspended or mismatched record denies new work. Standalone registration requires a separate explicit choice. Never infer standalone mode from a missing record.
- Serialize admission and withdrawal with a short local interprocess lock shared by Rig and the worker, separate from the worker's lifetime lock. Under it, durably suspend the old generation **before** changing the document, binary or registration. This is the withdrawal point. Keep the suspension through any crash. Validate and atomically replace the complete document, verify it and save ownership, then publish the new activation record last. A clean repeat reuses the active generation. Never wait for a network request or service restart under this lock.
- While suspended, publish no offers and start no work. Preserve the file and its records on a missing value, outside edit or invalid replacement. A known managed policy that cannot be resolved during a real apply is suspended, even when the file is unchanged. Preview never suspends anything. A failed build that cannot identify a desired change, a disconnected machine or a failed suspension cannot guarantee revocation. Report the last active state and require containment if urgent.
- Bind claims to the offer generation, including long polls, retries of the same request ID and refill after a slot frees. After receiving an assignment, check the current grant and recipe before preparation. Recheck under the same lock immediately before starting the process. Serialize that launch with suspension. A job that has already started drains under its original policy and lease. A job still preparing cannot start after withdrawal. Cancellation remains a separate operation.
- On a stale assignment, settle its request ID without launching. Return a terminal, nonzero failure over the original authorized connection where possible and withdraw stale offers. A revoked credential can prevent delivery. Let the lease expire and show the ambiguity. Never transfer an outstanding claim to a new Hub or token. Never silently resubmit a lost job.
- The existing protocol binds a job to project and task names. This protects local withdrawal, but cannot prove which version of a recipe the submitter saw. Binding a queued submission to an exact recipe requires the later protocol addition below.

The [current process helper](https://github.com/Aquitano/aqt-rig/blob/b69126428e1d8c9c724a17e579af086ef4a3e319/internal/command/command.go) waits for the command to finish. Holding the lock for that call would block withdrawal for the entire job. Split the contained launch from the wait, or release the lock from a callback immediately after the OS confirms a contained start. On Windows include job assignment and resumption. Release on every error path. Running a goroutine is too early to count as a start.

The [admission probe](https://github.com/Aquitano/aqt-rig/blob/b69126428e1d8c9c724a17e579af086ef4a3e319/docs/proposals/evidence/testdata/worker_test.go) tests byte and token checks, a synthetic generation and exclusion with a second process. It simulates the handoff. It does not install a service or prove crash durability. A machine owner or unsandboxed program with the same OS identity remains able to tamper with local controls.

### Upgrade an existing worker without reviving old commands

1. Ship a compatible worker and Rig reader first. Pin the minimum release before updating module copies. Use the existing `aqt-rig --repo . module update argus` flow, preserving modified copies for manual review. Detect legacy policy declarations and explain the required upgrade. A legacy module remains on its original semantics until migrated.
2. Withdraw the project's Hub approval, drain or explicitly cancel active work and stop the old service. Confirm the old process has exited. Old workers do not know about the activation record. Block conversion when this cannot be verified. Prevent an old timer or registration restarting it. Preserve registration, executable, document, original file provenance and key records privately before conversion.
3. Preview removed job names, outside edits, unknown fields and incomplete provenance. For a Rig-created document whose entire live contents match its valid records, convert the record and document together under a migration journal. For pre-existing files, released keys with lost provenance, unknown content, conflicting declarations or drift, stop for explicit adoption after review. Keep a recoverable copy. Never synthesize an original from the current file, silently delete an extra field or present `--overwrite` as migration.
4. Disable the ordinary file-kind release path for this one conversion. Start with admission closed, record progress, validate the resulting full policy and verify service installation. Resume interrupted conversion from the journal. Keep admission closed on all failures. Verify a fresh heartbeat and effective offers before restoring only intended Hub approvals.
5. On removal, suspend first and keep admission disabled through delayed undo, binary restoration and any return of a pre-existing document. Restored bytes cannot authorize work. Uninstall only the service Rig installed. Starting an older or standalone worker on a restored file requires an explicit operator decision. A downgrade must also disable admission first.

### Release tests

| Exercise | Observable pass condition |
| --- | --- |
| Remove one job, all projects, or the whole call | Offers become two, zero and zero. Removed commands cannot launch. Repeating an unchanged apply is quiet. |
| Remove during claim, replay, refill or preparation | The old assignment never reaches process start. A previously started job drains under its original lease. |
| Bad digest, unsupported binary, swapped file, invalid policy, missing reference or revoked token | No new jobs. The result names the prerequisite and distinguishes old active state from proven suspension. |
| Legacy file, manual edit, externally owned file, interrupted conversion, failed uninstall | No silent adoption, no loss of original data, and no active old commands after recovery. |
| Standalone worker, shared app JSON and unrelated failed step | Preserve standalone use and normal app ownership. Only proven prerequisites permit service activation. |
| Linux, macOS and Windows | Use fake service managers in unit tests. Verify real upgrade, drain or cancellation and removal on disposable platform runners. |

## Forge after the worker pilot

Today the submitter can already use the following command.

```sh
node rig-hub.cjs -c submitter.json run aqt-rig test --repo . --wait
```

The [CLI and scheduler](../../hub/README.md#submit-work-from-an-agent) already select an approved worker, send a tracked patch and explicitly included files, apply the patch to an available commit and stream the log and exit result. An unpushed commit available only on the submitter cannot run elsewhere. Setup belongs to the existing named command. The worker deletes the clone and build products.

**Current exposure.** A project approval covers all jobs of that project. A named test command runs code from a commit or patch with the worker account's OS rights. A shared clone, a reduced environment and process groups do not isolate that account. The existing worker accepts patches. Only grant submitter access to trusted parties and use a disposable host or dedicated low-privilege account today. A deployer cannot reliably detect every signing key by scanning a home directory.

### Proposed experience

```sh
forge run tests --dry-run
forge run tests
```

An explicit local project mapping resolves the current repository and `tests` to the approved `aqt-rig/test` recipe. Show which files will travel, the input revision, toolchain, eligible machine class and expected results. An ambiguous project fails with choices. The normal invocation waits, prints logs, retrieves declared outputs into a fresh local result directory and returns the command status. It reuses the existing submission service. No central machine login and no arbitrary remote shell.

1. **Isolate first.** Pilot an ephemeral Linux VM with a clean image and no host home, shared Git object store, worker token, Rig state, signer, Varlock sources or credential sockets. Keep the controller outside. Use bounded CPU, RAM, disk, time and output. Deny network by default and constrain any dependency access to the recipe. Keep checkout, patch handling, installation, test execution and guest-controlled file parsing within the appropriate isolation boundary. Destroy the guest and its descendants. Verify this with harmless sentinels. Unsupported worker or platform means no isolated offer and no silent native fallback.
2. **Match an approved recipe.** Add negotiated capabilities for isolation, OS, architecture, toolchain and resource requirements. Require a matching recipe identity, project approval and a local pre-start check. Keep existing capacity, reservation, power and disk checks. Never send new work to an old worker that lacks the required mode. Withdraw legacy approvals for less-trusted projects before enabling them.
3. **Transfer exact input.** Prefer a reachable base plus the existing tracked patch and explicit untracked includes. For unpublished commits add a bounded, content-verified snapshot of selected files. Refuse ignored files, unexpected links, special files, path collisions, traversal and oversized inputs. Do not copy a home directory, credentials or entire Git history. Define explicit policies for submodules and large file storage before supporting either.
4. **Prepare reproducibly.** Select an approved image and pinned tools. Cache by image, dependency lock, platform and trust domain. A job cannot modify caches used by a more trusted run. Treat setup scripts as submitted code. Keep untrusted workers away from sensitive inputs and release credentials. A hash checks transferred bytes, it cannot prove an untrusted worker ran the tests honestly.
5. **Return results.** Collect declared regular files within quotas before cleanup, including useful reports on failure. Reject links and unsafe destinations. Verify size and digest, persist a manifest and atomically publish to a new per-job directory. Keep command outcome separate from delivery. Retry transfer without rerunning the command. If required results fail after command success, report delivery failure and return nonzero.
6. **Survive disconnections.** Add a client submission ID with a request identity, distinct from today's claim request ID. Reuse an ID only for the same request. Scope leases, logs, uploads and completion to an attempt. Reject publication by expired attempts. Keep lost work visible and require an explicit retry. Test restart at claim, process start, upload and finish. Never promise exactly-once execution across a partition.

### Compatibility

Keep [report schema 8](../report.schema.json), the CLI envelope and the [worker protocol](../../hub/protocol.md) distinct. Upgrade Argus and other report readers to accept both old and new schemas before enabling new senders. Exercise old-to-new, new-to-new and the expected rejection of new-to-old. Retain the old sender during rollout. Generate and check the report schema as today.

Respect the [open JSON sets](../spec.md#json-output). A new field is additive. A changed meaning, removed field or new closed variant, including a new plan call kind, needs the appropriate version bump, updated consumers and release notes. The worker and Hub have separate wire definitions. Share valid and invalid fixtures for absent versus empty inventory, bad inventory alongside valid telemetry, UTF-16 limits, replay, stale grants and exit codes. A strict submission rejects unknown fields today. Use a negotiated protocol version or a separate versioned endpoint before adding required features. Keep the [native integration test](../../hub/test/native.test.ts) in the release gate.
