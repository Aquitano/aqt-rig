# 0001: Rebuild aqt-rig and the Argus worker in Rust, now

Accepted 2026-12-23. This replaces the language recommendation of the [next-generation proposal](../proposals/next-generation.md), which kept Go and treated Rust as an experiment. The rest of that proposal stands: ownership rules, trust, worker permissions and recovery.

## What changed since the proposal

The proposal asked for a demonstrated gain before a rewrite. A prototype of aqt-rig in Blood then gave one. It has every command of v0.10.0 and shares a home folder with the Go release. On Linux it matched Go in 206 of 208 command comparisons, and the other two differ in wording.

| Median, one busy Linux machine | Go | Blood |
|---|---:|---:|
| `plan` | 240 ms | 18 ms |
| `apply`, nothing to do | 711 ms | 347 ms |
| `status` | 578 ms | 388 ms |
| `sync`, nothing to do | 1,055 ms | 710 ms |
| Peak memory | 28 MB | 8 MB |
| Program size | 39 MB | 6.4 MB |

Blood has no usable Windows support for links, which are the core of aqt-rig, so it is not the target. Its lessons are.

## Decision

- [0.11.1](../releases/v0.11.1.md) is the last Go release. [0.12.0](../releases/v0.12.0.md) replaces the CLI, worker and observer together in #223. A separate archive would leave existing installs and timers on Go. The normal archive names let the installed updater make the switch.
- `rig.ts` and its modules stay TypeScript and keep their API. No other configuration language, and no dependency for `rig.ts`.
- Both programs read and write the same state folder in the same format, so a machine can go back.
- Git stays the way machines exchange changes. Sync talks to it through a trait, so another transport can take its place.
- Forge isolation waits.
- Argus stays on TypeScript, Effect and SQLite. Elixir and the BEAM have no part in aqt-rig or the worker.

## The end state

This is a replacement. During the migration Go is only what the Rust code is compared with. When it is over, no Go code builds, ships or tests aqt-rig or the worker, and the Rust program:

- does everything the Go program does, with the same files, output, JSON and exit codes, except for the differences listed below;
- is measured to be faster, on every command;
- can fail in fewer ways. A read that failed is an error and never an empty answer, and a run that was killed at any point can be finished by the next one;
- makes the wrong order of steps a compile error where that is practical. A write needs its saved claim, a checkout moves only to a revision the trust check let through, and a job starts only from an admitted offer. Tests check that code which skips such a step does not compile.

| Part | Go that goes | Rust that replaces it | State |
|---|---|---|---|
| Write and give-back rule | `engine` | `rig-domain` | #204 |
| Files, links, records, lock, processes | `doc`, `links`, `lock`, `command` | `rig-native` | #206 |
| Worker policy, activation, protocol | the config and protocol in `worker` | `rig-worker` | #207 |
| Worker program: its service, the loop that claims and runs jobs, Git, telemetry | the rest of `worker`, `cmd/argus-worker` | `argus-worker` | #213 |
| `rig.ts` and data files | `rigts`, `rigdata` | `rig-script`, `rig-yaml` | #208 |
| Sync | `sync`, `git` | `rig-sync` | #211 |
| Config, values, generated files, state, steps | `config`, `values`, `generated`, `state`, `skills`, `secrets`, `steps` | `rig-config`, `rig-files`, `rig-state`, `rig-tools` | #212 |
| Apply | `apply` | `rig-apply` | #212 |
| Status, validation, timer, hook, extensions, report, upgrades | `status`, `validate`, `timer`, `hook`, `extensions`, `report`, `upgrade` | `rig-status`, `rig-system` | #212 |
| Commands | `cli`, `cmd/aqt-rig` | `aqt-rig` | #212 |
| History and rollback | None | `rig-state`, `aqt-rig` | #214, with what is left in [decision 0002](0002-history-and-rollback.md). What each run applied: [decision 0003](0003-compiled-revisions.md) |

`rig-worker` decides and speaks the protocol, and the program `argus-worker` runs on it. The Argus module downloads the Rust worker by its release digest. Managed activation remains opt-in.

The [numbered scenarios](../../crates/aqt-rig/tests/scenarios.rs) run the Rust CLI. The [upgrade suite](../../crates/aqt-rig/tests/upgrade.rs) uses released Go binaries. The comparison harness remains in [the earlier revision](https://github.com/Aquitano/aqt-rig/tree/b69126428e1d8c9c724a17e579af086ef4a3e319/crates/rig-oracle).

## Crates

| Crate | Holds | May use |
|---|---|---|
| `rig-domain` | The rule for every write and give-back, and the steps of a run | Nothing |
| `rig-native` | Documents, records, files, links, locks, process trees | The operating system |
| `rig-yaml` | YAML text as events, or an error with a line | Nothing |
| `rig-script` | `rig.ts`: types removed, imports checked, run in QuickJS | The repo's files, read only |
| `rig-worker` | The worker policy, its activation and the checks before a job starts | `rig-native` |
| `argus-worker` | The worker program: its loop, jobs, readings and service | `rig-worker` and the crates for HTTP and programs |
| `rig-sync` | What may be committed, taken in and pushed, over a `SyncSource` | `rig-native` for Git |
| `aqt-rig` | Commands and output | All of them |

## Blood's lessons, as requirements

Each needs a test in the crate that could break it.

| What went wrong in Go or in the prototype | What the Rust code must do |
|---|---|
| An app's change was lost when it landed at the moment of the first write | Compare what the rename displaced, and put it back when it is not what the run read |
| A record that could not be read counted as no record, and apply reported success | A damaged record is an error that names its file. Its store is not touched |
| Names of keys inside a secret object showed in output | An output type for a secret store that has no key names |
| A skill holding a git repository of its own was committed without its files when a folder name was not UTF-8 | Paths stay bytes from Git to the check |
| A clone cut off partway blocked every later `init` | Clone beside the target and rename |
| Skills in a folder that could not be listed counted as deleted | A failed listing is an error, never an empty list |
| Extensions were installed again on every commit | Install when the folder's tree changed |
| `rig.ts` could read the clock through a stack trace | The engine gets no clock |
| `if (env.NAME)` was always true | Refuse it and say what to write |

## Intended differences from Go

During the transition the comparison tests ran Go directly. Keep these differences in mind when returning to 0.11.1.

- A key that the shape of a file keeps out is left alone, and so is its record. Go settled the record and forgot that the key was enforced.
- A key aqt-rig created is removed to make room for a declared one only when the declared one can then be written. Go removed it also while an app's key next to it still kept the declared one out.
- A value found already as declared is saved once with its mode. Go saves it twice.
- `apply` asks git about `.env.local` only when the repo's folder has one, in any case, or cannot be listed. Go always asks, so it also warns when git cannot answer, as with a damaged index, while there is no such file.
- When the records cannot be put back after a failed write, the failure says that the claim is still there. Go reports it as an ordinary failure.

## Order of the work

The early pull requests record the order of the port. [#223](https://github.com/Aquitano/aqt-rig/pull/223) combines the layers with the fixes discovered above them. In particular, the first history implementation alone lacks the later recovery fixes.

1. This record and the proposal.
2. `rig-domain`.
3. `rig-native`.
4. `rig-worker`: the policy, its activation and the protocol.
5. `rig-script` and `rig-yaml`.
6. The worker program.
7. `rig-sync`, the crates on top of it and the `aqt-rig` program.
8. History, compiled revisions, rollback and performance measurements.
9. A final Go release that respects the rollback hold and can install the standard Rust archive.
10. The remaining scenarios as independent Rust tests, performance checks on release binaries, the switch and Go removal.

## Going back

Use the Go release that understands the hold. A machine in a rollback must first run `resume` in Rust. After Go, then Rust, then Go on one home folder:

- Go reads every record that Rust wrote, and settles a claim that a killed run left.
- Every declared value is live as declared, or held for the reason Go alone would give.
- What was there before aqt-rig can still be given back: the original of each key and file, and each copy that was moved aside.
- A value that a person or an app changed is not overwritten without the question Go asks.
- A file that ever held a secret keeps its mark and its mode.

An [intended difference](#intended-differences-from-go) may show in between. Rust can keep a record, a key or a copy that Go would have settled, removed or forgotten, and the next Go run may still do that. So after going back, the owner has at least what Go alone would have left. The test names each case where the two end differently, and any other difference fails it.

## Gates for the switch

- Every rule that `rig-sync` holds is in a release of the Go line before any machine switches. Machines run Go until then, and one that goes back must not lose a check. The Go code goes only after the Rust release has passed these gates.
- Every row of [the end state](#the-end-state) that replaces Go code is merged, the worker program among them.
- The scenarios of `internal/sync`, `internal/apply` and `internal/cli` exist as Rust tests that need no Go.
- Every numbered sync and apply scenario passes against the Rust program on Linux, macOS and Windows.
- The cases of the Go tests in `internal/rigts`, those for text comparison, dates and the time zone among them, build the same plan or give the same error in the Rust program. The intended differences are listed by name. `verify.mjs --rust` does not show this: it runs an early prototype, which matched six of nine such cases.
- Go and Rust take turns on one home folder, also ending with Go, and [going back](#going-back) holds.
- A run killed at each change to the disk recovers.
- One owner writes the whole worker policy, as [the proposal](../proposals/worker-and-forge.md) says. The updated module does this in `rig-worker.json`. Older copies in private repos need a deliberate update.
- Every command is faster than Go and none is slower than Blood's column, measured with release builds on one machine in one session, and memory stays under 16 MB.
- The release builds for every system and processor the Go release has.

The worker benchmark in `scripts/bench-worker.ts` was run on Linux on 2026-12-24 with 20 starts,
50 `git --version` jobs and 20 seconds idle per worker. Rust used less memory and disk and started
faster, while job latency stayed within measurement noise.

| Median | Go | Rust |
|---|---:|---:|
| Start to first heartbeat | 14.4 ms | 9.6 ms |
| Job | 26.3 ms | 26.9 ms |
| RSS | 11.6 MiB | 4.8 MiB |
| Binary | 7.6 MB | 3.2 MB |

The direct CLI comparison with Blood was run on one x86-64 Linux host on 2026-12-24. Blood was built
from `refactor/blood-lang-rewrite` at `fe668f78` with Blood 0.0.19, Clang 18 and `--release`. Rust
was the static program that `scripts/build-rust-linux.ts` builds. Each workload used a fresh
disposable repository and home on disk, five warmups, then 30 interleaved runs per program. Both
programs were fresh copies on that disk, because peak RSS moves by up to 3 MiB with how the kernel
caches the file of a program. The table gives median and p95 wall time in milliseconds, followed by median peak RSS in MiB.

| Workload | Blood ms (p95) | Rust ms (p95) | Blood RSS | Rust RSS |
|---|---:|---:|---:|---:|
| `plan` | 6.1 (7.1) | 4.5 (5.4) | 8.1 | 6.0 |
| no-op `apply` | 19.0 (29.3) | 11.0 (12.5) | 8.6 | 7.1 |
| changed text and JSON `apply` | 23.0 (32.4) | 13.6 (15.6) | 8.5 | 7.3 |
| 500-key JSON no-op `apply` | 30.0 (39.3) | 22.5 (27.0) | 10.2 | 10.3 |
| `status --json` | 15.2 (23.1) | 10.5 (12.3) | 8.2 | 7.6 |
| `diff --json` | 7.1 (8.8) | 5.7 (7.0) | 8.2 | 6.8 |
| `sync --dry-run --json` | 57.2 (76.7) | 43.1 (50.0) | 8.2 | 7.4 |
| local-only `sync --json` | 61.4 (86.8) | 46.6 (51.9) | 8.2 | 7.7 |

Rust passes the speed and memory gate in these workloads on this host. Its peak RSS is lower in seven
of them and about equal with 500 keys. Three limits remain:

- Rust uses more processor time than Blood in `status`, both `sync` workloads and an `apply` inside a
  git repository, about 10 to 100 percent, though each ends sooner.
- The Rust program is 12.8 MiB and Blood's is 6.4 MiB.
- The other commands, Windows, macOS and arm64 were not measured. The new Linux archives use musl. Repeat the benchmark with the release archives before changing the default.

On 2026-12-26 the Linux x86-64 Go 0.11.1 and static Rust 0.12.0 candidates ran these eight workloads alongside the local Blood prototype. Rust had the lowest median time in each, with less than 0.2 ms between Rust and Blood for no-op apply, 500 keys and diff. Median peak memory ranged from 9.22 to 12.72 MiB for Rust. These local runs used test worker pins. The other platforms still need their native release checks.

Repeat the eight workloads on Linux with Git and a C compiler. The [benchmark](../../scripts/bench-cli.ts) uses disposable homes, stand-ins for the scheduler and package managers, five warmups and 30 interleaved runs per workload. Use a scratch directory on disk outside a checkout.

```sh
mise exec -- node scripts/bench-cli.ts --scratch /var/tmp --json timings.json previous=/path/to/old/aqt-rig current=/path/to/new/aqt-rig
```

`rig-native`:

- Nesting is limited, because the stack is: 128 levels in JSON and 80 in TOML, where a dotted key counts one level for each part. Go allows 10,000. A deeper file is an error and stays as it is.
- TOML, INI or git config text that is not UTF-8 is an error. Go replaces the bytes or writes them on.
- A JSON object whose first key is `$serde_json::private::RawValue` is refused.
- A link found already in place gets no record when its path or its source is not UTF-8, since the state file holds text.
- A link found already in place is looked at once more before it gets a record. Go records it without looking.
- A dead link that aqt-rig recorded is released, also when a profile cleans its folder, so what it replaced comes back. Go removes the link and forgets the copy.
- A dead link is left alone when what it leads to is back by the time it would be removed.
- On Windows, a copy that cannot go back because its folder is missing is reported and its record stays. Go drops the record.
- A file in the way moves to the place its record names, or stays when that place is taken by then. A file that was saved right before the move goes back.

`rig-worker`:

- The policy and the messages take each key once and only by its exact name, and only valid UTF-8. Go takes the last of two equal keys, ignores case and replaces bad bytes.
- A job is refused when the policy or the token changed between the offer and the start.
- A policy change first marks the active policy as withdrawn on disk. When the power goes right after the new policy is published, the worker can stay suspended until the next apply.
- The worker records the last 1,024 assignment IDs on disk before admitting them. Replays within that window are refused across restarts. Long-term deduplication still depends on the Hub. After a hard kill an orphan process can outlive the worker. A restart preserves a workspace marked active for inspection.

`argus-worker`:

- The [Argus module](../../hub/rig/README.md) passes `--managed` for `managed: true` with the pinned Rust worker or one selected explicitly. A managed worker that aqt-rig suspended offers no work. Its `service install` publishes the policy after verifying the file and installed program. A standalone worker refuses a file with an activation marker.
- After a job was refused, the worker claims nothing until its next heartbeat, so a changed policy does not use up the queue.
- A job stays with the Hub and the token that offered it, also while the config names another one.
- An error text of the Hub leaves out the token.
- `service` works with systemd, launchd and the current user's Windows Task Scheduler. Windows service execution still belongs in the platform CI gate.

`aqt-rig`:

- Rust keeps recent runs in `runs/`, their compiled plans in `revisions/` and a hold in `rollback.json` during rollback. Go 0.11.1 and Rust stop writers at a hold. Only Rust creates the hold, shows it in status and resumes. [Decision 0002](0002-history-and-rollback.md) covers recovery.

`rig-files`:

- Once a key is no longer declared, Go names only the keys above it that `rig.ts` wrote, once for all the keys below. Rust names every key of a file that never held a secret, and no key of another file.

`rig-yaml` and `rig-script`:

- A value of the machine that decides something by being there, as in `if (env.NAME)` or `env.NAME === "x"`, is refused with its line and what to write. It is an object, so it was always true. A comparison with `undefined` or `null` is fine. A constant imported from another file is not followed.
- `export let` in a TypeScript namespace, and a namespace that reads what another part of it exports by its bare name, are refused. The engine would give another value than Go.
- Source nested over 2,000 levels is refused.
- An import of a file whose path is not UTF-8 is refused.
- `via` in a plan holds at most the 64 innermost calls.
- YAML with a character from U+007F to U+009F other than U+0085 is refused, also in a comment. U+0085, U+2028 and U+2029 are text and end no line. A few odd forms are read by only one of the two, such as a tab after a dash or a lone `|`.
- An error in YAML or TOML can name another line: an open quote or bracket is reported where it opens.
- Calls inside each other are limited by the size of their stack, not by their number: over 9,000 plain ones fit on Linux and macOS, and fewer than 5,000 on Windows. Go allows 10,000 everywhere.

`rig-sync`:

- Git that aqt-rig runs on its own gets a process group of its own, so Ctrl-C ends the sync between two git calls and never git while it holds a lock. A commit that may ask for a passphrase keeps the terminal.
- At its deadline git ends together with everything it started. Go ends only git.

`rig-config`:

- An alias as a key of a YAML mapping is refused.
