# Files, keys, give-back and steps

## Files written key by key

Each key that `m.json` and `m.toml` set has a mode. An enforced key, the default for a scalar, is put back by the next apply or sync when an app changes it. A local key, the default for a list, keeps the app's change on this machine and reports it. `local()` and `enforce()`, imported from `"aqt-rig"`, wrap a value, an `env.NAME`, a list or an object, and an object passes its mode to every key below it unless a nearer wrapper says otherwise:

```ts
m.json("~/.config/app/settings.json", local({ model: "opus", theme: "dark", telemetry: enforce(false) }));
```

Wrap a key the app's own commands change, such as a model or theme picker, in `local()`. `track()` is its earlier name and still works. A wrapper goes around a whole list, never inside one, and only in `m.json` and `m.toml`. Leave keys that belong to the app out of the profile. `aqt-rig why <file>` names the mode of each key.

`sync()` shares an app's change with every machine: sync commits it to a file in `preferences/` and pushes it, and the next sync elsewhere writes it. It wraps a boolean, `sync(true)`, or a string and the strings it may be, `sync("dark", ["dark", "light"])`, and nothing else. Use it for a choice the owner makes in the app and wants on every machine, such as a theme. When two machines change one key between syncs, the second keeps its own value and reports `conflict` in `sync.shared_settings` (see `codes.md`). The commit that first calls `local()` or `sync()` must also raise `rig:` in `rig.yaml` to at least 0.10.0, which aqt-rig 0.9 cannot build: ask the owner to run `aqt-rig pin --min 0.10.0` (see `sync.md`).

A key that differs from the profile before aqt-rig enforces it, such as an app's change from before 0.9.0, is in the way. Show the owner `aqt-rig diff <file>`: a terminal apply asks to take it over, once. In `apply --dry-run --json`, check `keys[].outcome` even when the file action is `update`, since apply can write one key while keeping another. A value the file held before aqt-rig has the outcome `own-value`. A key apply puts back has the outcome `wrote` and the reason `reset`. An app's change to a local key gives `changed-outside` or `conflict`.

## Files written whole

`m.ini`, `m.gitconfig` and `m.text` write a whole file, which aqt-rig owns. An INI file holds keys and `[section]`s of keys. A git config file holds sections of variables, such as `{ user: { email: env.GIT_EMAIL } }`, and `{ gpg: { ssh: { allowedSignersFile: "..." } } }` for `[gpg "ssh"]`. Several calls on one target merge into one object. Hand-written git settings go in a file linked to another path, such as `~/.config/git/shared.gitconfig`, which the `~/.gitconfig` that `m.gitconfig` writes includes with `include: { path: "~/.config/git/shared.gitconfig" }`. Never link `~/.gitconfig` itself: `git config --global` and tools such as `gh auth setup-git` would then write into the repo.

When apply keeps a file that someone edited, report the path and leave it alone. For Git config and `.npmrc`, the owner can inspect a single file with `aqt-rig diff --show-content <file>` in a private terminal. Never request that output. Git or npm may have written a credential there.

For different Git identities by folder, `aqt-rig module add git` copies `gitIdentities` into `lib/git/index.ts`. After the default `m.gitconfig("~/.gitconfig", ...)` call, use `gitIdentities(m, { work: { under: "~/work", email: env.WORK_EMAIL } })`. A nested folder can override the work identity. This requires a generated `~/.gitconfig`.

To move a repo off a linked `~/.gitconfig`, change `rig.ts` to the layout above. On a machine where the link replaced a real file, the next apply moves that file back and keeps it, since it is in the way of the file `m.gitconfig` writes, so git reads neither the shared file nor the machine's keys. Tell the owner to move the settings worth keeping into `rig.ts` or the shared file, both of which are in the repo, so a credential stays out of them and in a credential helper, then to answer yes to the question `aqt-rig apply` asks at a terminal, which keeps the old file to give back. Check with keys that hold no secret: `git config --show-origin --get user.name` names `~/.gitconfig`, and a key of the shared file, such as `init.defaultBranch`, names that file.

## Removing a declaration

Removing a JSON or TOML key stops managing it and leaves the current value in place, whatever its mode. The same applies when a condition stops holding or the profile changes. A key declared again later that holds another value is in the way. Whole files and links still give back what they replaced when safe.

To delete a released setting, remove it in the app after the next apply.

Skill links work the same way. aqt-rig records each skill link it makes, and removes, replaces or moves only those. Leaving a skill out of an agent removes the link aqt-rig made there and moves back the folder it replaced. A skill the owner added by hand, a folder an app downloads into, such as `~/.claude/skills/synced`, and a link another tool made stay, also when they point nowhere. Never remove or replace one of them to make room for a skill; report it as in the way. One exception: a link aqt-rig did not record that points at the skill of its own name in the shared skills folder, directly or in a group, is repointed and recorded when that skill moves into, out of or between groups.

Before its first write into a file the owner already had, apply copies the file as it was to `<file>.pre-aqt-rig`, with its mode, and names the copy. The copy stays for the owner to delete. It matters for a file written whole: once an app edits it, removing the line keeps the app's content, and the copy is the only place the old content is left. Never read a copy: like the file, it may hold a credential.

## `--overwrite`

`aqt-rig apply --overwrite <file>` takes the profile's values for the keys it sets, local ones included, or replaces a whole text file. It can discard app edits. Run it only when the owner asks for that file.

## Paths in the way

When apply reports a path as in the way (a link into another folder, a real file or a real folder, or at a skill's path any link aqt-rig did not record, also one that points nowhere or into the repo, except one to the skill of its own name in the shared skills folder), leave it. Only the owner can replace it, by answering the question `aqt-rig apply` or `aqt-rig init` asks at a terminal, or by running `aqt-rig init --replace-in-the-way`, which replaces without asking. Each moves real files and folders aside to a `.pre-aqt-rig` path. Without a terminal and without that flag, `init` keeps what is in the way, as apply does. For a generated file, the report says what a yes would do with the content the link points to.

Many apps save by putting a new file in place of the old one, which replaces a link aqt-rig made. `status` then names the path as in the way. For a link with `sync: true`, sync takes the app's file into the repo by itself. When the repo's file may have changed too, it keeps both and says so: show the owner both files. Once the repo's file holds what the owner wants and the app's file holds the same, the next sync links it again.

## Steps and undo

`m.step(name, { env, check, run, undo })` runs `run` when `check` fails. A step that installs something keeps it when its line goes, unless it has an `undo`:

```ts
m.step("lazygit", {
  check: onPath("lazygit"),
  run: shell`brew install lazygit`,
  undo: shell`brew uninstall lazygit || true`,
});
```

On Windows, `undo: pwsh\`winget uninstall --id JesseDuffield.lazygit --exact\``. An undo is `shell` or `pwsh`, never `script()` or `installer()`.

- The undo runs once when the step is no longer declared for the machine (line removed, `m.when` no longer holds, another profile), and only where aqt-rig ran `run` itself.
- Renaming a step undoes nothing when the renamed step keeps its `run` or its `undo`, and its `env`.
- A committed removal reaches every machine at its next sync, but sync and the timer run no undo. It waits for `aqt-rig apply` run by hand, and `status --json` lists it in `apply.undo_waiting`.
- Add an `undo` only for what should go from every machine that ran the step.
- A failed undo fails the run and is tried again on the next one, unless the step's check fails too: then the thing is already gone and the undo counts as done. A step whose check is `unchanged()` or `script()` has no such fallback, so make its undo succeed when the thing is already gone.

For a tool that a package manager installs, `m.tool` is the short form of such a step. One call serves every OS:

```ts
m.tool("ripgrep", {
  command: "rg",
  install: { mise: "ripgrep@14.1.1", brew: "ripgrep", winget: "BurntSushi.ripgrep.MSVC" },
});
```

- It is `m.step("ripgrep", { check: onPath("rg"), run })`, so the plan shows a step. Leave `command` out when it is the name. When the command is missing after the install, the step fails and says so.
- The first manager in the order written that the machine has installs the tool. When that fails the step fails, and no other manager is tried. mise and brew serve Linux and macOS, mise and winget Windows. A profile whose OS none of them serves does not build.
- `mise use --global` writes the tool into the machine's global mise config. When a profile links that file from the repo, put the tool there and leave out `m.tool`.
- It does not look at versions: a new version in `install` changes nothing where the command is there. It has no undo, so the tool stays when the line goes. Use `m.step` for either, or for another manager.

A command's text holds no value of the machine. Name a public value in the step's `env`, as `env: { EMAIL: env.GIT_EMAIL }`, and read `"$EMAIL"` in `shell` or `$env:EMAIL` in `pwsh`.
