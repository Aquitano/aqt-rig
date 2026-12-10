# rig.ts, profiles and modules

## The shape of the config

`rig.ts` declares the profiles, and `default` there names each OS's profile. `aqt-rig profiles` lists the profiles and the default for each OS. A profile is `profile("linux", (m) => { ... })`. A module is a plain function that takes the machine `m` and calls it:

- `m.link(target, source)` links a file or folder of the repo into the home folder.
- `m.json(target, data)` and `m.toml(target, data)` set single keys in a file an app also writes. `m.ini`, `m.gitconfig` and `m.text` write a whole file. See `files.md`.
- `m.step(name, { env, check, run, undo })` runs `run` when `check` fails. See `files.md`.
- `m.skills(dir, { only, exclude, requires })` links the shared skills into an agent's folder, usually through `agents()` (see `agents.md`).
- `m.clean(...folders)` removes dead links into the repo from those folders.
- `m.when(env.NAME.is(value), () => { ... })` makes calls only when a value holds.

Everything comes from `import { ... } from "aqt-rig"`. Calls run in the order the code makes them. Targets start with `~/`. Link sources and the paths of `script()` and `unchanged()` are slash paths from the repository root. A file's content reads every name `.env.schema` declares as `env.NAME`, inside `` fmt`...` `` for text, and facts of the machine such as `m.user` and `m.home`. See `values.md` for where a value may go.

`only` and `exclude` of `m.skills` take skill names or glob patterns. OpenCode also reads `~/.claude/skills` and `~/.agents/skills`, so `only` and `exclude` on `opencode` cannot hide a skill `claude` or `codex` gets.

`rig.yaml` holds only `rig`, `hooks`, `sync`, `upgrade` and `skills.source`. `validate` names any other key there and where it goes in `rig.ts`.

## Checking a change

Every command that needs the plan runs `rig.ts` itself, so an edit needs no build before `apply`. After you change `rig.yaml` or a `.ts` file:

1. Run `aqt-rig validate`. It prints every problem as `file:line: message`, with `did you mean` for a close misspelling; a problem between two calls names both lines. It also checks the types with the TypeScript aqt-rig pins, and a type error is a problem with tsc's code, such as `modules/base.ts:7: TS2551: Property 'lnk' does not exist on type 'Machine'. Did you mean 'link'?`. Fix each one and run it again until it exits 0. When it says the types went unchecked because no tsc is there, run `aqt-rig tools --install-tools auto` once and validate again.
2. Run `aqt-rig apply --dry-run` to see what the change does on this machine.
3. Commit the files you edited, `rig.yaml` included. `.rig/` is ignored and never committed.

To find which line of `rig.ts` made a file or a link, run `aqt-rig why <path>`. When `status` says the plan could not be built, fix what the reason names in the TypeScript, or ask the owner.

## The pre-push hook

When a push fails with `aqt-rig: refused the push of ...`, the `rig.ts` of the pushed commit does not build, or what it builds has the problems the message lists. Fix them, commit the fix, and push again. Never push with `--no-verify`.
