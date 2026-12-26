# Planning the next Rig

Start with [the decision and what changes for an owner](next-generation.md). The proposal keeps TypeScript configuration and starts with a concrete worker permission problem.

**The native language was decided differently afterwards.** The proposal keeps Go. [Decision 0001](../adr/0001-rust-core.md) moves the native code to Rust now and says why.

- [Worker and Forge](worker-and-forge.md) covers the first product change, upgrades and the future `forge run tests` experience.
- [Trust and recovery](trust-and-recovery.md) covers direct skill sync, Git preferences, signatures, state conversion and rollback.
- [Ownership and failure cases](evidence/behavior-table.md) distinguishes today's contracts from intended changes.
- [Runnable evidence](evidence/README.md) includes experiments with Go, Rust, QuickJS, TypeScript and Effect.
- [Glossary](../../GLOSSARY.md) defines the terms used across the proposal.

This is research and a delivery plan. The [current spec](../spec.md) and [Argus guide](../../hub/README.md) describe what the installed software does.
