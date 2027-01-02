# aqt-rig

A command-line tool that makes a machine match a private config repository and keeps agent skills in step across machines. [docs/spec.md](docs/spec.md) holds what it promises its users. Read it before changing behaviour. The CLI, Argus worker and gateway observer use Rust.

## Commands

Tools are pinned in `mise.toml`. Run them through mise so the versions match CI.

```sh
mise run check   # contracts, formatting, Clippy, the gateway observer and workspace tests with tsc; on Linux it needs strace installed
mise run test    # changed crates and their dependents
mise run test --since HEAD   # the same, for what is not committed yet
mise run test-all   # every workspace test, with TypeScript checks
mise run sim     # sync and apply scenarios in temporary homes
mise exec -- cargo test --locked -p aqt-rig --test scenarios s11_   # one scenario
mise exec -- cargo test --locked --workspace --test properties   # generated histories and round trips with fixed seeds, also part of test-all and CI
mise run lint-rust
mise run fmt
mise run release-check   # local release smoke test, with musl-tools and the musl target on Linux
mise run release-rust-policy   # verify the six native runner and target pairs
AQT_RIG_VERSION=0.12.0 ARGUS_ASSETS=/path/to/workers mise run release-rust   # build with release pins
```

A change is ready when `mise run check` passes. CI runs all workspace tests on Linux, macOS and Windows. It also checks the upgrade from the two Go releases on disposable homes and tests the Hub. After a merge, main builds the release archives on native runners. When several merges wait, one build covers them. A pull request that changes how a release is built gets that build too. Local `mise run test` uses `scripts/test-rust.ts` to select tests. An unknown file triggers all tests. Tests run in cargo-nextest, each in a process of its own, and doctests in `cargo test --doc`. A test that mostly waits belongs in the filter of `.config/nextest.toml`, so it does not hold a core. The compile-fail tests and doctests run on Linux only. Pull requests start from the dependencies that the last run on main built, and main builds everything from scratch.

## Layout

```
internal/rigts     TypeScript helper, modules, editor types and fixtures
internal/doc/testdata   document formatting fixtures
crates/rig-domain  the rule for every write and give-back, and the steps of a run, without input or output
crates/rig-native  JSON, TOML, INI and git config files, records, checked file changes, links, locks and process trees
crates/rig-worker  what a worker may run, how a policy takes effect, and the checks and messages before a job starts
crates/argus-worker  the worker program, its loop, jobs, readings of the machine and service
crates/rig-yaml    YAML as events with their lines, or an error with its line
crates/rig-script  rig.ts with its types removed, its imports checked, run in QuickJS inside the program
crates/rig-sync    what a sync commits, takes in and pushes, over a SyncSource, and Git as the one source
crates/rig-config  profiles and modules from what rig.ts built, rig.yaml, machine.yaml, the pin and the values of a machine
crates/rig-files   generated files, what is written into them and given back, and their records
crates/rig-state   state.json, rollback hold, the journal of runs, the plan each applied and what is known of each skill
crates/rig-tools   Varlock, the pinned downloads, HTTP, and install steps
crates/rig-apply   the apply run that the commands and sync share
crates/rig-status  collecting and rendering the status, and the problems of a config
crates/rig-host    whole Linux machines: what the hosts of rig.ts declare, the run that compares and changes, and the signed commit it follows
crates/rig-system  the timer, the pre-push hook, extensions, the report and upgrades
crates/aqt-rig     the program, its commands, flags and output
scripts/test-rust.ts  picks the crates a change affects for local tests
scripts/bench-cli.ts  compares CLI release binaries in temporary Linux homes
scripts/bench-worker.ts  compares worker programs: start, time per job, memory and CPU
scripts/build-rust-release.ts  builds and verifies the native Rust CLI and worker with the release's Argus pins
crates/aqt-rig/tests/upgrade.rs  published Go releases and this checkout on the same home folder
hub/observer       the Rust usage plugin for CLIProxyAPI
examples/config-repo  the example repo for aqt-rig new, including the agents module that module add copies
hub                Argus, the optional standalone dashboard, server and submitter CLI
skills/aqt-rig     the skill that teaches a coding agent to operate aqt-rig
```

## Rules

- Before building something that changes what people type, what the timer does unattended or what programs read, show the owner the usage before and after, the real config that needs it, and what it replaces. Put the same at the top of the pull request, with placeholders for anything private: this repo is public, a config repo is not.
- Remove what a change replaces in the same pull request, so there is one way to do each thing. When repos outside this one still call the old name, keep it as a deprecated alias and say in which release it goes.
- A change that reverses an earlier one names that pull request and says what was learned since.
- When code and `docs/spec.md` disagree, one of them is wrong: fix it or say so, never work around it.
- Keep `docs/spec.md` short. Add a rule only when a user could lose data, a secret or a working machine without it, or when other programs rely on it. Everything else belongs in the code, a test, `--help`, the README or `skills/aqt-rig`. A library module has its own page, `docs/modules/<name>.md`, `docs/hosts.md` for the system modules or `hub/rig/README.md` for Argus.
- Keep the `Test_sNN_<name>` names of the sync and apply scenarios, so one can be run by its number.
- Errors are values. Use a variant that names the operation that failed. No panics outside tests.
- Represent closed sets of states as enums. Clippy refuses a `_` arm over an enum.
- Test upgrades against the released binary. List a difference its users can notice in `docs/releases/<tag>.md`.
- Commands write to the streams they are given and return an exit code. Only `main` exits.
- No command asks a question when standard input is not a terminal.
- Tests assert what a user or another program can observe: files, links, git history, output, exit codes.
- No test reaches the real scheduler or a real package manager. Use fake programs or the runner provided by the test.
- Comments are rare. Write one only where a careful reader would otherwise change the code wrongly.
- Paths work on Windows, macOS and Linux. Tests run on all three in CI.
- Commits follow Conventional Commits, one logical change each.
- A release that breaks a repo, the JSON output or the report gets `docs/releases/<tag>.md`: what breaks and the steps to upgrade. The release workflow puts it above the changelog.
