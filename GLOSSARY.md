# Rig

These terms describe how Rig manages a machine and how the [next-generation proposal](docs/proposals/next-generation.md) distinguishes configuration from job execution. The [spec](docs/spec.md) defines current behavior.

## Machine configuration

**Declaration** is what a profile asks Rig to manage, including the target and ownership policy. Its machine values may still be references.

**Plan** is the ordered set of **declarations** that a profile builds. A machine preview also needs live observations, resolved values and local records.

**Ownership record** holds what Rig originally found, what it last wrote or adopted, and any pending write. It supplies the original for a give-back.

**Release** means the profile no longer manages something. A released document key usually stays in place.

**Give-back** is restoring an original value or removing something Rig created when ownership ends and the live value still permits it.

**Step** is a checked command with an optional undo. A step may affect resources Rig cannot observe or restore.

## Sync and recovery

**Accepted commit** is the exact revision the receiver admitted under its local trust policy. It can differ from the last fully applied revision.

**Shared preference** is a Git-backed choice for one declared application setting. It counts as configuration during signed sync.

**Rollback hold** is the durable local pause that prevents scheduled sync from immediately replacing a recovered revision.

**Compiled revision** is the plan one run applied, kept under the hash of its bytes with its commit and the release that built it. Git stays the source of a rollback.

## Argus and Forge

**Worker policy** is the machine's local configuration for monitoring and allowed project commands. The proposal gives the managed policy a single owner.

**Offer** is a worker's advertisement of one project and task. It does not by itself authorize a job.

**Assignment** is a specific job sent to a worker under a lease. Its command must still be allowed by the local **worker policy**.
