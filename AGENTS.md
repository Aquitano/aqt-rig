# aqt-rig

A command-line tool that makes a machine match a private config repository and keeps agent skills in step across machines. [docs/spec.md](docs/spec.md) holds what it promises its users. Read it before changing behaviour. Go remains the default and parity reference. Rig releases also package the Rust programs separately during the transition described in [decision 0001](docs/adr/0001-rust-core.md).

## Commands

Tools are pinned in `mise.toml`. Run them through mise so the versions match CI.

```sh
mise run check   # lint, the Go tests with AQT_RIG_TEST_NODE and AQT_RIG_TEST_TSC on, the Rust tests, and go vet for Windows and macOS: what CI runs
mise run test    # the tests a change affects: the packages and crates that differ from origin/main and those that depend on them
mise run test-all   # every test again
mise run sim     # run the numbered sync and apply scenarios without the test cache
mise exec -- go test -count=1 -v -run "^Test_s11_" ./internal/sync   # one scenario
mise run test-rust   # only the Rust ones, which run the Go code as their reference
mise run lint
mise run lint-rust
mise run fmt
mise run release-check   # goreleaser check, then a snapshot build of every archive into dist/
mise run release-rust-policy   # verify the six native runner and target pairs
AQT_RIG_VERSION=0.12.0 mise run release-rust   # build and smoke-test the two native Rust programs on this host
```

A change is ready when `mise run check` passes. CI picks the same tests on a pull request and runs every test on main. `scripts/test-go.ts` and `scripts/test-rust.ts` pick them. A file they do not know affects every test, so add a file there only when no test reads it.

In a stack of pull requests, macOS and Windows run the Rust tests only on the top one, for everything in the stack. A push to a lower one does not start that run, and the top stays green from its last one. So after such a push, merge the branch up to the top and wait for that run before you merge any of them. When the pull request above closes, the one below becomes the top: push to it or use "Re-run all jobs". "Re-run failed jobs" does not look for the top again.

## Layout

```
cmd/aqt-rig        main: parses nothing, calls internal/cli, exits with its code
internal/cli       commands, flags, output for people and for --json
internal/config    profiles and modules from what rig.ts built, rig.yaml, machine.yaml, which skills are own
internal/rigdata   reads imported data for rig.ts and the TypeScript content mapper
internal/rigts     runs rig.ts in the engine built into aqt-rig and writes .rig/aqt-rig.ts
internal/values    per-machine values and which of them are secret
internal/secrets   Varlock, which reads the values, and the download of the pinned tools aqt-rig runs
internal/steps     install steps: a check, and a command that runs when the check fails
internal/links     links from the home folder into the repo, and cleanup of dead ones
internal/skills    which skill is linked into which agent, and why not
internal/generated generated files: base, live file, what the profile wants, and the merge between them
internal/doc       JSON and TOML files read into one tree and edited key by key, INI and git config written whole
internal/engine    the one rule that decides every write and give-back, and the run that saves its records
internal/state     what aqt-rig remembers per machine
internal/apply     the apply run that the CLI and sync share
internal/git       running git without prompts and with a timeout
internal/hook      the pre-push hook of the clone, and the check it runs on a push
internal/sync      the sync rules
internal/status    collecting the status and rendering it
internal/upgrade   package upgrades
internal/report    sending the status to the URL machine.yaml names, after init, sync, apply and upgrade
internal/extensions installing the repo's extensions from HEAD and running them before the report
internal/timer     systemd, launchd and Task Scheduler
internal/command   starting programs: the tool path, a deadline that ends the whole process tree, one error type; the Runner tests replace
internal/lock      one run at a time
internal/validate  reading the whole config and listing every problem in it
internal/names     lists of names for people: a few, then how many more
internal/rigtest   for tests: a config repo's rig.ts and modules from Go data, and what running them would give
crates/rig-domain  Rust: the rule for every write and give-back, and the steps of a run, without input or output
crates/rig-native  Rust: JSON, TOML, INI and git config files, records, checked file changes, links, locks and process trees
crates/rig-worker  Rust: what a worker may run, how a policy takes effect, and the checks and messages before a job starts
crates/argus-worker  Rust: the worker program, its loop, jobs, readings of the machine and service
crates/rig-yaml    Rust: YAML as events with their lines, or an error with its line
crates/rig-script  Rust: rig.ts with its types removed, its imports checked, run in QuickJS inside the program
crates/rig-sync    Rust: what a sync commits, takes in and pushes, over a SyncSource, and Git as the one source
crates/rig-config  Rust: profiles and modules from what rig.ts built, rig.yaml, machine.yaml, the pin and the values of a machine
crates/rig-files   Rust: generated files, what is written into them and given back, and their records
crates/rig-state   Rust: state.json, rollback hold, the journal of runs, the plan each applied and what is known of each skill
crates/rig-tools   Rust: Varlock, the pinned downloads, HTTP, and install steps
crates/rig-apply   Rust: the apply run that the commands and sync share
crates/rig-status  Rust: collecting and rendering the status, and the problems of a config
crates/rig-system  Rust: the timer, the pre-push hook, extensions, the report and upgrades
crates/aqt-rig     Rust: the program, its commands, flags and output
crates/rig-oracle  Rust, tests only: runs a Go package so a Rust test can compare with it
scripts/test-go.ts  picks the packages a change affects and tests them, here and in CI
scripts/test-rust.ts  picks the crates a change affects and tests them, here and in CI
scripts/bench-worker.ts  compares worker programs: start, time per job, memory and CPU
scripts/build-rust-linux.ts  builds the static Rust aqt-rig for Linux, with the functions every command runs together
scripts/build-rust-release.ts  builds and verifies the native Rust CLI and worker with the release's Argus pins
test/upgrade       CI only: the last release and this checkout, one after the other on the same home folder
examples/config-repo  the example repo for aqt-rig new, including the agents module that module add copies
hub                Argus, the optional standalone dashboard, server and submitter CLI
skills/aqt-rig     the skill that teaches a coding agent to operate aqt-rig
```

## Rules

- Before building something that changes what people type, what the timer does unattended or what programs read, show the owner the usage before and after, the real config that needs it, and what it replaces. Put the same at the top of the pull request, with placeholders for anything private: this repo is public, a config repo is not.
- Remove what a change replaces in the same pull request, so there is one way to do each thing. When repos outside this one still call the old name, keep it as a deprecated alias and say in which release it goes.
- A change that reverses an earlier one names that pull request and says what was learned since.
- When code and `docs/spec.md` disagree, one of them is wrong: fix it or say so, never work around it.
- Keep `docs/spec.md` short. Add a rule only when a user could lose data, a secret or a working machine without it, or when other programs rely on it. Everything else belongs in the code, a test, `--help`, the README or `skills/aqt-rig`. A library module has its own page, `docs/modules/<name>.md`, or `hub/rig/README.md` for Argus.
- Keep the `Test_sNN_<name>` names of the sync and apply scenarios so `mise run sim` runs them.
- Errors are values. Wrap them with `%w` and the operation that failed, in Rust with a variant that names it. No panics outside tests.
- A closed set of states is a named type with constants, switched exhaustively. The `exhaustive` linter checks it in Go, and Clippy refuses a `_` arm over an enum in Rust.
- A Rust test that says it matches Go asks the Go code through `rig-oracle`, never a saved table. An intended difference is in decision 0001.
- Commands write to the `io.Writer` they are given and return an exit code. Only `main` exits.
- No command asks a question when standard input is not a terminal.
- Tests assert what a user or another program can observe: files, links, git history, output, exit codes.
- No test reaches the real scheduler or a real package manager. They run through a `command.Runner`, and tests pass a fake.
- Comments are rare. Write one only where a careful reader would otherwise change the code wrongly.
- Paths work on Windows, macOS and Linux. Tests run on all three in CI.
- Commits follow Conventional Commits, one logical change each.
- A release that breaks a repo, the JSON output or the report gets `docs/releases/<tag>.md`: what breaks and the steps to upgrade. The release workflow puts it above the changelog.
