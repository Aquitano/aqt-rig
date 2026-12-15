# Files, keys, give-back and steps

## Files written key by key

`m.json` and `m.toml` enforce plain scalar settings once adopted. An existing difference needs consent on first adoption, including upgrades. Import `initial` and `track` from `"aqt-rig"`. Use `initial("dark")` to fill a missing key once. Use `track(true)` to accept later profile edits while protecting local edits. Lists have that protection too. Omit keys that belong to the app.

For a public preference that should follow app edits across machines, import `sync` and use `sync(true)`, `sync("high")` for effort, or `sync("dark", ["dark", "light"])`. A saved preference takes precedence over that default. Inspect `aqt-rig why <file> --json` for the key policy and source. Never sync hooks, credentials or arbitrary text.

Show the owner `aqt-rig diff <file>` before taking over a different value. A terminal apply asks for consent to adopt it. Once adopted, a plain scalar follows the declaration even if the app edits it. Removing the declaration ends management and leaves the current value in place.

## Files written whole

`m.ini`, `m.gitconfig` and `m.text` write a whole file, which aqt-rig owns. An INI file holds keys and `[section]`s of keys. A git config file holds sections of variables, such as `{ user: { email: env.GIT_EMAIL } }`, and `{ gpg: { ssh: { allowedSignersFile: "..." } } }` for `[gpg "ssh"]`. Several calls on one target merge into one object. Hand-written git settings go in a file linked to another path, such as `~/.config/git/shared.gitconfig`, which the `~/.gitconfig` that `m.gitconfig` writes includes with `include: { path: "~/.config/git/shared.gitconfig" }`. Never link `~/.gitconfig` itself: `git config --global` and tools such as `gh auth setup-git` would then write into the repo.

When apply keeps a file that someone edited, report the path and leave it alone. For Git config and `.npmrc`, the owner can inspect a single file with `aqt-rig diff --show-content <file>` in a private terminal. Never request that output. Git or npm may have written a credential there.

For different Git identities by folder, `aqt-rig module add git` copies `gitIdentities` into `lib/git/index.ts`. After the default `m.gitconfig("~/.gitconfig", ...)` call, use `gitIdentities(m, { work: { under: "~/work", email: env.WORK_EMAIL } })`. A nested folder can override the work identity. This requires a generated `~/.gitconfig`.

To move a repo off a linked `~/.gitconfig`, change `rig.ts` to the layout above. On a machine where the link replaced a real file, the next apply moves that file back and keeps it, since it is in the way of the file `m.gitconfig` writes, so git reads neither the shared file nor the machine's keys. Tell the owner to move the settings worth keeping into `rig.ts` or the shared file, both of which are in the repo, so a credential stays out of them and in a credential helper, then to answer yes to the question `aqt-rig apply` asks at a terminal, which keeps the old file to give back. Check with keys that hold no secret: `git config --show-origin --get user.name` names `~/.gitconfig`, and a key of the shared file, such as `init.defaultBranch`, names that file.

## Removing a declaration

Removing a JSON or TOML key stops managing it and leaves the current value in place. The same applies when a condition stops holding or the profile changes. Whole files and links still give back what they replaced when safe.

To delete a released setting, remove it in the app after the next apply.

Skill links work the same way. aqt-rig records each skill link it makes, and removes, replaces or moves only those. Leaving a skill out of an agent removes the link aqt-rig made there and moves back the folder it replaced. A skill the owner added by hand, a folder an app downloads into, such as `~/.claude/skills/synced`, and a link another tool made stay, also when they point nowhere. Never remove or replace one of them to make room for a skill; report it as in the way.

Before its first write into a file the owner already had, apply copies the file as it was to `<file>.pre-aqt-rig`, with its mode, and names the copy. The copy stays for the owner to delete. It matters for a file written whole: once an app edits it, removing the line keeps the app's content, and the copy is the only place the old content is left. Never read a copy: like the file, it may hold a credential.

## `--overwrite`

`aqt-rig apply --overwrite <file>` explicitly takes the profile’s values for managed keys or replaces a whole text file. It can discard app edits. Initialized keys stay with the app. Run it only when the owner asks for that file.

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
