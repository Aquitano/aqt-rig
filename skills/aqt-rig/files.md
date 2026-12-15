# Files, keys, give-back and steps

## Files written key by key

`m.json(target, data)` and `m.toml(target, data)` set single keys in a file an app also writes, and the app keeps every other key. A TOML file keeps its comments and lines. A JSON file that changes is written again with two-space indentation and its keys in their order.

When apply says it keeps a key, an app or the owner set it to another value. In `apply --dry-run --json`, check `keys[].outcome` even when the file action is `update`. Rig can write one key while keeping another. A value the file held before Rig has the outcome `in-the-way`. An app's change can give `changed-outside` or `conflict`. Show the owner `aqt-rig diff <file>` and leave it. A key the file already held before aqt-rig is replaced by a yes to the question `aqt-rig apply` asks at a terminal, which keeps the old value to give back. `--overwrite` is the other way to take such a key, and it keeps the old value to give back the same way. A key an app changed after aqt-rig wrote it is taken only with `--overwrite`, and only when the owner asks.

## Files written whole

`m.ini`, `m.gitconfig` and `m.text` write a whole file, which aqt-rig owns. An INI file holds keys and `[section]`s of keys. A git config file holds sections of variables, such as `{ user: { email: env.GIT_EMAIL } }`, and `{ gpg: { ssh: { allowedSignersFile: "..." } } }` for `[gpg "ssh"]`. Several calls on one target merge into one object. Hand-written git settings go in a file linked to another path, such as `~/.config/git/shared.gitconfig`, which the `~/.gitconfig` that `m.gitconfig` writes includes with `include: { path: "~/.config/git/shared.gitconfig" }`. Never link `~/.gitconfig` itself: `git config --global` and tools such as `gh auth setup-git` would then write into the repo.

When apply keeps a file that someone edited, report the path and leave it alone. For Git config and `.npmrc`, the owner can inspect a single file with `aqt-rig diff --show-content <file>` in a private terminal. Never request that output. Git or npm may have written a credential there.

For different Git identities by folder, `aqt-rig module add git` copies `gitIdentities` into `lib/git/index.ts`. After the default `m.gitconfig("~/.gitconfig", ...)` call, use `gitIdentities(m, { work: { under: "~/work", email: env.WORK_EMAIL } })`. A nested folder can override the work identity. This requires a generated `~/.gitconfig`.

To move a repo off a linked `~/.gitconfig`, change `rig.ts` to the layout above. On a machine where the link replaced a real file, the next apply moves that file back and keeps it, since it is in the way of the file `m.gitconfig` writes, so git reads neither the shared file nor the machine's keys. Tell the owner to move the settings worth keeping into `rig.ts` or the shared file, both of which are in the repo, so a credential stays out of them and in a credential helper, then to answer yes to the question `aqt-rig apply` asks at a terminal, which keeps the old file to give back. Check with keys that hold no secret: `git config --show-origin --get user.name` names `~/.gitconfig`, and a key of the shared file, such as `init.defaultBranch`, names that file.

## Removing a line gives back

Removing a line from `rig.ts` undoes it on the next apply or sync. aqt-rig gives back what the key, text file or link held before it first wrote there: the old value returns, a key or file it created goes, and a real file a link replaced moves back. A value an app changed since aqt-rig wrote it stays. A dry run names what it would give back and why, never the value.

To drop a setting from a machine, remove its line. Do not edit the file by hand first, or the app's value counts as changed and stays.

Skill links work the same way. aqt-rig records each skill link it makes, and removes, replaces or moves only those. Leaving a skill out of an agent removes the link aqt-rig made there and moves back the folder it replaced. A skill the owner added by hand, a folder an app downloads into, such as `~/.claude/skills/synced`, and a link another tool made stay, also when they point nowhere. Never remove or replace one of them to make room for a skill; report it as in the way.

Before its first write into a file the owner already had, apply copies the file as it was to `<file>.pre-aqt-rig`, with its mode, and names the copy. The records give back, and the copy stays for the owner to delete. It matters for a file written whole: once an app edits it, removing the line keeps the app's content, and the copy is the only place the old content is left. Never read a copy: like the file, it may hold a credential.

## `--overwrite`

`aqt-rig apply --overwrite <file>` writes the profile's version of the keys it sets, or of the whole text file, without asking. A value that was there before aqt-rig ever wrote the key is kept to give back. An app's edit to a value aqt-rig already wrote is not kept. Run it only when the owner asks for that file.

## Paths in the way

When apply reports a path as in the way (a link into another folder, a real file or a real folder, or at a skill's path any link aqt-rig did not record, also one that points nowhere or into the repo), leave it. Only the owner can replace it, by answering the question `aqt-rig apply` or `aqt-rig init` asks at a terminal, or by running `aqt-rig init --replace-in-the-way`, which replaces without asking. Each moves real files and folders aside to a `.pre-aqt-rig` path. Without a terminal and without that flag, `init` keeps what is in the way, as apply does. For a generated file, the report says what a yes would do with the content the link points to.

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

A command's text holds no value of the machine. Name a public value in the step's `env`, as `env: { EMAIL: env.GIT_EMAIL }`, and read `"$EMAIL"` in `shell` or `$env:EMAIL` in `pwsh`.
