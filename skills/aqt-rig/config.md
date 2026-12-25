# rig.ts, profiles and modules

## The shape of the config

`rig.ts` declares profiles. `aqt-rig profiles` lists them and the default for each OS. A profile calls its modules on one machine in order, as in `profile("linux", base, codingAgents)`. A module is an ordinary function that takes the machine `m`. Pass `(m) => base(m, options)` to supply options. A `Module` accepts any OS and a `Module<"linux">` can use `m.wsl`.

- `m.link(target, source)` links a file or folder of the repo into the home folder.
- `m.json(target, data)` and `m.toml(target, data)` set single keys in a file an app also writes. `m.ini`, `m.gitconfig` and `m.text` write a whole file. See `files.md`.
- `m.step(name, { env, check, run, undo })` runs `run` when `check` fails. See `files.md`.
- `m.tool(name, { install: { mise, brew, winget } })` installs a command-line tool with the first of these package managers a machine has. See `files.md`.
- `m.skills(dir, from, { only, exclude, requires })` links the skills in `from`, a folder of the repo, into an agent's folder, usually through `agents()` (see `agents.md`).
- `m.clean(...folders)` removes dead links into the repo from those folders.
- `m.when(env.NAME.is(value), () => { ... })` makes calls only when a value holds.
- `m.match(m.arch, { amd64: x64Tools, arm64: armTools })` calls a module per case under `m.when`. TypeScript checks every option of a public string enum. An optional value left unset selects no case; `.or(fallback)` selects the fallback's. Keep step names and link targets unique across cases.

Import the core helpers and types from `"aqt-rig"`. Import modules from the files in the repo, including copies in `lib/`. Calls run in the order the code makes them. Targets start with `~/`. Link sources and the paths of `script()` and `unchanged()` are slash paths from the repository root. A file's content reads every name `.env.schema` declares as `env.NAME`, inside `` fmt`...` `` for text, and facts of the machine such as `m.user` and `m.home`. See `values.md` for where a value may go.

For public data use a default import by relative path, including the extension. TypeScript 7.1.2 infers exact readonly values for TOML, YAML and YML with `"contentMappers": [{ "package": "./.rig/mapper" }]` at the root of a plain JSON `tsconfig.json`. JSON uses `compilerOptions.resolveJsonModule`. Run `aqt-rig --repo . validate` once for a checkout the owner trusts. Keep `.rig/` ignored. Commit the imported files along with the module. Keep secrets in Varlock.

`only` and `exclude` of `m.skills` take skill names of `from` or glob patterns. OpenCode shares `~/.agents/skills` with Codex and also reads `~/.claude/skills`. Excluding a skill from one folder cannot hide it from OpenCode while the other folder contains it.

`rig.yaml` holds only `rig`, `sync` and `upgrade`. `validate` names any other key there and where it goes in `rig.ts`. A `skills` key there moves into `rig.ts` as `skills: { from }` of `agents()`.

## What replaces a hand-rolled setup

`aqt-rig module list` names the modules aqt-rig ships, and `aqt-rig module add <module>` copies one into `lib/`. Replace each pattern on the left with what stands on its right.

| Hand-rolled | What aqt-rig ships |
|---|---|
| A link per coding agent for its instructions, its skills and its settings | `agents()` from `lib/agents/` with `skills: { from }`, the folder of the shared skills (see `agents.md`). An agent without a shipped adapter gets an entry with its own `instructionsFile` and `skillsDir`, and `settingsFile` when it gets `settings` |
| A template or a copy of a JSON or TOML file an app also writes | `m.json(target, data)` or `m.toml(target, data)`, which set only those keys |
| One copy of a file per OS or kind of machine, such as one mise `config.toml` per machine | One target, such as `~/.config/mise/config.toml`, with an `m.toml()` or `m.json()` call in each module that adds keys. Calls on one target are parts of one file |
| A git config template, or `git config --global` in a step | `m.gitconfig("~/.gitconfig", { ... })` with hand-written settings in a linked file it includes (see `files.md`); `gitIdentities()` from `aqt-rig module add git` for an identity per folder |
| An INI file such as `~/.npmrc` written by a script | `m.ini(target, keys)` |
| `curl ... \| sh` in a step | `run: installer("https://...")` |
| A binary downloaded and checked by hand | `download({ url, sha256, target, executable: true })` as both `check` and `run` |
| `test -e`, `test -L` or `command -v` as a step's check | `exists("~/...")`, `isLink("~/...")` or `onPath("tool")`. `exists()` passes on a link whose target is gone, unlike `test -e`, so keep a `shell` check such as `test -x` when the file must work |
| A marker file, so a step runs again after a repo file changes | `check: unchanged("path/in/repo")` |
| A constant that differs per profile, in `.env.<profile>`, a branch on the profile's name or a copy of a module per profile | Pass a module argument per profile. For one value per OS, import a table and check it with `satisfies Record<Machine["os"], number>` as in `values.md` |
| An `if` on the OS, the machine or a flag around calls | A plain `if (m.os === "mac")` for the OS, which `rig.ts` knows. `m.when(env.NAME.is(value), () => { ... })` or `m.match(m.arch, { ... })` for what only the machine knows |
| A script that removes dead links | `m.clean(...folders)` |

## Checking a change

Every command that needs the plan runs `rig.ts` itself, so an edit needs no build before `apply`. Check changes to `rig.yaml`, modules and the files they import. In CI use `validate --require-types` so a skipped type check exits 3 when the rest passed.

1. Run `aqt-rig validate`. It prints every problem as `file:line: message`, with `did you mean` for a close misspelling; a problem between two calls names both lines. It also checks the types with the TypeScript aqt-rig pins, and a type error is a problem with tsc's code, such as `modules/base.ts:7: TS2551: Property 'lnk' does not exist on type 'Machine'. Did you mean 'link'?`. Fix each one and run it again until it exits 0. When it says the types went unchecked because no tsc is there, run `aqt-rig tools --install-tools auto` once and validate again.
2. Run `aqt-rig plan <profile>` to see calls and source lines. `aqt-rig plan win --from lin` shows what changes from `lin` to `win` without reading machine values or running steps. The output includes literals from the repo.
3. Run `aqt-rig apply --dry-run` to see what the change does on this machine. It runs the checks the steps declare.
4. Commit the files you edited, `rig.yaml` included. `.rig/` is ignored and never committed.

To find which line of `rig.ts` made a file or a link, run `aqt-rig why <path>`. When `status` says the plan could not be built, fix what the reason names in the TypeScript, or ask the owner.

If `validate` says TypeScript reads `.rig/lib/`, remove the `aqt-rig/*` mapping in `tsconfig.json`. Replace `.rig/**/*.ts` with `.rig/aqt-rig.ts`, include `lib/**/*.ts` and point imports at the copies in `lib/`. Leave `.rig/lib/` alone. See `agents.md` for a missing copy.

## The pre-push hook

When a push fails with `aqt-rig: refused the push of ...`, the `rig.ts` of the pushed commit does not build, or what it builds has the problems the message lists. Fix them, commit the fix, and push again. Never push with `--no-verify`.
