# `aqt-rig` design

The project and its command are both `aqt-rig`. The shorter `rig` is taken: Homebrew has a formula and Debian a package of that name.

This design went through three independent reviews before any code existed, and its `sync` and `apply` rules were run as a Python model first (`sim/sim.py`, 72 checks across 30 scenarios on three simulated machines). The Go tests port those scenarios.

## Scope of version 1

1. Set up a machine from a profile: install steps, links, skill links, generated files.
2. Keep the owner's own skills in step on every machine without manual pulls or pushes.
3. Upgrade mise tools and Homebrew formulae daily or weekly, from the timer's sync.

Out of scope: deploying Docker stacks, a package list format of its own, secrets for more than one group of machines.

## Commands

```
aqt-rig new [<dir>] [--secrets sops|1password|none] [--onepassword-probe REF]
            [--agents claude,agents,opencode,codex] [--pre-push=false] [--workflow] [--yes]
aqt-rig init [<git-url>] [--profile NAME] [--repo PATH] [--no-timer] [--install-tools ask|auto|never]
aqt-rig tools [--install-tools ask|auto|never]
aqt-rig apply [--dry-run] [--overwrite <file>...]
aqt-rig sync [--dry-run] [--no-push]
aqt-rig status [--json] [--brief]
aqt-rig diff [<file>] [--exit-code]
aqt-rig upgrade [--dry-run]
aqt-rig timer on|off
aqt-rig secret key | allow [<public-key>] | set <name> | check | connect [--stdin]
aqt-rig validate [--json]
aqt-rig build
```

Global: `--help`, `--version`, `--repo PATH` (also `AQT_RIG_REPO`), `--home PATH` (also `AQT_RIG_HOME`), `--no-color`. A `--repo` or `--home` whose value is empty or starts with `-` is wrong usage, refused before anything else, `--help` and `--version` included, since the parser takes the argument after the flag as its value even when it is another flag, as in `apply --home --dry-run`. A folder whose name starts with `-` is given as `./-x`.

`--home` names the home folder `aqt-rig` works on: `machine.yaml`, the state folder, links. `$AQT_RIG_HOME` names it when `--home` does not, so a sandbox shell sets it once, and an empty one counts as unset. Without either, it is the user's own. The scheduled job passes it, because a scheduler cannot set environment variables per job. Another home is not a sandbox: the scheduler is this machine's, and install steps run their commands on this machine with only `HOME` changed (see `aqt-rig apply` and `aqt-rig timer on|off`).

`--version` prints the version, commit and build date a release stamps in. A `go install` of a tag prints the module version, and a build in a checkout prints `dev` with the commit and its commit time.

No command asks a question when there is no terminal.

### Which repo a command works on

A command that reads a config repo works on the first of these that applies:

1. `--repo`.
2. `$AQT_RIG_REPO`.
3. The current folder, or the nearest folder above it, that holds a `rig.yaml`.
4. The repo `machine.yaml` remembers.
5. `~/.dotfiles`, when it holds a `rig.yaml`.

`rig.yaml` marks a config repo, also when it is empty. So after `aqt-rig new test` and `cd test`, every command works on `test`. When the current folder wins over a different repo that `machine.yaml` remembers, the command goes on without asking and first prints one line that names both folders. That line always goes to standard error, so `status --brief` stays one line and JSON output stays valid.

The profile `machine.yaml` remembers belongs to the remembered checkout: the repo `machine.yaml` names, else `~/.dotfiles` when it names none. A command that works on any other repo, however `--repo`, `$AQT_RIG_REPO` or the current folder named it, does not use that profile and takes the next one Profile assignment lists instead. The scheduled job's `--repo` names the remembered checkout once `init` ran, so it keeps its profile. Two paths name the same checkout when they lead to one existing folder, whatever their spelling, so `init <git-url>` decides this after it cloned.

When a folder that `--repo`, `$AQT_RIG_REPO` or `machine.yaml` names has no `rig.yaml`, the command fails and says which of them named it. When nothing applies, it fails, names the folders it looked in, and says that `aqt-rig new <dir>` creates a repo and `--repo <dir>` names one.

Two commands write a repo that need not exist yet and ignore the current folder: `new` without `<dir>` and `init <git-url>`. They use `--repo`, then `$AQT_RIG_REPO`, then the repo `machine.yaml` remembers, then `~/.dotfiles`. `aqt-rig hook pre-push` works on the current folder alone (see The pre-push hook), and the scheduled job passes `--repo`.

### Profile assignment

`machine.yaml` may name the machine with an `id`: 1 to 64 letters, digits, dots, dashes or underscores. Anything else is a problem in `machine.yaml`. Any problem there stops every command that reads the file, so a machine never takes another profile because aqt-rig could not read its id. `machines.yaml` at the repo root maps ids to profiles. It is committed; a hub writes it, and a person may too. aqt-rig reads it as written, and it is part of neither `rig.ts` nor the lock file.

```yaml
# ~/.config/aqt-rig/machine.yaml
repo: /home/me/.dotfiles
profile: lin
id: m-7f3a
```

```yaml
# machines.yaml
m-7f3a: lin
m-91bc: devbox
```

A command uses the first profile of these that applies:

1. `--profile` given to `init`.
2. The profile `machines.yaml` assigns this machine's `id` (`assigned`).
3. The profile `machine.yaml` remembers (`remembered`).
4. `profile.local`, which the Python installer wrote (`legacy`).
5. The `default` for the OS (`default`).

A machine without an `id` has no assignment. A machine reads only its own entry: a `machines.yaml` that does not parse stops every machine with an id, while an entry that is not valid, such as a key that is not an id, an id written twice, or a value that is not one name or is empty, stops only the machine it names, saved by sync with the code `config-invalid`, and never falls back to the remembered profile. `machines.yaml` takes no anchors or merge keys, so an alias or a `<<` is a problem of the entry that holds it. Such an entry is a `validate` problem and is ignored for every other machine. The id belongs to the machine and not to a checkout, so any repo's `machines.yaml` assigns it, while the remembered profile holds only in the remembered checkout. An assigned profile the repo does not declare is an error, saved by sync with the code `profile-unknown`, and never a reason to take the next source. Sync chooses the profile after its update, in step 5, so an assignment a hub pushes applies at the machine's next sync under sync's unattended rules: nothing in the way is replaced. An assignment never rewrites the `profile` of `machine.yaml`, which applies again once the assignment is gone. `init --profile X` on a machine whose id `machines.yaml` assigns another profile applies X and says in one line that the assignment wins at the next sync.

## Files

```
~/.dotfiles/rig.yaml             the settings aqt-rig reads without building rig.ts: hooks, sync, upgrade, skills.source
~/.dotfiles/rig.ts               the profiles, and the modules it imports
~/.dotfiles/.rig/rig.lock.yaml   what aqt-rig build wrote from rig.ts, which every command reads;
                                 gitignored, and built on each machine
~/.dotfiles/.env.schema          every value templates use, for Varlock (see Values)
~/.dotfiles/.env.local           gitignored: this machine's own values
~/.dotfiles/machines.yaml        the profile of each machine by id (see Profile assignment)
~/.config/aqt-rig/machine.yaml      repo path and profile of this machine, and optionally its id, report URL and whether extensions run (see Profile assignment, Report and Extensions)
~/.config/aqt-rig/age.key           mode 600: this machine's age key for the repo's secrets
~/.config/aqt-rig/report.token      mode 600, one line: the token a report sends, never printed (see Report)
~/.local/state/aqt-rig/         mode 700: last results, the last rendering of each generated file and whether it used a secret, links rig made, logs,
                                the locks, and on Windows the Task Scheduler definitions (timer/)
~/.local/state/aqt-rig/extensions/<commit>-<n>/  the installed extensions (see Extensions)
```

```yaml
# rig.yaml
hooks:
  pre-push: true                                       # see The pre-push hook
sync:
  branch: main
  every: 1h
  commit: [common/agents/skills]                       # paths sync may commit by itself
  manifest: common/agents/upstream-skills.json         # skills listed here are never committed by sync
  quiet: 10m                                           # a skill is committed only after 10 minutes without a change
upgrade:
  every: weekly                                        # or daily
  managers: [mise, brew-formulae]
```

`sync.every` is at least a minute.

A repo writes its profiles and modules in TypeScript (see The config in TypeScript).

A profile has an `os` (`linux`, `mac` or `windows`), the modules it uses in order, and optional `vars`. A module's paths are relative to the folder of its file, and a target a later module declares again takes the later module's source. `default` maps an OS to a profile for that OS. Reading the profiles fails when a profile's `os` is none of these, or when `default` names a profile that does not exist or one for another OS. Sync's steps 0 to 4 read only `rig.yaml`, so a broken profile list stops only the `apply` of step 5.

A module holds `install`, `link`, `generate`, `clean` and `afterLink`. Install steps install the mise, Brewfile, winget and apt lists.

A target may be any path, also one outside the home folder, with two exceptions that are problems. A `link` or `generate` target that is the home folder or a folder above it, such as `~`, `~/..` or `/`, would move the home folder aside. And a target inside the folder of a `link` target of the same profile, such as `~/.config/nvim/local.lua` beside `~/.config/nvim: nvim`, would be made inside the repo, since that folder leads there; only a link to the very file the folder link already reaches, which changes nothing, is allowed. On macOS and Windows profiles the comparison ignores case. The check compares targets as written, so `apply` also refuses to make a link or write a file in a folder that lies in the repo, which catches a target written another way, such as an absolute or relative path under a folder link written with `~`. It follows the links on the way name by name, as the system does, applies `..` in a link after the link, and compares folders as files, not spellings. A target with `..` after a name other than `~` is a problem, since after a link to a folder `..` leads where the path does not show; `~/../other` stays the owner's choice. It also refuses a target that is the repo or a real folder above it, which replacing would move aside. That link or file fails, and the repo stays as it was.

A problem in a config file names the file, by its slash path relative to the repo, and the line, as in `rig.ts:7: profile lin: os: bsd is none of linux, mac, windows`. A command that reads the config stops at the first problem it finds and says how many more there are, which `aqt-rig validate` lists.

## The config in TypeScript

rig.ts is an authoring layer only: `aqt-rig build` runs it once and writes the lock file, `.rig/rig.lock.yaml`, which git ignores and each machine builds for itself, and every other command reads that file. No command but `build`, and the commands below that rebuild a lock file that is not fresh, runs rig.ts, and aqt-rig runs it itself, so no machine needs Node or mise to build or apply (see Building and keeping it deterministic). Extensions are programs of their own, which run with Node after `sync`, `apply` and `upgrade` when the repo has any: the `node` on the tool path, or one `init` downloads (see Extensions).

```
rig.yaml           hooks, sync, upgrade, skills.source; no profiles, default or modules
rig.ts             export default rig({profiles, default, skills}); imports the modules
<any>/<file>.ts    import { module } from "./$rig.ts";
                   export const name = module(import.meta, {use, install, link, generate, clean, afterLink})
.rig/aqt-rig.ts    the helpers' types for an editor and tsc; gitignored, written by new, init, build and apply
.rig/types/        <folder>/$rig.ts: the helpers typed with the files of that folder, which tsc finds for
                   ./$rig.ts through rootDirs in tsconfig.json; gitignored, written with .rig/aqt-rig.ts
extensions/<name>/index.ts  an extension, which runs on machines after sync, apply and upgrade (see Extensions)
.rig/rig.lock.yaml written by aqt-rig build on each machine; gitignored; never edited by hand
```

### Finding the config

`rig.ts` at the repo root, beside `rig.yaml`, is the one entry: it exports the profiles and imports every module, directly or through other files.

`hooks`, `sync`, `upgrade` and `skills.source` stay in `rig.yaml`, because sync reads them before and after it pulls, `status --brief` reads them at every login, and the types rig.ts imports are written from `skills.source` before rig.ts runs; none may depend on rig.ts. Each other key that rig.ts owns is a problem in `rig.yaml` that names where it goes: `config`, which earlier versions read, says to remove it, `profiles` and `default` say to write them in `rig()`, `modules` says to declare each with `module()`, and a `skills` key other than `source` says to write it in `rig({ skills })`. `rig.yaml` takes no anchors, aliases or `<<` merge keys, no key written twice and no second YAML document, so each setting is read as it is written.

### Where the lock file lives

The lock file is `.rig/rig.lock.yaml`, which `.gitignore` keeps out of git. `rig.ts` and what it imports are the only source of truth in git, two machines' config edits merge as plain TypeScript, and each machine builds its own lock file.

An unattended `apply`, such as sync's, builds the lock file when it is missing, stale or edited, before it reads the plan. This is the one place an unattended run runs rig.ts. The code it runs, rig.ts and its imports, came from the remote with the last update, as the install steps that run after it did. It builds only when `rig.yaml`, `rig.ts` and the files the lock file there lists are each a tracked file that equals HEAD's; an untracked file, an ignored one included, or one with changes holds the run back for an edit in progress, without building, and names the files. That check is cheap and only saves a build; what decides is the content. An unattended run applies a lock file, one it just built or one that was fresh already, only when every file it records was built from exactly the bytes that the commit the run started on has for that path, compared the way the lock file's hashes compare, CRLF as LF, and `rig.yaml`, read at that moment, equals that commit's. The plan reads the lock file and `rig.yaml` again right after, so a change between those two reads is the one thing this check does not see. A path the commit has no regular file for fails, so does a file marked assume-unchanged or an ignored one whose bytes differ, since git's status shows neither, and so does a checkout that moved to another commit while the lock file was built, which the next run applies. Anything else holds the run back, names the files, and only skills link.

When the build fails, the run holds back: install steps, links, after-link steps and generated files wait, and it never applies the lock file that is there. Skills link from that lock file when it is stale, and wait too when it is missing or edited, since then nothing says which agent gets which skill. The saved reason, which `status` and `status --brief` print, names the state and the failure: `.rig/rig.lock.yaml is stale and could not be built here: could not run rig.ts: Error: not yet at rig.ts:1:7`, with the lines of the failure joined by spaces. A held back run makes the next sync apply again, so every sync tries the build until it succeeds.

`new` builds the lock file of the repo it writes, and `init` builds it after it clones. No command says to commit it.

A `rig.lock.yaml` at the repo root, which earlier versions of aqt-rig let a repo commit, is never read, and `validate` names it: `rig.lock.yaml: is not read, since each machine builds .rig/rig.lock.yaml itself; remove it with git rm rig.lock.yaml, then commit`.

### Modules

`module(import.meta, spec)` declares a module, with paths relative to the folder of the file that calls it; the lock file writes `afterLink` as `after-link`. A file imports `module` and `rig` from `./$rig.ts`, which aqt-rig serves as the helpers to a file in the same folder only, and refuses to any other, so the types tsc gives a file always describe that file's folder. The name is aqt-rig's: a file named `$rig.ts`, `$rig.tsx` or `$rig.d.ts` where a module imports `./$rig.ts` stops the build with a message that names it, since tsc would check against that file while the build runs the helpers. Importing them from `.rig/aqt-rig.ts` works too, with sources typed as any text. `use` lists modules it builds on. A profile's `use` lists modules, never folders. A profile applies its modules depth first, each module once, after the modules it uses, in the order written. A module is named after the file and the export that hold it, such as `common/rig.ts#git`, or after its file and its place among that file's modules when it is not exported. Two modules with one name, such as an export named `2` and the second module of the same file that is not exported, stop the build with a message that names both. A `use` that leads back to a module it came from, which only a change to a `use` list after `module()` can make, stops the build and names the modules of the cycle; a module that two others use is not a cycle. A profile or module may have any name, `__proto__` included.

### Types

`.rig/aqt-rig.ts` gives `os` and `default` as literal unions (`default` names only a profile of that OS), rejects unknown keys in object literals, allows only targets under `~/`, and types `vars` from `.env.schema`: every declared name, as `number` for `@type=number` or `port`, `boolean` for `boolean`, the options of `enum(...)`, and `string` otherwise. A name the schema does not declare is a type error.

### Typed sources

For each folder that holds a `.ts` or `.mts` file, outside `.git`, `.rig` and `node_modules`, the commands that write `.rig/aqt-rig.ts` also write `.rig/types/<folder>/$rig.ts`. It re-exports the helpers, exports `Source`, the union of the files and folders below that folder, and declares a `module()` whose `link` and `generate` sources are `Source`, so a misspelt source is a type error with tsc's `did you mean` for a close one. They remove the one of a folder that no longer holds TypeScript.

- Which files: in a git checkout, the ones `git ls-files --cached --others --exclude-standard` lists and the working tree still holds, so a file git ignores, such as `.env.local`, is no source, since a link to it works on one machine only. Outside a git checkout, every file below the folder. `new` writes them after `git init`, so a new repo's `.gitignore` applies from the start. A folder is a source when it holds a listed file; an empty folder is none.
- Size: the union lists three levels, or fewer when three would be more than 1000 paths, and for each folder at the last level it lists, any path inside it, so a large tree costs tsc a bounded union and a deeper path is any text.
- Import: `./$rig.ts` resolves through `"rootDirs": [".", ".rig/types"]` in the repo's `tsconfig.json`, which makes `./$rig.ts` in `base/rig.ts` resolve to `.rig/types/base/$rig.ts`. Without that line, tsc and the editor report `Cannot find module './$rig.ts'`; the build does not need it, since aqt-rig serves `./$rig.ts` itself.
- A computed source, such as `name + ".conf"`, is text and so a type error. `import { type Source } from "./$rig.ts"` and `(name + ".conf") as Source` take it unchecked.
- The types are as old as the last time aqt-rig wrote them: a new folder has no `./$rig.ts`, and a new file is not yet a source, until the next `aqt-rig build`.
- An aqt-rig without typed sources fails to build a rig.ts that imports `./$rig.ts`.

What the types cannot see stays with `build`, `validate` and `apply`. They report a source that does not exist: one cast with `as Source`, a path past the listed levels, a source of a module that imports `.rig/aqt-rig.ts`, or one the types were too old to check. The content of a template, such as a variable nothing defines, is theirs alone.

### Building and keeping it deterministic

`aqt-rig build` writes `.rig/aqt-rig.ts`, then runs rig.ts in a JavaScript engine built into aqt-rig: esbuild removes the types, and sobek, an engine written in Go, runs the modules. No Node, mise or other program takes part, so the build needs nothing on the machine but aqt-rig. aqt-rig has no type check of its own: types are the editor's and `tsc --noEmit`'s, in the repo or its CI, and `validate` says so. The example, and so `aqt-rig new`, puts a `mise.toml` at the repo root that pins `node` and `"npm:typescript"`, so `mise exec -- tsc --noEmit` runs the check; it serves tsc only.

After it writes the lock file, `build` checks what it built as `validate` does, but without Varlock, so the values and the variables templates use go unchecked. It prints each problem as `validate` does and exits 1 when there is one. The lock file stays written, since it is a correct build of rig.ts.

The result must depend on the files rig.ts loads and on nothing else. The lock file counts as fresh while the hashes of those files match, and an unattended run applies only a lock file built from the bytes HEAD has for them (see Where the lock file lives). Anything else rig.ts could read, such as the clock, the environment, the network or a file it did not load, would leave the lock file fresh while it is wrong, until one of the hashed files changes. So rig.ts runs with nothing to read but those files, under these rules:

- Process: aqt-rig starts itself again as a child process with an empty environment (on Windows, Go still passes `SYSTEMROOT`, which Windows needs) and two arguments: a hidden one that only this child takes, and the repo. An argument, unlike a variable, does not pass on to the programs a command starts, so no command run from aqt-rig turns into the child by accident. The child runs rig.ts, writes the result and the bytes of every file it loaded to standard output as JSON, and exits, so a rig.ts that runs away ends the child, never the aqt-rig that started it. The child's standard input is empty and it asks nothing.
- Memory: the child stops once the objects rig.ts holds pass 512 MiB, a hundred times what a config needs, with `aqt-rig: rig.ts used more than 512 MiB of memory, which no config needs`. A watcher in the child reads every 10 milliseconds how much the last garbage collection found rig.ts holding, so garbage does not count. The collector's limit is 640 MiB, a quarter more, so near 512 MiB it still has room and does not run back to back, and its next collection finds rig.ts over. The watcher also stops the child once the Go heap, garbage included, passes 640 MiB, with `aqt-rig: rig.ts made the heap pass 640 MiB, uncollected garbage included, which no config needs`. The heap counts an allocation when it is made, so this stops a single huge allocation and a builtin that allocates without returning to rig.ts, such as `new Array(2 ** 30).fill(0)`, before any collection. Both are readings, not a hard cap: a rig.ts that holds more than 512 MiB only between two readings and then finishes is not stopped. It works the same on Linux, macOS and Windows; a limit of the operating system would not: Linux's `RLIMIT_AS` counts address space Go reserves without using it, macOS does not enforce it, and Windows needs a job object of its own.
- Time: the child stops after three minutes, or at the caller's deadline when that comes first, and the message names the time it had: `could not run rig.ts: stopped after 3m0s`. Stopping it ends its whole process tree, as for an install step.
- Depth: a call 10000 levels deep throws `RangeError: Maximum call stack size exceeded`, so a recursion that never ends stops before it takes the process down.
- Output: what rig.ts prints through `console` goes to standard error, each argument as `String()` gives it, joined by spaces. The first 1 MiB is shown, followed by a line that says how many bytes more rig.ts printed. aqt-rig keeps at most 2 MiB of the child's standard error, the reason it failed included, and at most 16 MiB of its result, a thousand times what a config needs: a larger result fails with `rig.ts evaluated to more than 16 MiB, which no config needs`. The memory watcher keeps running while the child turns the result into JSON.
- Imports: rig.ts may import only `.ts`, `.mts`, `.js` and `.mjs` files inside the repo and outside `node_modules`, by a relative path or a `file:` URL, so a `node:` built-in, a package, an `https:` URL or a file elsewhere is refused, and so is an import through a link. A file is named by its path alone, so an import with a query or a fragment, such as `./base/rig.ts?v=1`, is refused. A `.json` file is refused, with import attributes or without, since a `.ts` file that exports the data does the same and tsc checks it: `aqt-rig: rig.ts cannot import JSON, as rig.ts does with ./data.json; export the data from a .ts file instead`. Every file is an ES module, `.ts` and `.mts` TypeScript and `.js` and `.mjs` JavaScript, whatever a `package.json` says, so `require` does not exist. Every file loaded, by a computed `import()` as well, is in the lock file's hashes. An `import()` that fails, of a file that does not parse or whose own imports fail too, rejects its promise like any other, so a rig.ts that catches it goes on. Source maps are read only from inside a file, as esbuild writes them: code that `eval` or `Function` runs reads none, so a comment cannot name a file elsewhere on the machine.
- TypeScript: esbuild removes the types and compiles what is more than types, an `enum`, a `namespace` with code and parameter properties, so they run. `import x = require()` fails, since `require` does not exist. Imports stay as written, as tsc's `verbatimModuleSyntax` keeps them, so a type imported without `type` fails with `does not provide an export named`; the example's `tsconfig.json` sets `verbatimModuleSyntax`, so tsc reports it first. A file that does not parse stops the build at its line and column: `rig.ts:3:15: Unexpected "="`.
- Syntax: esbuild compiles async generators and `for await` for sobek, but some newer syntax still fails: the regular expression flags `v` and `d` throw `SyntaxError: Invalid flags supplied to RegExp constructor 'v'`, an `import()` with a second argument fails with `dynamic import requires exactly one argument`, a decorator does not parse, and `using` throws `TypeError: Object not disposable`, since `Symbol.dispose` and `Symbol.asyncDispose` are not defined.
- Globals: rig.ts has the language's own globals and `console`, and nothing else: `AggregateError`, `Array`, `ArrayBuffer`, `BigInt`, `BigInt64Array`, `BigUint64Array`, `Boolean`, `DataView`, `Date`, `Error`, `EvalError`, `Float16Array`, `Float32Array`, `Float64Array`, `Function`, `Infinity`, `Int16Array`, `Int32Array`, `Int8Array`, `Iterator`, `JSON`, `Map`, `Math`, `NaN`, `Number`, `Object`, `Promise`, `Proxy`, `RangeError`, `ReferenceError`, `Reflect`, `RegExp`, `Set`, `String`, `Symbol`, `SyntaxError`, `TypeError`, `URIError`, `Uint16Array`, `Uint32Array`, `Uint8Array`, `Uint8ClampedArray`, `WeakMap`, `WeakSet`, `console`, `decodeURI`, `decodeURIComponent`, `encodeURI`, `encodeURIComponent`, `escape`, `eval`, `globalThis`, `isFinite`, `isNaN`, `parseFloat`, `parseInt`, `undefined` and `unescape`. What Node or a browser adds, such as `Intl`, `URL`, `structuredClone`, `TextEncoder`, `atob`, the timers, `process`, `fetch`, `performance`, `WeakRef` and `FinalizationRegistry`, is not defined, and reading it throws `ReferenceError: Intl is not defined`. A list of what to allow stays complete as the engine changes, where a list of what to refuse would not.
- Clock and chance: `new Date()` without arguments, `Date()`, `Date.now` and `Math.random` throw `aqt-rig: rig.ts must give the same result on every machine and every run, so it cannot ...`. A `Date` of a given time works, and so do `Date.parse` and `Date.UTC`. `console` is only `log`, `info`, `debug`, `warn` and `error`, frozen.
- Time zone and locale: the time zone is UTC on every machine, so `new Date(0).toString()` is `Thu Jan 01 1970 00:00:00 GMT+0000 (UTC)` and a time without a zone, such as `Date.parse("2026-01-02T03:04:05")`, is read as UTC. The `toLocale` methods and `localeCompare` ignore the locale they are given and give one result everywhere: `01/01/1970, 00:00:00` for a date, and for a number what `toString` gives.
- Messages: a failure names a file by its path in the repo and a position as `file:line:column`, with the column counted from 1 as an editor counts. A stack keeps 10 frames and then says how many more it had. No message holds the home folder's path: a path inside it reads as `~/`, as in `rig.ts may import only .ts, .mts, .js and .mjs files inside the repo, not ~/outside.ts`.
- Files that change: a file rig.ts loaded that changed while it ran fails the build with `base/rig.ts changed while rig.ts ran; build again`, since the hashes would describe bytes that did not run.
- Paths of this machine: A build fails when a text in the result holds the absolute path of the repo or of the home folder, as `import.meta.dirname`, `import.meta.filename` or a stack trace gives it, in any case and with either slash, since such a path goes stale when the checkout moves while the hashes stay the same and the lock file still counts as fresh. The path must end where a name cannot go on, so with the repo at `/tmp/rig` the texts `/tmp/rig` and `/tmp/rig/base` fail and `/tmp/rig-cache` does not.

These are guardrails against accidents, not a proof that a result depends on nothing but the files rig.ts loaded.

### The lock file

`aqt-rig` turns the JSON into the lock file: a header that says it is generated, a `generated` block, then `profiles` (sorted by name, each with `os`, the flattened `include` list of module names, and `vars`), `default`, and `modules` (sorted by name, keys in the order `dir`, `install`, `link`, `generate`, `clean`, `after-link`). Indentation is two spaces, lines end in LF, a multi-line command is a literal block, and text that YAML 1.1 reads as a boolean, such as `yes`, is quoted. The `generated` block records the lock format, the version of what aqt-rig runs rig.ts with (`helpers`: the engine, its globals and the helpers it serves, since no file of the repo holds them), the first 16 hex digits of the SHA-256 of each file rig.ts read, and the same hash of the body after the block. Hashes read CRLF as LF, so a checkout that converts line endings hashes the same on every OS.

The lock file is read by the aqt-rig that built it, or by the next one installed on the same machine, so one in another format or built with other helpers is stale, and the next build replaces it: `it was built by another aqt-rig, with format 1 and helpers 1, where this one has 2 and 2`. A format or helpers change needs no step between releases.

### Lock states

`aqt-rig` checks the lock file without running rig.ts:

| State | When |
|---|---|
| fresh | every recorded hash matches |
| missing | there is no `.rig/rig.lock.yaml` |
| stale | a recorded file changed or is gone, or the format or the helpers are not this `aqt-rig`'s |
| edited | the body's hash differs, the `generated` block does not parse, or a key stands above it, where the hash does not reach |

The lock file's YAML may not repeat a key in a mapping. A file the lock file lists that is now a link makes it stale, so a build at a terminal reports the import through a link.

### What each command does with a lock file that is not fresh

- `apply` and `init` build the lock file again when it is stale, missing or edited, before they read it, at a terminal or not, and say so: `.rig/rig.lock.yaml was stale (rig.ts changed since it was generated); built it again from rig.ts`. `init` builds it after it clones. `apply --dry-run` and `diff` build it in memory, plan from that, write no file, and say `.rig/rig.lock.yaml is stale (...); planned from rig.ts as it is, and the next apply or aqt-rig build writes it`. A build that fails stops the command.
- An unattended `apply`, such as sync's, builds it under the rules of Where the lock file lives. `status` never runs rig.ts, and shows the problem on its `files` line.
- `validate` builds a lock file that is not fresh in memory and checks that, as `apply --dry-run` plans from it, writes no file, and says so on standard error. A rig.ts that does not build is its one problem: `rig.ts: does not build:` followed by the error. With a problem in `rig.yaml` it builds nothing, and a lock file that is not fresh is a problem on `.rig/rig.lock.yaml` with the reason.
- A real `apply`, `init` and `build` take the run lock that sync holds before they build or choose a profile, so a build never changes the lock file under a running sync.
- Building writes the lock file through a temporary file that is renamed into place, so a run that reads it while a build writes sees the old file or the new one. The rename replaces a lock file that is a link instead of writing through it, and a build fails when `.rig` is a link that leads out of the repo, so a build writes only inside the repo.

### The helper file

`.rig/aqt-rig.ts` is not committed: `.rig/` is in `.gitignore`. Besides `rig()` and `module()`, it holds what extensions use: `Event`, `Status` and `readEvent()` (see Extensions). The build serves the helper that is built into `aqt-rig` for `.rig/aqt-rig.ts` and for every `./$rig.ts`, so their bytes never reach `files`. The file on disk is there for an editor and `tsc` only; `new`, `init`, `build` and an `apply` at a terminal write it, in Go and only when its bytes differ. A config repo's CI runs `aqt-rig build` before `tsc --noEmit`.

### The pre-push hook

`hooks: {pre-push: true}` in `rig.yaml` gives the clone a git `pre-push` hook that refuses a push whose rig.ts does not build or builds a config with problems, so a broken config never reaches the other machines, whose syncs would hold back on it. Without the key it is off, and nothing changes for a repo that does not ask for it.

A real `init`, `apply` and `build`, and `sync` when it is not a dry run, make the hook match the setting. Sync does it after its update and before its push, from `rig.yaml` as the commit the checkout is then on has it, never from the working tree, so a commit that turns the hook on or off takes effect for the next push, and an edit nobody committed changes nothing. `init`, `apply` and `build` read the working tree's `rig.yaml`, since there a person acts on what they see. The hook lives in the clone's hooks folder: `.git/hooks`, or the folder `core.hooksPath` names when that folder is inside the clone's git folder. Its text is:

```sh
#!/bin/sh
# Written by aqt-rig for hooks.pre-push in rig.yaml; aqt-rig replaces or removes this file.
if ! command -v aqt-rig >/dev/null 2>&1; then
  echo "aqt-rig: not on PATH, so this push goes ahead without a check of rig.ts" >&2
  exit 0
fi
aqt-rig hook pre-push "$@"
code=$?
if [ "$code" -eq 2 ]; then
  echo "aqt-rig: this aqt-rig cannot check pushes, so this push goes ahead; upgrade aqt-rig" >&2
  exit 0
fi
exit "$code"
```

A missing `aqt-rig` lets every push through with that line, since a missing tool must not stop every push, and so does one too old to have the `hook` command, which exits 2 for wrong usage. aqt-rig knows its own hook by the second line, and replaces a hook of its own whose text differs, such as an older version's. It never follows a link: a `pre-push` that is a link, even one that leads nowhere or to aqt-rig's own text, is someone else's, a new hook is created only where nothing is, and the hooks folder counts as inside the git folder only after the links in both paths are resolved.

- A `pre-push` aqt-rig did not write stays as it is, and the command says so with the line to add: `.git/hooks/pre-push is not aqt-rig's, so it stays; to check pushes, add this line to it before anything reads standard input: aqt-rig hook pre-push "$@" || exit 1`. With `core.hooksPath` naming a folder outside the git folder, such as a committed `.githooks`, aqt-rig writes nothing there and gives the same line for that folder's `pre-push`.
- With the setting off, they remove aqt-rig's own hook and nothing else.

`aqt-rig hook pre-push <remote> <url>`, a hidden command, is what the hook runs. It works on the repo git runs it in, the current folder, never the one `machine.yaml` names, and takes no lock, since sync's own push runs it while sync holds the run lock. It reads git's lines, `<local ref> <local sha> <remote ref> <remote sha>`, and for each ref:

- A deletion, whose local sha is all zeros, passes.
- The range starts at the remote sha. For a new branch, whose remote sha is all zeros, or a remote sha this clone does not have, it starts at the merge base of the local sha and the remote's default branch, `refs/remotes/<remote>/HEAD`, and when there is none, every file of the pushed commit counts as changed.
- The push is checked only when the range changes a file the build reads: what is at `rig.yaml`, a file that ends in `.ts`, `.mts`, `.js` or `.mjs`, anything by one of aqt-rig's helper names `$rig.ts`, `$rig.tsx` and `$rig.d.ts` or inside it, which fails the build of its folder, or what is at `.env.schema`, which fails the build when it is a folder. It is checked too when the range changes what a link or a template may name: it deletes or moves a path, turns it into another kind of entry, such as a file into a link, or adds a link or points one elsewhere. The trees at both ends are compared, not the log, so a push that only adds or edits own skills, as sync makes, passes without a build.
- A checked push refuses a commit whose `rig.yaml` or `.env.schema` is a link, a folder or a submodule, since aqt-rig reads each only as a file. It reads the pushed commit's `rig.yaml`. One that does not parse refuses the push, since it would stop every machine that pulls it. A commit without `rig.yaml` is no config repo and passes.
- A checked push builds the pushed commit, never the working tree. The hook writes the files of that commit's tree the build reads, as the step above names them, from git objects into a new temporary folder and runs the build there in memory as `aqt-rig build` does. Nothing else is written, so a skill or an image is not copied for every push, and a file whose name the machine cannot hold does not fail it. The build reads `.env.schema` and the skill names too, but only for types it removes, and serves `.rig/aqt-rig.ts` and every `$rig.ts` itself. Links and submodules are not written: one rig.ts never imports changes nothing, and an import through one fails as a missing file. A folder, link or submodule by a helper name is written as an empty folder, so the build fails where the commit would fail it, and what such a folder holds is not written. The folder is removed afterwards. The hook runs no Varlock, which only some machines have, so the values and the variables templates use are left to `validate`, which the workflow `new` writes runs.
- The push is refused when rig.ts does not build: it does not parse, throws, or imports what it may not. The refusal names the ref, the commit and the error, with paths relative to the repo and never the temporary folder, and exits 1, which makes git refuse the whole push: `aqt-rig: refused the push of refs/heads/main: rig.ts at 1a2b3c4 does not build: could not run rig.ts:` followed by the error.
- The push is refused too when what rig.ts built has a problem `build` would report: an unknown key, a step field, an `include` or a `default` that names nothing, a problem of the `skills` block, or a link source, template or skill folder the commit does not hold. Sources and skills are looked up in the list of the commit's files, so none of them is written, and found as a clone would find them. A link in the commit is followed through that list one name at a time, as a checkout that holds links resolves it, so `missing/../b.conf` names nothing even with `b.conf` there, and `b.conf/` needs a folder. A link that leads outside the repo or to nothing names nothing. This models a checkout that holds links; on Windows with `core.symlinks=false`, git writes a link as a file that holds its target, which `validate` there finds, so the hook's check of the committed modes is the rule that holds on every machine. A submodule is the empty folder a clone leaves for it, so it can be a link source but not a template. Paths are compared as git spells them, case included, so a source that differs from its file only in case is refused, as Linux would refuse it, and no rule of the machine's OS for names applies, so `mods/aux` is a source on Windows too. What the folder does not hold goes unchecked: the syntax of templates, `machines.yaml`, a `rig.lock.yaml` at the root and `skill-profiles.json`. The refusal lists the problems one per line, as `validate` prints them: `aqt-rig: refused the push of refs/heads/main: the config at 1a2b3c4 has problems:`.

### Problems

A problem in a module of the lock file is reported on the line of the file that exports it, such as `common/rig.ts:4: module common/rig.ts#common: link: ~/.tmux.conf: tmux.con does not exist`, and a problem in a profile on the line of `rig.ts` that names it. Positions inside a module are not kept, since the lock file would change with every edit above them.

### One loader

Every command reads the lock file with one loader. The lock file holds the modules inline, and a profile's `include` names modules only: an `include` that names no module is a problem. A module's `dir`, by default the repo root, is where its paths start.

### Held back

The inputs of a plan are `rig.yaml`, `machines.yaml`, `rig.ts`, the lock file, the files the lock file lists, and the templates. The lock file is ignored by git, so it never counts as uncommitted.

## Skills

The config's `skills` block says where the shared skills are and which agent gets which. It sits in `rig.ts` beside `profiles`, and the lock file holds it. It is the same for every profile.

```ts
export default rig({
  profiles: { ... },
  skills: {
    agents: {
      claude: {},                                  // links into ~/.claude/skills
      agents: { exclude: ["pdf-*"] },              // glob patterns of skill names it leaves out
      opencode: { dir: "~/.config/opencode/skills" },
    },
    requires: { "pdf-tools": "pdftotext" },        // a skill, and the command it needs on the tool path
  },
});
```

```yaml
# rig.yaml, only when the source is not the default
skills:
  source: common/agents/skills
```

- A skill is a folder directly under `source` that holds a regular `SKILL.md`. `source` is a slash path from the repo root, defaults to `common/agents/skills`, and must be one of the `sync.commit` folders, where sync looks for skills. Any other value, when agents are declared or `rig.yaml` sets `source`, is a problem `validate` reports, naming those folders, and the skills phase of `apply` fails on it. `source` is set in `rig.yaml`, which holds nothing else of the block, because the types rig.ts imports are written from it before rig.ts runs.
- Each agent under `agents` gets a link per skill in its folder. The folder is `dir`, a path under `~/` that does not climb out with `..`, and defaults to `~/.<name>/skills`. An agent whose folder leads out of the home folder through a link fails the skills phase before anything is linked or removed. `exclude` lists glob patterns of skill names the agent leaves out; a malformed one is a problem. Two agents whose folders are the same or one inside the other, compared name by name without case on macOS and Windows, are a problem; when they only meet through a link on the machine, which `validate` cannot see, the skills phase fails before anything is linked.
- `requires` maps a skill to a command that must be on the extended tool path before any agent gets it.
- Without a `skills` block, or with one that names no agent, no skill is linked, as before with no `skill-profiles.json`.
- `common/agents/skill-profiles.json` is not read any more. A repo that still has it gets a problem from `validate` and a failed `skills` line from `apply` and `status` that name the agents and `requires` it holds and say to move them into `skills`.
- `.rig/aqt-rig.ts` types the keys of `requires` as the skill names under `source` when it is written, so a misspelt skill is a type error, and the types, the linker and sync agree on where skills are. `exclude` stays text, since it holds patterns.
- The loader checks the block, and `validate` reports: a key other than `agents` and `requires` in `rig({ skills })`, whose `source` is written in rig.yaml, or other than `dir` and `exclude` in an agent; a `dir` outside the home folder; a skill under `requires` that is not a skill folder under `source`, with `did you mean`; an agent folder that is also the target of a `link` of a module some profile uses; and a `source` that is inside no `sync.commit` folder, since sync would never commit those skills.
- Cleanup in an agent folder removes only links shaped like the ones aqt-rig makes: a link whose own name is the name of the skill folder it points to. A link such as `~/bin/quick-review` to the `review` skill is the owner's and stays.
- Each apply that is not a dry run records in the state the source and the agent folders it linked. The next apply removes, from every recorded folder that is no agent's folder any more, the links shaped as above that point into the recorded or the current source, and from an agent's folder those that point into a recorded source the config no longer names. It touches nothing else in such a folder and never deletes the folder. Every recorded folder it would remove links from gets the guards of an agent folder, whether it is still an agent's or not: when it leads out of the home folder, or it or the folder above it is a link, it is skipped and reported. Nothing is retired when the skills phase is refused, and the recorded layout holds only the agents whose skills were linked, not a blocked one. On a machine whose state records no layout yet, nothing is cleaned this way. aqt-rig does not record each skill link: a link named like a skill that points at that skill in the recorded source counts as its own, as it does in a current agent folder.
- Skill links follow the one linking rule (see `aqt-rig apply`). An agent folder that is itself a link, for example to a whole skills folder of an old checkout, gets nothing linked into it, and the run fails for that agent until the owner removes the link.

The manifest of copied skills (`sync.manifest`) stays a JSON file, since a tool writes it.

## `aqt-rig new`

Writes the example config repository from `examples/config-repo` into `<dir>`, or into the folder `init <git-url>` would clone into, and runs `git init` there on the `sync.branch` of its `rig.yaml`. It refuses a folder that exists and is not empty, before it asks anything. It commits nothing: the first commit and the remote are the owner's, and `init` takes over from there. Until the owner adds a remote, the repo is local only, and `sync` keeps it that way without complaint.

It asks these questions at a terminal, in this order, each one only when its flag is not given and the earlier answers make it matter. Each has a default, and pressing Enter through all of them writes a repo that validates and applies:

| Question | Flag | Default | Asked when |
|---|---|---|---|
| Where shared secrets come from: SOPS, 1Password or nowhere | `--secrets sops\|1password\|none` | `sops` | always |
| Existing 1Password field to test a connection with | `--onepassword-probe REF` | no default | 1Password |
| Which agents get the shared skills | `--agents claude,agents,opencode,codex` | `claude,agents` | always |
| A pre-push hook that refuses a push whose rig.ts does not build | `--pre-push=true\|false` | `true` | always |
| A GitHub Actions workflow that checks the config | `--workflow` | no | this aqt-rig is a release |

Without a terminal no question is asked and the flags and defaults decide; `--yes` does the same at a terminal. The form is drawn with `huh`, which draws its menu even when standard input is not a terminal, so `new` checks for a terminal itself, as every other question does.

What each answer writes:

- Every answer writes into the example. `new` then builds `.rig/rig.lock.yaml` from the `rig.ts` it wrote, so the new repo validates and applies at once.
- `none` leaves the `@setValuesBulk` header out of `.env.schema`.
- `1password` replaces that header with the pinned Varlock 1Password plugin and a first-line `# aqt-rig: 1password op://vault/item/field` comment. The reference is to an existing field a service account should be able to read, not the value of the field. The preset does not write a token or a secret. Add `NAME=op("op://vault/item/field")` to the schema for each value a template needs.
- The agents are the `skills.agents` block of `rig.ts`: `claude` and `agents` in their default folders, `opencode` with `dir: ~/.config/opencode/skills`, and `codex` with `dir: ~/.codex/skills`. No agent leaves the block empty, so no skill is linked.
- The pre-push hook is `hooks: {pre-push: true}` in `rig.yaml`, which the example has; `false` writes `pre-push: false`.
- The workflow is `.github/workflows/aqt-rig.yml`, which runs on every push and pull request on `ubuntu-latest`. It downloads the release of the aqt-rig that ran `new`, `aqt-rig_<version>_linux_amd64.tar.gz` from the GitHub release `v<version>`, checks it against the release's `checksums.txt`, and, with `AQT_RIG_REPO` naming the checkout, runs `aqt-rig validate`, `aqt-rig build` and `mise exec -- tsc --noEmit` after `jdx/mise-action` installed the repo's `mise.toml`. Both actions are pinned to full commit SHAs, with the release tag in a comment, as this repo's own workflows pin them. A rig.ts that does not parse or throws fails `validate`, and so the job. `validate` comes first, so the job lists every problem before `build` stops on them, and `build` comes before `tsc`, since it writes `.rig/aqt-rig.ts` and the source types for `tsc`. A build that is not a release, such as `dev` or a version with a suffix, has no release to download, so `new` does not offer the workflow and refuses `--workflow`.

It ends with the commands to type next, which work from any folder: `aqt-rig apply --dry-run --repo <dir>`, which shows what would change on this machine, and `aqt-rig init --repo <dir>`, which sets the machine up, remembers the repo and turns the timer on. When `--home` or `$AQT_RIG_HOME` chose the home, both add `--home <home>`, so they reach that home from the same shell, and when it is not the user's own, `init` on Linux adds `--no-timer` (see `aqt-rig timer on|off`). The commands are for PowerShell on Windows, which a line under them says, and for POSIX sh elsewhere. A path with anything but ASCII letters, digits and `-_./:` (and backslash on Windows) is printed in single quotes. Inside them, sh gets each `'` as `'\''`, and PowerShell gets each of `'`, `’`, `‘`, `‚` and `‛` doubled, since it ends a single-quoted string at any of them. So `$`, `[`, spaces and quotes reach the command as written. A path with a line break cannot be copied that way, since the output indents the line after it, so `new` then prints no command and says to type them by hand. A last line says the first commit is the owner's and a remote is optional.

## `aqt-rig init`

Clones the repo when a URL is given and the folder is missing, otherwise uses the checkout that exists. Writes `machine.yaml`, prepares values, runs `apply`, turns the timer on unless `--no-timer`. Without a URL the repo comes from the rule in Which repo a command works on, so `init` in a new repo's folder sets the machine up from it and remembers it.

`init` downloads the tools the repo needs and this machine lacks (see Values for how they are found and where they go): Varlock when the repo has an `.env.schema`, sops when it has `secrets.sops.json` or `.sops.yaml`, or its `.env.schema` runs `sops` with `exec()` or `$()`, as the one `aqt-rig new --secrets sops` writes does, and Node when the commit the checkout is on has an extension, `extensions/<name>/index.ts`, extensions are not `off` in `machine.yaml`, and neither a `node` on the tool path that runs `.ts` files without a flag nor aqt-rig's own Node is there (see Extensions). `--install-tools ask` (the default) asks once at a terminal, naming the tools and their total download size. A tool with no download for this OS and architecture, such as Varlock on Windows on arm64, is a warning line before that question, which offers only the tools it can download. `auto` downloads without a prompt, even without a terminal, and `never` skips the download. `ask` without a terminal skips it too. A declined or failed download is one warning line, and `init` goes on to apply, where the files that need values wait. Install or after-link steps in the repo may still install their own tools. When the repo declares the 1Password preset and no existing credential can read the field, `init` offers `secret connect` at a terminal before applying. Declining either prompt does not stop the rest of the machine setup.

- `init` writes `repo` and `profile` in `machine.yaml` and keeps the id and the report URL there. An assigned profile is applied without being saved, so `profile` keeps what it held for that checkout. On another checkout it is left empty, since the profile it held belongs to the old one (see Which repo a command works on).
- `--id <id>`, `--report-url <url>` and `--report-token-file <path>` enroll the machine in a fleet. `init` writes the id and the URL to `machine.yaml` and copies the token file into `report.token` with mode 600, under the run lock and before it clones or applies, so its own report already goes out. When another run holds the lock, `init` writes nothing and sends no report. A flag left out keeps what `machine.yaml` has. An id or a URL that `machine.yaml` would refuse is wrong usage. `--report-token-file` alone leaves `machine.yaml` as it is and writes `report.token`. A hub's install script runs `init` with these flags and writes none of aqt-rig's files itself, so a machine that already has a checkout keeps it.
- Without `--profile` it takes the profile Profile assignment picks: an assigned one, else the one the machine already remembers, and only falls back to the `default` for its OS on a machine that has neither. When the repo has no `default` for this OS, `init` at a terminal lets the owner pick one of the profiles for this OS from a list. Without a terminal, or when no profile is for this OS, it fails with a message that names `rig.ts`, the file the profiles are written in, lists every profile with its OS, and names both fixes: `aqt-rig init --profile <name>`, or adding the OS under `default` in that file. When no profile is for this OS, neither fix works, so the message keeps the list and says to add a profile for the OS under `profiles` in that file instead. Cancelling the list stops `init` before it saves a profile, and the message says that nothing was applied. A clone or a build that ran before it stays. `apply` and `sync` fail with the same message when they need the default, and `status` shows it.
- A repo with no profile at all fails with a message that says to add one under `profiles` in that file.
- `--profile` without a name is wrong usage: the message says it needs a name and lists the repo's profiles with their OS. When the repo cannot be found or read, its own error is the message. A value that is one of `init`'s own flags, such as `--profile --home ~/x`, is a flag the parser took as the name, so `init` refuses it as wrong usage before it does anything, names the flag, and lists nothing. Any other value is a name, also one that starts with `-`.
- Changing the profile removes the links the old profile made. `aqt-rig` records every link it creates or replaces, and keeps a recorded link on the record only while it points at its recorded source. `apply` removes a recorded link the profile no longer asks for. A link both profiles make stays, and so does a link `aqt-rig` did not make: a link it finds already in place, such as one the Python installer made, is never recorded.
- An unknown profile stops `init` before it writes `repo` and `profile` to `machine.yaml`.
- At a terminal, the clone may ask for a passphrase, a host key or a login. Without one, it never waits.
- `init` replaces everything in the way without asking, at a terminal and without one, as a yes to `apply`'s question would: real files and folders move aside, and links are removed. A machine that a script sets up then gets every link.
- `init` reports on the checkout it set up after its apply and the timer, like `apply` (see Report), also when it failed, so a hub sees a machine from its enrollment on. The event is `init`.
- A failed install step does not stop `init` from turning the timer on, since the hourly sync retries it. `init` then exits 1.
- A second `init` changes no file: `machine.yaml` is rewritten only when it differs, and the timer is registered again with the same definition.

## `aqt-rig tools`

Downloads the tools the repo needs and this machine lacks, by `init`'s rule and with its `--install-tools` choices, into the state folder of the home it runs with, so templates render on a new machine, or a repo can be tried in a sandbox, before `init`. It applies nothing, writes no `machine.yaml`, leaves the timer alone, offers no `secret connect`, and changes nothing in the repo. Besides the downloads, it leaves only the run lock, which it holds while it decides and downloads, and an empty `<state folder>/extensions`, where it asks a `node` for its version as extensions do. It reads that commit only through the folder's own `.git`, a folder or a file that names the git dir, never through a checkout around it or one that variables such as `GIT_COMMON_DIR` point at. It finds the commit by the exact name of HEAD's branch, and it fetches no object a partial clone left out (`GIT_NO_LAZY_FETCH`, which git 2.44 and later honour). A checkout whose commit git cannot read fails `tools`, and `init` with it, since the commit decides whether extensions need Node. Examples are a branch whose commit object is missing, an invalid `.git`, or a treeless partial clone. A folder without its own `.git`, even inside another checkout, and a branch with no commit yet have no extensions. What keeps it from asking a `node` for its version, such as a file where `<state folder>/extensions` goes, fails it too, instead of counting as a missing Node. With nothing to download it says so and exits 0. A tool still missing afterwards, because `never`, a declined question, `ask` without a terminal, a failed download or no download for this platform left it out, is the warning line `init` prints, and `tools` exits 1, so a script can tell that the tools are not there.

## `aqt-rig apply`

Makes this machine match the checkout as it is. No git.

- Order: install steps, links, skill links, after-link steps, then values and generated files. A step whose check passes is skipped.
- Varlock loads the values only after the after-link steps, so a `varlock` and `sops` that an after-link step installs, such as from a mise file the same run links, render the files on a new machine's first run (see Values). At a terminal the question for missing values comes there, after the after-link steps and after the one question about what is in the way, which `apply` asks while it links. A step whose check reads a generated file sees it one run later.
- Generated files: `aqt-rig` stores, per file, the template as it last rendered it (the base). The stored base is the rendering, not the merged file: a scratch test showed that storing the merged file drops the app's edits on the next run.
  - File equals base, template changed: rewrite.
  - File differs from base, template unchanged: an app edited it. Keep it, report it.
  - Both changed, JSON file: merge by key against the base. A key only the app changed keeps the app's value, a key only the template changed takes the template's, a key both changed keeps the app's value and is reported.
  - Both changed, other file: keep it, report that a template update is waiting.
  - JSON values are compared by type as well as value: `true` and `1` differ. Numbers compare as written, never as floating point, so `9007199254740992` and `9007199254740993` differ, and so do `1` and `1.0`.
  - A live JSON file that does not parse is kept as it is. The failure is recorded and retried on the next run.
  - A live file or a base that cannot be read, for example for lack of permission, is kept as it is and reported with the reason. The failure is recorded and retried on the next run.
  - A file is written to its target in the home folder, through a temporary file beside it that is renamed into place, so a write that is cut off leaves the old file whole. A file that is replaced keeps its mode, so a generated script stays executable; a new file gets mode 600.
  - What is at the target decides the live version. A real file is the live file. A link `aqt-rig` recorded or a link into this repo, such as one into the `out/` folder that earlier versions rendered into, holds the live version while it points into the repo: the file replaces the link with that content and the rules above, and the link leaves the records. A dead link counts as no file. A link to somewhere else or a folder is in the way, under the same rule and the same one question as links. A real file without a base that equals the rendering becomes the base; one that differs is kept and waits like any other file both sides changed.
  - A link to a file somewhere else, such as into another checkout's `out/` folder that an app edited through the link, holds the live version too once someone agreed to replace it: the rules above run on the content it points to, the link becomes a real file with the result, and what it pointed to stays as it was. The temporary file is renamed over the link itself, so a write that fails or is cut off leaves the link in place; only a folder in the way, or a link to one, is cleared before the write: the folder moves to the target's path with `.pre-aqt-rig` added, and the link is removed. Without a stored base, which is the usual case at a cutover, the content is kept as it is and a template update waits, so the app's keys survive and `aqt-rig diff` shows what the template would change. A folder that is in the way, or a link to one, holds no live version. Until someone agrees, the line for the file says what a yes would do and whether the content would change, so a dry run tells it too. A file that waits for values keeps what is in the way until it renders, and until then it is in the way, with a yes or without, since a yes is not remembered: `apply`, its saved result, `status` and `diff` all report it as in the way, and the line `apply` prints for it names the values it waits for. A file in the way never makes sync run `apply` again, since only a terminal can give the yes.
  - `--overwrite <file>` replaces named files with the template. There is no blanket `--yes`.
  - A file's stored base is named after its target without the leading dots, with `-` for `/`: `claude-settings.json` for `~/.claude/settings.json`. Two targets that would get one name, such as `~/.a/b` and `~/a-b`, each get it with eight hex digits of a hash of their target added, so they never share a base or an `--overwrite` name.
  - Templates keep today's syntax (`{{ name|default }}`, `{{ if os == "mac" }}`).
- Links and skill links follow one rule. Where a link should go, a link `aqt-rig` recorded, a dead link and a link into this repo are replaced. Anything else there is in the way: a link to somewhere else, such as into an old dotfiles checkout, a real file or a real folder. It is reported with what it is and, for a link, where it points. At a terminal `apply` asks one question per run that lists everything in the way, naming every real file and folder a yes moves, and on yes replaces all of it: a link is removed without touching what it points to, and a real file or folder moves aside, so a yes deletes nothing. A real file or folder moves to its path with `.pre-aqt-rig` added; a skill moves into a folder beside the agent's skills folder, such as `~/.claude/skills.pre-aqt-rig/review`, because a copy inside the skills folder would load as a second skill. When that path is taken, `-2`, `-3` and so on are added. The output says where they went. A yes covers what the question named: when something else is at the path by the time `apply` gets there, it stays in the way. A replacement whose source is missing removes nothing, and the new link is made beside what is in the way before that is moved, so a link that cannot be made leaves it in place. Without a terminal nothing in the way is replaced. A link counts as dead only when what it points to does not exist; one `aqt-rig` cannot follow, for lack of permission, is in the way. An interrupt during the question replaces nothing. Something in the way never counts as failed, so the after-link steps still run and a dry run exits 0.
- Skill links are never recorded. A link in an agent's skills folder that points into the repo's shared skills, or a dead link into a skills folder `aqt-rig` links into, is removed once the agent no longer gets that skill. An agent's skills folder that is itself a link is left alone, nothing is linked into it, and the run fails.
- Steps run with the extended tool path (mise shims, Homebrew, WinGet links) from a terminal and from a timer alike, and with `HOME` set to the home folder. Nothing else changes for them: `USERPROFILE`, `APPDATA`, `XDG_*` and what a step installs stay this machine's. A real `apply` or `init` for a home that is not the user's own says so in one warning line before the install steps; a dry run does not.
- In an unattended run, such as sync's, a check is stopped after 2 minutes and a step after 30 minutes, and the step fails. Stopping one ends every process it started too: its process group on Linux and macOS, its job object on Windows. That holds also when the step itself has exited and a process it started still holds its output. A step whose check was stopped does not run. At a terminal both run until they end or someone stops them.
- A failed step is reported and retried on the next run.
- A generated file that waits for values (see Values) is a warning, not a failure: it does not change the exit code, it is saved as waiting with the last result, and sync runs `apply` again while files wait.
- An interrupt (Ctrl+C, or a stop request such as SIGTERM) stops `apply` before the install steps, between two steps, before the links, before the after-link steps, or before the generated files, and an unattended run that holds back checks for an interrupt before it links skills. The run is saved as stopped, never as a success. It saves the links it made once it got through the links, and otherwise leaves the saved link records alone, so the next run picks up from there. At a terminal the first interrupt also ends a question that waits for an answer, and a second interrupt ends `aqt-rig` at once.
- `apply` records the commit the checkout was on when it started, so a commit that arrives while it runs counts as not applied yet.
- Ends with a reminder when own skills are uncommitted: `2 own skills not committed; aqt-rig sync commits them`.

## `aqt-rig sync`

What the timer runs every hour.

0. Stop as `blocked`, touching nothing, when the checkout is not on `sync.branch`, has no upstream, has a detached HEAD, or has a merge, rebase, cherry-pick or revert in progress. A repo with no remote at all is not blocked for lack of an upstream: it is local only. Sync then commits own skills (step 1), skips steps 2 to 4, applies under the rule of step 5, says the repo is local only, and ends `ok`. A repo that has a remote while `sync.branch` has no upstream is still `blocked`, so adding a remote without `git push -u` stops sync until the upstream is set.
1. Commit changed files under `sync.commit`, one commit per skill. A skill is a folder directly under a `sync.commit` folder that holds a regular file `SKILL.md` in the working tree or in HEAD, so deleting a whole skill still syncs. Every other changed file under a `sync.commit` folder counts as outside skills: a file directly in it, or one in a folder without `SKILL.md`, such as a cache or a skill that is half created. A skill is skipped and listed as waiting when it is in the manifest, when anything of it is staged (committing would overwrite the staged version), when a `.git` is anywhere inside it, or when it changed within the quiet period. Git commits a folder with a `.git` of its own, such as a skill someone cloned, as a submodule entry without its files, so no other machine would get them; the skill waits until the `.git` is removed. Quiet time counts files and folders, so a fresh deletion waits too; a deleted skill folder is dated by the nearest folder above it. The commit is limited to the skill's folder, so other staged files stay out. It is unsigned, and the owner's hooks run. When the commit fails, the folder is unstaged again, so the next run does not take it for the owner's staging. An interrupt lets a commit that has started run to its end, since git stopped while it holds the index lock leaves the lock behind, and stops the run before the next skill. Before the branch has its first commit, step 1 commits nothing and names the skills it would have committed: the first commit is the owner's.
2. Fetch the upstream's remote, with prompts disabled and a timeout. Any failed fetch is recorded as `offline` with git's message, and the run exits 0, unless an interrupt stopped it.
3. Behind only: fast-forward. Ahead and behind: test the merge with `git merge-tree --write-tree`, which does not touch the working tree. On a clean test, build the merge commit from that result with `git commit-tree` and fast-forward to it. `sync` never opens a merge in the working tree, so a run cut off half-way cannot leave one behind. A conflict (`merge-tree` exit 1) is recorded as `conflict` with its files. Any refusal from git, for example a local file in the way of an incoming one or `merge-tree` refusing unrelated histories, is recorded as `blocked` with git's message; an ignored local file counts as in the way too (`--no-overwrite-ignore`), so git never overwrites it; a refusal while another git command holds the index is `error`, because the next run gets past it. The fast-forward never stashes (`--no-autostash`). Git does not refuse one case: a new file that is staged inside a folder the update turns into a file or a link is dropped from the index and the working tree. So before the fast-forward, sync itself stops as `blocked` on a staged file inside such a folder. Both leave the tree untouched and exit 3.
4. Push only when the difference between the remote branch and the local one touches nothing but own skills. Step 4 reads `rig.yaml` again after step 3, so an incoming change to `sync.commit` or `sync.manifest` already decides this push. A skill is copied when the manifest lists it in the working tree or in the commit the checkout is on after step 3. A folder is a skill when it holds `SKILL.md` in the working tree, in the remote branch or in the commit sync would push, so a commit that adds files to a folder without `SKILL.md` holds the push like any other file outside own skills. Trees are compared with renames split into a deletion and an addition, not commit logs, because a log lists no files for a merge commit. The push sends that exact commit to the upstream's branch on the upstream's remote, and no tags, whatever `push.followTags` says. Otherwise report how many commits wait for the owner's own push and which files outside own skills hold them. A push that fails is recorded as `push-failed`, never as `ok`, and the run goes on to step 5.
5. Run `apply`, with the profile chosen only now (see Profile assignment), since `machines.yaml` and the profiles may change with the update, when the commit the checkout is on differs from the one the last `apply` recorded, the last `apply` failed or stopped, the last unattended `apply` had to hold back, or files waited for values after the last `apply`, since a value added to `.env.local` or a `varlock` installed since then makes no commit, or the lock file is missing, stale or edited, since only `apply` builds it. An unattended `apply` renders no generated file and runs no install step while any file it reads (`rig.yaml`, `machines.yaml`, `rig.ts` or a file it imports, a template) has uncommitted changes, `secrets.sops.json` and `.env.schema` included. It still links skills, reports what it held back, and catches up on a later run. It first builds the lock file when it is not fresh, and holds back when it cannot (see Where the lock file lives).

The timer's sync, which passes the hidden flag `--scheduled`, runs `upgrade` afterwards when one is due: none ran on this machine, or the last one started at least `upgrade.every` ago, which is a day for `daily` and seven days for `weekly`. An upgrade run by hand counts. After a run in which a package manager failed, for example offline, the next one is due a day later. The upgrade runs whatever state the sync ended in, but not after a sync that found the lock held, one that could not read or save the state, or one that was interrupted. Any other sync, at a terminal or from an agent, never upgrades. The upgrade keeps its own lock, limits and saved result, and when another upgrade holds its lock, the sync leaves it out without a line. Its lines go to the sync's output and to `sync.log`. A failed upgrade shows there and in `status`, and does not change the sync's exit code.

Any failure nobody planned for, such as git being busy with another command, is saved as `error` with the message and the code `unexpected`. A config that does not load, `machines.yaml` included, so that `apply` could not run, is `error` with the code `config-invalid`, and a chosen profile the repo does not declare is `error` with `profile-unknown`. So is an interrupted run, whatever its step made of the failure, with the code `unfinished`: a run that was stopped is never `ok`, `offline`, `conflict`, `blocked` or `push-failed`. The saved state never stays at `ok` after a run that did not finish: a run saves `error` ("has not finished") as soon as it holds the lock, and replaces it with its result at the end. An `apply` that stops with an error also replaces the last apply result. Every change to the saved state holds `state.lock` in the state folder while it reads and writes, so a sync and an upgrade that save at the same time never undo each other.

Git never waits for anyone: no terminal prompt, an empty `GIT_ASKPASS` (which also skips `core.askPass` and `SSH_ASKPASS`), `GCM_INTERACTIVE=never`, and a timeout on every call. When the ssh command git would use is OpenSSH's `ssh`, whether default, `core.sshCommand`, `GIT_SSH_COMMAND` or `GIT_SSH`, sync keeps it and its arguments and adds `-o BatchMode=yes`; another program, such as plink, runs as configured and the timeout stops it. Credential helpers run as configured.

One run at a time, through an OS lock (`sync.lock` in the state folder) that is released when the process ends. A run that finds it held says so and exits 0.

`--dry-run` takes no lock and saves nothing. It fetches, unless the repo is local only, then prints what it would commit, update, push and apply. The merge test writes its objects to a temporary folder, not the checkout. Instead of git's refusal it predicts a block from incoming files that have local changes or are ignored local files, and it does not test the skills it would commit against the merge. It judges the push by the `rig.yaml` it started with. It also says whether an upgrade is due, and runs none. `--no-push` does everything except the push.

Each run that is not a dry run appends its lines to `sync.log` in the state folder, which moves to `sync.log.1` past one megabyte.

Exit codes: `ok` and `offline` 0, `conflict` and `blocked` 3, `push-failed`, `error` and a failed `apply` step 1.

The lock, `init`, links, install steps, `upgrade` and the timer are not part of the Python model.

## `aqt-rig status`

Reads local state, never fetches, exits 0 whenever it can read. When no profile can be chosen, such as an assigned one the repo does not declare, `machine` shows the profile `machine.yaml` remembers and `files` says why.

```
$ aqt-rig status
machine   pc (profile win, windows)
repo      ~/.dotfiles on main, 2 commits not pushed (all skills, the next sync pushes them)
sync      never ran here
waiting   12 files in skills copied from other repos, 4 files outside skills
          sync never commits these, commit them yourself
apply     ok, 2 days ago
files     all generated files match their templates
skills    40 linked into claude, 40 into agents
          not linked: atlas (command atlas not on PATH)
upgrade   never ran here
timer     off: aqt-rig timer on --repo C:\Users\me\.dotfiles
logs      ~/.local/state/aqt-rig/sync.log
```

`waiting` is worked out from the working tree at the time `status` runs, with the same rules as step 1 of `sync`. A changed file in a folder without `SKILL.md` counts as outside skills there too. `repo` compares with the remote as of the last fetch. A repo with no remote shows `local only, no remote` there, which is no problem: `sync` ends `ok` on it, and `--brief` stays quiet. Before the first commit, `waiting` adds a line that sync commits nothing until the owner makes it. `upgrade` is the last run that was not a dry run: when, how many tools changed, and which managers failed or were skipped. `timer` asks the scheduler: `on` when the sync job is loaded, `outdated` when it is loaded but its files on disk differ from what `aqt-rig timer on` would write now, `off` when the scheduler says it is not, `unknown` with the reason when the scheduler cannot be asked. "Not loaded" is the exit code each scheduler gives for that: 3 or 4 from `systemctl is-active`, and 1 from `schtasks /Query`, which also uses 1 for other failures. `launchctl print` documents no such code, so any exit code other than 0 counts as not loaded there. `outdated` compares the files, not what the scheduler loaded from them, and covers the binary path, the home folder, the repo and `sync.every`. When the path of the running binary is unknown, or `rig.yaml` cannot be read, nothing is compared and a loaded job is `on`. On Linux, `timer` also says whether lingering is on for the account `aqt-rig` runs as, which is whether `/var/lib/systemd/linger/<user>` exists. When it is off, the line adds `runs only while you are logged in; to run it at boot: sudo loginctl enable-linger <user>`. `off` and `outdated` name the command that fixes them, `aqt-rig timer on --repo <repo>` for the repo `status` shows, with `--home <home>` and quoting as in `new`'s commands, or say to type it by hand when a path holds a line break. On Linux, a home that is not the user's own gets `systemd runs no timer for a home that is not your own` instead, and no lingering advice.

`files` names the generated files that wait for values on a line of their own, `N wait for values`, apart from those that differ from their templates. Only the second gets the hint that `aqt-rig diff` shows how, since a file that waits has no rendering to compare.

A list of names in the text of `status` and `apply`, such as skills that are not linked, and the files that hold `sync`'s push show three names and then how many more, so one line never grows with the repo. `--json` lists every name.

A `report` line shows only when the last report failed: when, and why. An `extension` line shows when `machine.yaml` turns extensions off, and when an extension failed in its last run: its name, the command it followed, when, and why; with several, their names.

`--brief` prints one line, and only for five cases: sync stopped (`conflict` or `blocked`), an apply step failed or stopped, a push has failed for three intervals, sync has held the push for three intervals while commits are still unpushed, or no successful sync for three intervals. Intervals are `sync.every`, and they are measured in time, from the first failed push, from the first held push and from the last `ok` (or the first run, when none was ok), so a timer that stopped running counts too. A held push stops this machine from sharing its skills until the owner pushes, so the line says how many commits wait and since when. The held push counts from the first run of a series whose push was held. A run that ends `ok` or `push-failed` with nothing held ends the series. A run that ends in any other state with nothing held leaves the series as it is, even when it got past the push step. It is for a shell login message and for the line in the shared `AGENTS.md` that tells an agent to run it at session start.

Files that wait for values are not one of the cases, however long they wait. A machine that is not meant to decrypt `secrets.sops.json` waits for the shared values for good, so a login line would repeat on every login and teach the owner to ignore `--brief`. The cost is that a `varlock` that stopped working on a machine that only the timer applies shows in the full `status`, in `apply`'s output and in `sync.log`, not in `--brief`.

`--json`: `schema_version`, snake_case keys, absolute paths, full commit hashes, a closed `sync.state` (`ok`, `offline`, `conflict`, `blocked`, `push-failed`, `error`, `never`), a closed `timer.state` (`on`, `outdated`, `off`, `unknown`), `timer.linger` on Linux only, `last_ok_at`, `last_attempt_at`, `push_failing_since` and `held_since`, `repo.local_only` (true when the repo has no remote, so sync neither fetches nor pushes), `machine.id` (empty when `machine.yaml` sets none), a closed `machine.profile_source` (`assigned`, `remembered`, `legacy`, `default`, or empty when no profile was chosen), `machine.aqt_rig_version` (what `--version` prints), apply and upgrade results, `apply.in_the_way` (the absolute paths of links, skill links and generated files the last apply left in the way, which only a person at a terminal replaces), `report` (`at`, the time of the last report attempt or null, and `error`, empty when it arrived), `extensions` (`commit`, the commit whose extensions are installed or empty, `failed`, each extension that failed in its last run with `name`, `event`, `error` and `at`, and `off`, true when `machine.yaml` turns extensions off), skill counts per agent, a structured `reason` (`code`, `message`, `files`), and a `hint` meant for people only. No shell commands inside JSON. The Go types in `internal/status` are the schema, and a test fails when a key changes.

## Report

A machine whose `machine.yaml` has `report.url` sends its status there after every `init`, `sync`, `apply` and `upgrade`, so a hub sees every machine's real state, whatever state its config is in.

```yaml
# ~/.config/aqt-rig/machine.yaml
repo: /home/me/.dotfiles
profile: lin
id: m-7f3a
report:
  url: https://hub.tailnet.example/api/report
```

- A report describes the checkout `machine.yaml` remembers, else `~/.dotfiles`. A command that works on another repo, however `--repo`, `$AQT_RIG_REPO` or the current folder named it, sends none, since its result says nothing about this machine's own config. A remembered checkout that lost its `rig.yaml` still reports, with that error. `init` describes the checkout it set up, with the profile `status` would choose there: after `init --profile X` on a machine whose id `machines.yaml` assigns another profile, that is the assigned one, which the next sync applies.
- The URL is `https`, or `http` to `localhost` or a loopback address, since the report carries a token and the machine's state. Anything else is a problem in `machine.yaml`, which stops every command that reads the file (see Profile assignment). No report goes out until it is fixed, since the URL is in that file.
- The body is what `status --json` prints, exactly those bytes, newline included, collected the way `aqt-rig status` collects it: a config that does not load is an error in the part it concerns, and the profile is the one the run used, or the one `machine.yaml` remembers when none could be chosen.
- When the status cannot be collected, for example because the saved state cannot be read, the body says who sends it and why instead, so the hub still learns that the machine is broken: `{"schema_version": 1, "machine": {"id": "m-7f3a", "aqt_rig_version": "0.3.0"}, "error": "<why>"}`, indented as `status --json` is. It has no other key, and `error` tells it apart from a status. It arrives like any other report.
- `POST`, with `Content-Type: application/json`, `Authorization: Bearer <token>` when `report.token` exists, `X-Aqt-Rig-Event: init`, `sync`, `apply` or `upgrade`, `X-Aqt-Rig-Source: scheduled` for the timer's sync (`--scheduled`) and `manual` otherwise, and `User-Agent: aqt-rig/<version>`.
- It is sent last, after the run saved its result and released its run lock, and after the extensions ran (see Extensions), so it carries their failures. A sync that also upgraded sends one report, for `sync`, after the upgrade. A dry run sends none, and neither does a run that stopped because another run held its lock.
- 10 seconds, no retries and no redirects: the next run reports again. Any answer other than 2xx fails. Collecting the status gets a minute before that: a program it runs that takes longer, such as a scheduler that does not answer, is ended, and the part it concerns says so.
- The time and the error, or none, are saved in the state under `report` and never change the command's exit code. A failure prints one line, `report   failed: <reason>`, which sync also writes to `sync.log`.

## Extensions

A repo adds behaviour on machines with extensions: programs that run after every `sync`, `apply` and `upgrade` and observe how it ended. An extension cannot change a run: its exit code changes nothing, and it gets no way to stop or alter what aqt-rig does.

```
extensions/<name>/index.ts   an extension; <name> is [a-z0-9][a-z0-9-]*
extensions/<other>/          any other folder, such as extensions/lib/, holds helpers extensions import
```

```ts
// extensions/changelog/index.ts
import { readEvent } from "../../.rig/aqt-rig.ts";

const { event, status } = await readEvent();
if (event === "upgrade") {
  for (const m of status.upgrade.managers ?? []) for (const c of m.changed ?? []) console.log(`${m.manager} ${c.tool} ${c.from} -> ${c.to}`);
}
```

`.rig/aqt-rig.ts` gives `type Event = "sync" | "apply" | "upgrade"`, the `Status` type of what `status --json` prints, and `readEvent()`, which reads the status from standard input and the event from `AQT_RIG_EVENT`. `Status` is generated from the Go types in `internal/status`: their fields and json names, a closed string type as the union of its constants, a pointer, slice or map as `| null`, since Go writes an empty one as `null`, and an `omitempty` field as optional. A test fails when the committed type and the generated one differ. The `tsconfig.json` that `new` writes includes `extensions/**/*.ts`, so `tsc --noEmit` checks extensions too.

- Checkout: extensions belong to the checkout a report describes (see Report): the one `machine.yaml` remembers. A command that works on another repo neither installs nor runs any, since a machine has one install. A remembered checkout that lost its `rig.yaml` installs nothing and runs what is installed. So does a checkout folder without its own `.git`, even inside another checkout, or whose branch has no commit yet. The commit is read as `tools` reads it (see `aqt-rig tools`), and a commit git cannot read, such as one whose object is missing, is an extension failure that leaves the previous install whole and running.
- Install: after every run that is not a dry run, when the commit the checkout is on differs from the installed one, aqt-rig installs that commit's `extensions/` tree, read from git objects and never from the working tree, into a new folder `~/.local/state/aqt-rig/extensions/<commit>-<n>/`, with a fresh `.rig/aqt-rig.ts` beside it. The install keeps the repo's layout, `extensions/<name>/index.ts` and `.rig/aqt-rig.ts`, so relative imports resolve as in an editor. It records the commit in the state. It writes a temporary folder and renames it into place, then records it, then removes older installs, so a run that is cut off leaves the previous install whole. A commit without `extensions/` removes the install. An install holding another aqt-rig's helper is installed again. An entry that is not a file, such as a link or a submodule, fails the install, and the previous install runs.
- Node: extensions run with the first `node` on the extended tool path, the one install steps get, when it runs `.ts` files, and otherwise with aqt-rig's own Node, which `init` and `tools` download (see `aqt-rig init` and Values). Before the first extension of a run, it runs `node --version` once, in `<state folder>/extensions`, which holds the installs, with the environment extensions get and mise's auto-install off (`MISE_AUTO_INSTALL` and `MISE_NOT_FOUND_AUTO_INSTALL` set to `false`), so a version manager's shim answers as it does for the installs and installs nothing. `init` asks the same way before there is an install, so a node that a version manager pins only in the checkout does not count. A version file inside one extension's folder is not consulted by that check. Node runs a `.ts` file without a flag from 22.18.0 on Node 22 and from 23.6.0 on Node 23, so when `node` is missing, its `--version` fails, or it is older than those, the extensions run with aqt-rig's own Node when it answers `--version` the same way. Without that either, every extension fails with one reason that names the minimum and what was found, and, where aqt-rig has a Node to download for this OS and architecture, how to get aqt-rig's own: `extensions need node 22.18 or later (23.6 or later on node 23) on the tool path; found none; aqt-rig tools downloads one for this checkout`, or `...; found v20.11.0 at /usr/local/bin/node; aqt-rig tools downloads one for this checkout`. aqt-rig's own Node is not put on the extensions' `PATH`.
- Run: before the report, aqt-rig runs each installed extension in name order. A sync the timer started that also upgraded runs them twice, for `sync` and then for `upgrade`, so an extension that waits for `upgrade` sees every upgrade. It runs `node --disable-warning=ExperimentalWarning index.ts` in the extension's installed folder, with the status JSON on standard input, collected as `status` collects it after the run, with the minute a report's collecting gets; the environment of `aqt-rig` with `AQT_RIG_EVENT` set to the event, `DOTFILES` to the repo, `HOME` to the home folder and `PATH` to the extended tool path; its output on aqt-rig's; and a 2 minute limit that ends its whole process tree.
- Extensions run in every state: after a blocked sync, a config that does not load, and uncommitted config edits, since the installed copy does not depend on the working tree. A dry run and a run that found another run's lock held run none.
- At a terminal an interrupt (Ctrl+C, or a stop request such as SIGTERM) stops the extensions, so Ctrl+C never waits out their limit. It ends the whole tree of the extension that runs, and no extension starts after it, for any event of the run. An interrupt that came before the extensions also installs nothing, and none of those already installed starts. The extension it stopped fails with `stopped by an interrupt`, and each one that did not start with `interrupted before it started`. The report still goes out and carries them. Without a terminal an interrupt does not reach the extensions: those of an interrupted run install and run as after any other run, each within its limit, and see how it ended.
- One run at a time installs and runs extensions, under `~/.local/state/aqt-rig/extensions.lock`, so no run removes an install that another run's extension is running from. A run holds it until its report is sent, so the report carries its own extensions' failures. A run that finds it held skips the extensions, says so in one line, and still reports. It is a lock of its own because extensions run after the run lock is released, so an extension may start an `aqt-rig` command; that command runs no extensions and never takes this lock.
- `extensions: off` in `machine.yaml` turns them off on this machine: nothing installs or runs, and `status` says so. `on` is the default when the key is not written; an empty value is a problem, and so is any key written twice, any anchor, alias or merge key, or a second YAML document in `machine.yaml`, so each setting is read as it is written. Any problem in `machine.yaml` stops the command before an extension runs (see Profile assignment), so a typo never turns them back on.
- An `aqt-rig` started with `AQT_RIG_EVENT` set, as from an extension, installs and runs no extensions; its report still goes out.
- A failed extension prints one line, `extension <name> failed after <event>: <reason>`, and is saved in the state with the event, the reason and the time. Each run saves the failures of that run in place of the last, so an extension that runs without failing clears its failure. When Node ends on its own, the reason is the exit code and the last line Node printed that is not indented, a lone `}` or its version. Node prints an error's stack, its properties, such as `code`, and its cause indented below its message and closes the properties with `}`, so for an error, uncaught or logged, that is its message, and otherwise what the extension printed last.

## `aqt-rig validate`

Reads the whole config and reports every problem it finds, so an owner or an agent can run it after editing the config. It runs no install check, no git and no scheduler; the only programs it starts are `varlock` and, for a lock file that is not fresh, the child that runs rig.ts.

- It reads `rig.yaml`, the lock file or, when that is not fresh, what rig.ts builds, every profile, and once each every module a profile uses. A repo that declares no profile has that problem, on `rig.ts`. A folder without `rig.yaml` is no repo, and `validate` fails as every command does (see Which repo a command works on).
- Each problem is one line, `file:line: message`, with the file as a slash path relative to the repo. A problem about a whole file, such as one that does not parse, has no line, and the error of a rig.ts that does not build keeps its own lines. Lines are sorted by file and line.
- It reports unknown keys; a key in `rig.yaml` that belongs in rig.ts; values of the wrong type; a missing profile `os` or step `name` or `run`; a profile `os` that is not an OS; an `include` that names no module; a `default` that names a missing profile or a profile for another OS; a link source or a template that does not exist; a template that does not parse; a template variable that nothing defines; the problems of the `skills` block (see Skills); a leftover `common/agents/skill-profiles.json`; a `machines.yaml` that does not parse, an id in it that is not valid or written twice, an entry that names no profile, or an entry that names a profile the repo does not declare, such as `machines.yaml:3: m-91bc: no profile is called devbx; did you mean devbox?`, checked against the profiles of the lock file.
- Nothing defines a variable under the rule of `aqt-rig secret check`: for a profile that includes the template, the template needs the name in that profile's OS branch without a default, and the name is not a built-in, not in that profile's `vars` and not declared in `.env.schema`. The problem is on the template's first line that uses the name and lists the profiles that lack it.
- An unknown key or name close to a known one adds `did you mean <name>?`. Close is an edit distance, counting an insertion, a deletion, a substitution or a swap of two neighbours as one, of at most a quarter of the name's length and at least 1.
- With a `.env.schema` and `varlock` on the tool path, it runs `varlock load` once in the repo, as `apply` does but without a profile's `vars`, and reports a schema Varlock cannot load, on the file a message under `errors.root` names (see Values) or else on `.env.schema`, and each value that breaks its type, on the line of `.env.local` that sets it, else the line of `.env.schema` that declares it. The message is Varlock's for a public value and only that it is invalid for a sensitive one. A required value that is unset is no problem, as in `secret check`. The names Varlock returns are the declared ones. Without `varlock`, or with a mise shim for `varlock` that has no version for the repo's folder, it says on standard error that the values and the template variables went unchecked, and checks the rest. The message adds `aqt-rig tools downloads one for this checkout` when `tools` would download it: the repo has `.env.schema` and aqt-rig has a Varlock download for this OS and architecture. For the shim it also says that pinning a version with mise works. Neither is a problem, so a repo fresh from `new` validates on such a machine. `apply` still warns about the shim. Without `.env.schema`, no name is declared and Varlock does not run.
- Exit codes: 0 without a problem, 1 with one or more, 2 for wrong usage.
- `--json` prints a JSON list of problems, each with `file`, `line` (0 for a whole file) and `message`, and `[]` when there is none.

## `aqt-rig diff`

Shows how generated files differ from their templates. A file that waits for values names them and shows no diff, since there is no rendering; it counts as a difference for `--exit-code`, since its target does not hold the template's rendering. A file with something in the way at its target reports that instead, whether or not it waits for values. A file that holds a sensitive value shows no diff at all. So does a file whose stored base came from a template that used a sensitive value, since the live file may still hold a value that no template uses any more. That mark is cleared only when the live file becomes the new rendering, because it was written or already matched. A merge keeps the app's values, which may still hold the old secret, so the mark stays. Exits 0, or 3 with `--exit-code` when something differs.

## `aqt-rig upgrade`

Upgrades the managers `upgrade.managers` names, in that order. Nothing else: no casks, no winget, no apt.

| Manager | Installed versions | Outdated (`--dry-run`) | Upgrade |
|---|---|---|---|
| `mise` | `mise ls --current --json` | `mise outdated --json` | `mise upgrade --yes` |
| `brew-formulae` | `brew info --json=v2 --installed` | `brew outdated --formula --json=v2` | `brew upgrade --formula` |

- What changed is read from the installed versions before and after, never from the upgrade's own output. Each changed tool is one line with the old and the new version. For mise that is the installed, active version of each tool. For Homebrew it is the linked version of each formula.
- mise runs in the home folder `--home` names, so a project's `mise.toml` in the current folder plays no part.
- Without a terminal, as from the timer's sync, each package manager call is stopped after an hour, with every process it started, and that manager fails. At a terminal it runs until it ends. On Windows, a console without a window, which is what the scheduled task gets, is not a terminal.
- A tool is held back by pinning it where it is declared: a full version in the mise file, or `brew pin`. `mise upgrade` without `--bump` keeps each tool within the version its file asks for, and `brew upgrade` skips pinned formulae. `aqt-rig` has no hold list of its own. A dry run lists pinned formulae as pinned.
- A manager that is not on the extended tool path is skipped with a line saying so.
- A failed upgrade still records the tools that changed before it failed, and the run exits 1.
- `--dry-run` lists what is outdated, changes nothing and saves nothing.
- One run at a time, through `upgrade.lock` in the state folder.
- The result is saved in the state: the time, and per manager `ran`, `skipped` or `failed`, a message, and the changed tools.

## `aqt-rig timer on|off`

One job: `sync` every `sync.every`. It runs the absolute path of the binary that ran `timer on`, with `--home` and `--repo`, so it does not depend on `PATH`. The job is called `aqt-rig-sync`. For a home that is not the user's own, it is `aqt-rig-sync-<id>`, so it never replaces the user's job. The first `timer on` for that home picks 16 random hex digits as the id and stores them in `timer/job-id` in the home's state folder, creating the folder and the home when they are missing. It holds `timer/job-id.lock` while it reads the file and, when there is none, writes it through a temporary file, so two first `timer on` runs at once agree on one id on a file system that honours the lock and renames within a folder; a network share that ignores locks, such as Samba with `locking = no`, can let both write one. `status`, `timer on`, `timer off` and `init` read it from there, so every spelling of the folder, through a link or in another case, finds the same job, and distinct folders are unlikely to share one. Without the file the home has no job: `status` says `off` and `timer off` changes nothing. A copy of a home that keeps its state folder keeps the id too, and so shares the job. Run `aqt-rig timer off --home <home>` before deleting a home, since without its state nothing finds the job again. A job left behind is removed by hand: on Windows the task `aqt-rig-sync-<id>`, which `schtasks /Query` lists, with `schtasks /Delete /TN aqt-rig-sync-<id> /F`; on macOS the agent with that label, which `launchctl list` lists, with `launchctl bootout gui/<uid>/aqt-rig-sync-<id>`, or by logging out. Linux has no such job: there `status` and `timer off` for another home neither read the id nor ask systemd. `AQT_RIG_TIMER_NAME` replaces the `aqt-rig` part, for example for a test that must not touch the real job. On Linux, systemd loads user units only from the user's own home, so `timer on`, and `init` without `--no-timer`, refuse another home as wrong usage and say to pass `--no-timer` to `init`. Upgrades have no job of their own: the timer's sync runs `upgrade` when one is due.

- Linux: a oneshot systemd user service, started by a user timer in `~/.config/systemd/user`. The timer fires one minute after it starts and then `sync.every` after each run. The timer starts at login, or at boot with lingering, so a machine that was off catches up. Without `loginctl enable-linger`, the job runs only while the user is logged in. `aqt-rig` does not turn lingering on. Without admin rights, polkit allows `loginctl enable-linger` only from a local, active session, so `aqt-rig` would fail on exactly the headless machines that need it. When lingering is off, `init` and `timer on` print a warning with the `sudo loginctl enable-linger <user>` command, and `status` shows the same advice.
- macOS: a launchd agent in `~/Library/LaunchAgents`, loaded into the user's GUI domain with `launchctl bootstrap`. The agent has `StartInterval` and `RunAtLoad`. A loaded agent is booted out before it is loaded again, since `bootstrap` refuses one that is loaded. For a home that is not the user's own, the agent is in that home's `Library/LaunchAgents`, which launchd does not read at login, so the job lasts only until the user logs out, and `timer on` says so.
- Windows: a Task Scheduler task, registered with `schtasks /Create /XML` from a UTF-16 definition kept in the state folder. The task runs as the user with an interactive logon, so git reaches the remote with the same ssh-agent and credential manager as in a terminal. It starts `aqt-rig` through `conhost.exe --headless`, which gives it a console without a window. A console program that a task starts directly opens a window on every run. `StartWhenAvailable` runs a start the machine missed while it was off, and the battery settings are off so a laptop runs the job too. A task with an interactive logon runs only while the user is logged in.

The job keeps running the binary it was scheduled with. A new version installed in another folder, which is what mise does, runs only after `aqt-rig timer on`, so a mise install of `aqt-rig` must be pinned to a full version, or `aqt-rig upgrade` would move it away from the job. Nothing schedules the job again on its own. After a new binary path, a moved repo or a changed `sync.every`, `status` says `outdated` until `timer on` runs.

`timer on` always writes the definition and registers it, replacing a job that is loaded, so it leaves one job however often it runs. It never skips a job whose files look current, because files can match while the scheduler runs something else: an earlier `timer on` may have failed after writing one file of two, or after `systemctl daemon-reload` loaded a definition that `systemctl enable` then refused. Each `timer on` restarts the systemd timer, and on macOS loads the agent again, which runs a sync at once. `timer off` unloads the job, removes its files, and is fine when neither exists. It needs no config repo, so it also removes a job whose checkout was moved or deleted. Everything that talks to a scheduler or a package manager goes through one command runner, which the tests replace.

## Values

Templates get every value from Varlock, except the built-ins `os` and `user`.

```
.env.schema          every value: name, type, description, decorators, and maybe a default; committed
.env.local           this machine's values, in .env syntax; gitignored, and Varlock layers it over the schema
secrets.sops.json    the values every machine shares, encrypted (see aqt-rig secret)
```

For SOPS, `.env.schema` starts with `# @setValuesBulk(exec("sops -d --output-type json secrets.sops.json || echo {}"), format=json)` and a `# ---` line. Varlock fails the whole schema when a loader fails and then returns no value at all, not even those from `.env.local`, so the `|| echo {}` lets a machine that cannot decrypt, or a repo without `secrets.sops.json` yet, still render what does not need the shared values.

- `apply`, `diff` and `status` run `varlock load --format json-full --skip-cache` once, in the repo, and read only its JSON. `--agent` is not used, since it redacts the values themselves. Varlock's `@internal` values, including provider credentials, do not reach templates. `status --brief` never runs it.
- Varlock's standard error is never shown. It holds Varlock's report, which shows the first characters of a sensitive value that breaks its type, the whole of a public one, the source line of a parse error, and what a failing loader printed to its own standard error; the messages under `errors.root` in the JSON quote a loader's parse error too. When Varlock prints no JSON, `status` shows only which files wait for values. `apply`, `diff` and `secret` say that it could not load the schema, and say why only when Varlock never ran: the error that kept the program from starting, or, when the first line of standard error is exactly `mise ERROR No version is set for shim: varlock`, which a mise shim prints when no version is set for the folder, a fixed message of its own that says so, that `aqt-rig tools` downloads one for this checkout, where it would, and that a mise file the profile links can pin a version; no line of standard error is printed. Otherwise they give Varlock's exit status and say to run `varlock load` in the repo to see why. When Varlock prints JSON with messages under `errors.root`, `apply`, `diff` and `validate` show none of them: a message that starts with exactly `.env.schema:` or `.env.local:`, such as `.env.local: Parse error: ...` for a `.env.local` that does not parse, names only that file, as in `varlock could not read .env.local; run varlock load in the repo to see why`, and any other says that Varlock could not load the schema, with the same advice. `secret check` loads `.env.schema` alone and has its own message for this (see `aqt-rig secret`). Without `.env.schema` Varlock does not run, templates get the built-ins and the profile's `vars`, and `apply` asks for nothing, since an answer in `.env.local` would reach no template.
- A value is sensitive unless `.env.schema` marks it `@sensitive=false`, which is Varlock's default. A sensitive value never appears in output, a template that uses one shows no diff, and its stored base is marked.
- The profile's `vars` go to Varlock in its environment, which wins over `.env.local` and the schema, so a profile decides how its machines work. A var the schema does not declare still reaches templates and counts as public, since `rig.ts` is committed in plain text. Variables of `aqt-rig`'s own environment named like a value a template uses are left out, so a terminal and the timer render the same.
- A template that uses a value waits as `needs values`, even where it gives a default, when Varlock is not on the tool path or cannot load the schema, when the value breaks its type or is required and unset, or when `secrets.sops.json` holds the name and Varlock has no value for it, because this machine cannot decrypt the file or `sops` is missing. A declared value that is optional and unset takes the template's default. A value is missing when Varlock's error for it is `Value is required but is currently empty`, the message of the one error Varlock raises for a required value without one. Any other error Varlock reports for a value makes it invalid, whether `.env.local`, the shared values or the schema's default set it, and the JSON then holds no value for it either. `apply` says why in a `values` line: that a missing value is required and has none; for an invalid one, Varlock's message for a public value, and only that it is invalid for a sensitive one, since a message may quote the value. Varlock's messages for its built-in types quote no value, but a plugin's type may. For a name in `secrets.sops.json` without a value here it says how to get it: `aqt-rig secret allow`, on a machine that can decrypt, with the key `aqt-rig secret key` prints here.
- At a terminal, and not in a dry run or an unattended one, `apply` asks for each value that is missing, or that a template needs and has none, unless `secrets.sops.json` holds the name, the profile's `vars` set it, or `.env.local` already has a line for it, even one that sets it to nothing. It never asks for an invalid value. For both, the hint says to fix the line in `.env.local`, so no name gets a second line there. It first prints the value's description, the `Description:` line of `varlock explain NAME` and nothing else of it. Input of a sensitive value is not echoed. The answers are appended to `.env.local` (mode 600) as `NAME='value'` with `'` written as `\'`: in single quotes Varlock reads everything else as written, so a `$` or a Windows path such as `C:\Users\new` stays as typed. A value that ends in `\` or holds `\'` cannot be written that way and is refused. Varlock then runs once more. A question that is cancelled saves nothing and stops `apply`.
- `varlock` and `sops` come from `PATH` first and then from the installers' bin folders, so the version a terminal runs wins over a mise shim, which fails in a folder that pins no version. aqt-rig takes the first that answers `--version` in the repo's folder, passing over a broken program and a mise shim with no version there. When none does, aqt-rig uses its own copy. Without that, the message says `aqt-rig tools downloads one for this checkout`, with no flags, since a command copied from a run with `--repo` or `--home` would download for another checkout or into the real home's state folder. It says so only where `tools` would offer that tool: Varlock for a repo with `.env.schema`, sops for one that uses SOPS, and each only on an OS and architecture with a download. Where the repo needs the tool and aqt-rig has no download of it for this OS and architecture, such as Varlock on Windows on arm64, a tool that is not on the tool path at all gets `aqt-rig has no download of varlock for this machine, so install one on the tool path, for example with mise` instead. For a repo with the 1Password preset, which passes over a mise shim and any other version, it says to put Varlock 1.25.0 itself on the tool path. A `sops` that is a mise shim with no version for the folder, which prints `mise ERROR No version is set for shim: sops`, gets the same fixed message as Varlock's shim. Its own copy is `<state folder>/tools/<name>/<version>/<name>`, which `init`, `tools` and `secret connect` download at the version aqt-rig pins: Varlock 1.25.0 and sops 3.13.3. `init` and `tools` download Node 26.14.0 the same way for extensions, into `<state folder>/tools/node/26.14.0/`, where the program is `node-v26.14.0-<platform>/bin/node`, or `node-v26.14.0-<platform>/node.exe` on Windows, as Node's archive holds it. Nothing is installed anywhere else. The download comes from the tool's GitHub release, or nodejs.org/dist for Node, over HTTPS, and its SHA-256 must match the one aqt-rig pins for this OS and architecture before the archive is unpacked, with what else it holds, such as Varlock's native helper for `keychain()` or Node's `lib/`, and moved into place. Only files and folders inside the archive's own folder are unpacked, and a link in the archive, such as Node's `bin/npm`, is passed over, so none is made. After the download, aqt-rig runs the program's `--version`. A program that does not answer is removed and is one warning line that names the error, so it never counts as aqt-rig's own copy. Varlock has no release for Windows on arm64, and Node has no musl build for arm64. Node's Linux builds load `libstdc++` and `libatomic` from the system, and Alpine does not install them by default, so the warning for a Node that does not start on Linux names them, with `apk add libstdc++ libatomic` on Alpine. On Linux, aqt-rig takes the musl builds when `/bin/sh`, or `/bin/ls` where the shell is static, runs on the musl loader, as on Alpine, and the glibc builds otherwise, also on a glibc system with musl installed beside it. A redirect away from HTTPS stops the download, and the download must have the pinned size. A repo with the 1Password preset always uses the pinned Varlock: a `varlock` on `PATH` that does not report that version, or is a mise shim, is passed over for aqt-rig's own copy, which must report it too. Variables named `_VARLOCK_*` or `__VARLOCK_*` from aqt-rig's own environment, which `varlock run` sets, are left out, so Varlock loads the repo's schema even when aqt-rig runs under `varlock run`. On a new machine they are often missing when `apply` starts. Since Varlock runs after the after-link steps, an install step or an after-link step that installs them, such as `mise install` with a mise file the same run links, lets the first run render; otherwise files wait and the next `apply` or sync renders them.

## `aqt-rig secret`

`secret connect` connects a checkout created with the 1Password preset. Create a 1Password service account with read access to the intended vault and supply its token at the hidden terminal prompt or over `--stdin`. Without the pinned Varlock, it first offers at a terminal to download it, as `init --install-tools ask` does, and fails when it is still missing. It checks the preset's field with Varlock in a temporary schema before saving the token; replacing it with a failing token leaves the saved credential alone. This is a read check, not a way to create or update items in 1Password.

The token belongs to this user and checkout, not the repo, and is written outside the repo in the state folder's `connections/` directory. On Windows it is protected by user-scoped DPAPI. On Unix it is a local file with mode 600 under a private folder, not additional encryption. A process running as the same user can use the credential. An `OP_SERVICE_ACCOUNT_TOKEN` supplied by the process environment takes precedence over that file. No saved token goes in a command line or a report. A successful connection only verifies the current invocation. The first successful scheduled check of a saved token is recorded and logged in `sync.log`; later scheduled runs skip that probe until the saved token or probe reference changes. Tokens supplied by the job's environment are checked on each scheduled run. This does not imply a scheduler will run while the machine is logged out.

With SOPS, shared secrets live in the repo, encrypted for the age keys of the machines that may read them. Three files at the repo root hold them:

```
.env.schema          every value's name, type and description in @env-spec, shared or not (see Values); plain text
secrets.sops.json    the values: a flat JSON object of strings, encrypted by SOPS; the names stay readable
.sops.yaml           the age public keys of the machines allowed to decrypt secrets.sops.json
```

The header of `.env.schema` (see Values) makes Varlock read the same values in apps, in `apply` and in the commands below.

- `key` prints this machine's age public key, and creates `~/.config/aqt-rig/age.key` first when there is none. The key is a post-quantum (ML-KEM hybrid) age key. On Linux and macOS the file has mode 600; on Windows it takes the access of its folder.
- `allow [<public-key>]` adds a key, by default this machine's, to the `.sops.yaml` rule SOPS uses for `secrets.sops.json`: the first rule without a `path_regex` or with one that matches. It creates the file or the rule when missing, and refuses a rule with `key_groups`, a rule on its way that is an alias, is empty or uses a `<<` merge key, since its keys are written elsewhere, and a file that can be read other than with age keys. It then runs `sops updatekeys`, also when the rule listed the key already, and fails without changing anything unless the file now lists the key and still lists every key it listed before; a rule that leaves one out must be fixed first. Only a machine that can already decrypt can do that, except while no file exists yet.
- `set <name>` reads a value at a terminal without echo, or with `--stdin` from standard input, and stores it with `sops set --value-stdin`, so the value never appears in a command line. Without a terminal it recognises, such as in mintty, and without `--stdin` it fails rather than read a value that shows as it is typed. The name must be declared in `.env.schema`. The first `set` needs the repo's own `.sops.yaml`, which `allow` writes. SOPS gets it with `--config` whenever it encrypts, and `SOPS_*` variables from the shell are left out, so neither a rule outside the repo nor `SOPS_AGE_RECIPIENTS` chooses the keys. Names the tools read for themselves (`PATH`, `PATHEXT`, `DO_NOT_TRACK`, `OP_SERVICE_ACCOUNT_TOKEN`, `SOPS_*`, `VARLOCK_*`) are refused. Before writing the value, `set` fails when the file encrypts only some values (an `encrypted_regex`, `unencrypted_regex`, `encrypted_suffix`, either comment regex, or `mac_only_encrypted` setting) or the name ends in the file's unencrypted suffix, `_unencrypted` by default. After writing, it fails when the file holds the value as given, when the decrypted value is not the one given, when Varlock cannot read the values, or when the new value breaks its type; it names the rule, never the value. Other values that break their types do not stop `set`; `check` reports them.
- `set` and `allow` work on copies of the three files in a folder inside the repo, and move the changed files into place only when everything passed, so a failure leaves the repo as it was. `allow` moves `.sops.yaml` before `secrets.sops.json`; when only the first move succeeds it says so, and running it again finishes the change. When a file changed in the repo while they ran, for example by a sync, they change nothing and say so. One of them runs at a time on a machine, and it removes the folder a killed run left behind.
- `check` needs no key. It loads the schema with Varlock and fails when Varlock cannot load `.env.schema` on its own, saying only that and to run `varlock load --path .env.schema` in the repo, when Varlock reports an error for a declared name other than a missing value, such as an unknown type or a default that breaks its type, also for a name `secrets.sops.json` holds and this machine cannot decrypt, when the profiles do not load, when a name in `secrets.sops.json` is not declared in `.env.schema`, or when a template of any profile uses a name that nothing defines: a built-in, a profile's `vars`, or a name in `.env.schema`. When this machine can decrypt the file, it also fails on a value that is not a string, on a stored value that breaks its type, and on anything that keeps Varlock from reading the values. A required name that has no value is not a failure, since `.env.schema` declares each machine's own values too. Only a machine without a key for the file leaves the values unchecked; a file that fails SOPS's integrity check fails `check`. It is meant for the config repo's CI.
- None of them commits. The changed files are outside own skills, so sync holds its push until the owner pushes.
- For `set` and `check`, Varlock runs with its telemetry off, on `.env.schema` alone (`--path .env.schema`, `--skip-cache`, `--include-internal`), so a schema that imports other files is not supported. To check values, `aqt-rig` decrypts them with SOPS and hands them to Varlock in its environment, which wins over what the schema loads, with every other declared name taken out of it, so Varlock checks exactly the values `secrets.sops.json` holds. A schema Varlock cannot load with those values fails `set` and `check`. Its own output is never shown, since it prints the first characters of a value that breaks its type and quotes a failing loader's output; `aqt-rig` reads `varlock load --format json-full --agent` and prints each item's error, or that the schema did not load, instead, or why Varlock never ran when it printed no JSON (see Values). For an error that no stored value caused, such as an unknown type, `check` shows Varlock's message only when Varlock reports the name as not sensitive, and otherwise only that it breaks its rule, as `apply` does. `set` and `check` need `varlock` and `sops` on the tool path.

SOPS stores one checksum over the whole file, so two machines that set secrets between syncs change the same line and sync stops as `conflict`. Keep one side, then run `secret set` again for the other side's value.

## Releases

GoReleaser, pinned in `mise.toml`, builds archives for Linux, macOS and Windows on amd64 and arm64, with checksums and the version stamped in. A pushed `v*` tag runs `.github/workflows/release.yml`, which publishes a GitHub release. The `release-config` job in `check.yml` runs `goreleaser check` and a snapshot build on every pull request.

## Exit codes

| Code | Meaning |
|---|---|
| 0 | Done. Also `offline`, and `status` whenever it can read |
| 1 | A step or command failed |
| 2 | Wrong usage |
| 3 | `sync` stopped safely and needs the owner. Also `diff --exit-code` with differences |
