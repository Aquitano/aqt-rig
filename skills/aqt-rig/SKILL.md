---
name: aqt-rig
description: Operate aqt-rig, which keeps this machine and its agent skills in step with a config repository. Use when `aqt-rig status --brief` printed a line, when a sync stopped, when a skill edit did not reach another machine, or before changing files in the config repository.
---

# aqt-rig

`aqt-rig` links this machine's agent skills and dotfiles to a config repository, usually `~/.dotfiles`. A timer runs `aqt-rig sync` every hour: it commits edited own skills, takes in the remote's changes, pushes own skills, and applies. When the last upgrade is older than `upgrade.every`, that sync also runs `aqt-rig upgrade`. Edit skills in place, and sync commits and pushes the edit for every other machine.

A machine without a config repository starts one with `aqt-rig new <dir>`, which writes the example, builds its plan and runs `git init`. Run it with `--yes` and the flags for what the owner asked, since at a terminal it otherwise opens a form; `aqt-rig new --help` lists the flags. A command works on the repo `--repo` or `$AQT_RIG_REPO` names, else on the current folder or the nearest folder above it that holds a `rig.yaml`, else on the repo `machine.yaml` remembers, else on `~/.dotfiles`. So after `cd <dir>`, `aqt-rig apply --dry-run` previews and `aqt-rig init` sets the machine up, remembers the repo and turns the timer on. The first commit and a private remote are the owner's. Until a remote exists the repo is local only: sync commits own skills and applies, fetches and pushes nothing, and ends `ok`.

## Read the state first

```sh
aqt-rig status --json
```

It never fetches and changes nothing. Read these keys:

- `health`: aqt-rig's own verdict, `ok`, `attention` or `failing`, and its `findings`, worst first, each with a `severity`, a stable `code` and a `message`. Start here, then read the part a finding names.
- `sync.state` and `sync.reason` (`code`, `message`, `files`): what the last sync did and why it stopped.
- `repo.unpushed`, `repo.behind`, `repo.unpushed_own_skills_only`: the checkout compared with the remote as of the last fetch.
- `repo.local_only`: the repo has no remote, so nothing travels to other machines. That is no fault.
- `waiting.files`: changed files sync leaves alone, each with `why`.
- `apply.state`, `timer.state`, `upgrade.state`.
- `apply.changes`: what the last apply changed, when it applied this checkout, as `steps`, `links`, `skills` and `files`. It covers that one run, so a quiet run after a busy one shows none.

`hint` fields are for people. Act on `state` and `reason.code`.

`validate --json` prints a list of problems and `why --json` its own document. Every other command takes `--json` too, and then prints one document: `exit_code`, `lines` (each `level`, `label` and `text`) and, for `apply`, `sync`, `diff`, `upgrade` and a few more, a `result`. Act on `level`, `label` and `result`; a line's `text` is for people.

When `timer.state` is `outdated`, the scheduled job differs from the one `aqt-rig timer on` would schedule now, for example because an upgrade moved the binary. Tell the owner that `aqt-rig timer on` schedules it again. On Linux, when `timer.linger` is `false`, the job runs only while the owner is logged in. Tell the owner that `sudo loginctl enable-linger <user>` runs it at boot. It needs root, so leave it to the owner.

## What each sync state means

| `sync.state` | Meaning | What you do |
|---|---|---|
| `ok` | The last run finished. | Nothing. |
| `never` | Sync has not run on this machine. | Run `aqt-rig sync`. When `timer.state` is `off`, tell the owner that `aqt-rig timer on` schedules it. |
| `offline` | The remote could not be reached. | Nothing. The next run retries. |
| `push-failed` | The commits stay local. | Nothing, unless `sync.reason.message` names a rejected credential. Then tell the owner. |
| `error` | Sync stopped on something it did not expect, such as git being busy, or it was interrupted or cut off (`reason.code` `unfinished`). | Run `aqt-rig sync` once more. If it fails the same way, report `reason.message` to the owner. |
| `blocked` | Sync touched nothing. `reason.code` says why: `not-on-branch`, `detached-head`, `no-upstream`, `operation-in-progress`, `update-refused`. | Fix the named cause, for example `git switch main` or finish the merge in progress, then run `aqt-rig sync`. `no-upstream` means a remote exists but the branch does not track it; ask the owner before `git push -u origin main`. Ask the owner before you discard any of their work. |
| `conflict` | This machine and the remote changed the same files, listed in `reason.files`. | Resolve the conflict as below. |

`waiting.files` with `why` `outside-skills`, `copied-skill` or `staged` are for the owner to commit. Sync commits a file with `why` `quiet` on its own once the quiet period has passed.

## Resolve a skill conflict

Use plain git in the config repository, then let sync continue:

```sh
cd ~/.dotfiles
git merge origin/main
# edit each file git names: keep both machines' changes unless one clearly replaces the other
git add <each resolved file>
git commit --no-edit
aqt-rig sync
```

`aqt-rig sync` pushes the merge when it changes only own skills, and exits 0. Check `aqt-rig status` afterwards: `sync` says `ok`.

## Work with the repository the way sync expects

- Merge. Never rebase the config repository, and never force-push it. Other machines already have its commits.
- Edit an own skill in place and leave the commit to sync. A skill listed in the manifest (`sync.manifest` in `rig.yaml`, by default `common/agents/upstream-skills.json`) is copied from another repository, and sync never commits it. Never edit the copy without its manifest entry: change the skill in its source repository, then copy it here again and update the manifest in the same commit.
- Run `aqt-rig apply --dry-run` to see what apply would change. Run `aqt-rig apply --overwrite <file>` only when the owner asks for that file. It replaces an app's edits to the keys the profile sets, or the whole of a text file, with the profile's version, and what it replaces is not kept.
- Removing a line from `rig.ts` undoes it on the next apply or sync. aqt-rig gives back what the key, text file or link held before it first wrote there: the old value returns, a key or file it created goes, a real file a link replaced moves back. A value an app changed since aqt-rig wrote it stays. A dry run names what it would give back and why, never the value. To drop a setting from a machine, remove its line; do not edit the file by hand first, or the app's value counts as changed and stays.
- A step that installs something keeps it when its line goes, unless it has an `undo`: `m.step("lazygit", { check: onPath("lazygit"), run: shell\`brew install lazygit\`, undo: shell\`brew uninstall lazygit || true\` })`, or on Windows `undo: pwsh\`winget uninstall --id JesseDuffield.lazygit --exact\``. The undo is `shell` or `pwsh`, never `script()` or `installer()`, and it runs once when the step is no longer declared for the machine (line removed, `m.when` no longer holds, another profile), only where aqt-rig ran `run` itself. A committed removal reaches every machine at its next sync, so add an `undo` only for what should go from all of them, and make it succeed when the thing is already gone. A failed undo fails the run and is tried again on the next one.
- When apply reports a path as in the way (a link into another folder, a real file or a real folder), leave it. Only the owner can replace it, by answering the question `aqt-rig apply` asks in a terminal or by running `aqt-rig init`. Either moves real files and folders aside to a `.pre-aqt-rig` path. For a generated file, the report says what a yes would do with the content the link points to.
- A generated file that waits for values is not a failure. `status` lists it as waiting for values, and the values line of `apply` says which value is missing or invalid. An invalid value is fixed in `.env.local` by the owner; never read or edit that file yourself.
- `m.link(target, source, { sync: true })` makes sync commit an edit of the linked repo file or folder by itself after the quiet period, and push it. Only a link takes `sync`.
- Profiles live in `rig.ts`, and `default` there names each OS's profile. A profile is `profile("linux", (m) => { ... })`, and a module is a plain function that takes the machine `m` and calls it: `m.link(target, source)`, `m.json(target, data)`, `m.toml(target, data)`, `m.ini(target, data)`, `m.gitconfig(target, data)`, `m.text(target, content)`, `m.step(name, { env, check, run, undo })`, `m.clean(folder)` and `m.when(vars.NAME.is(value), () => { ... })`. Calls run in the order the code makes them. Targets start with `~/`, and link sources, `script()` and `unchanged()` paths are slash paths from the repository root. Everything comes from `import { ... } from "aqt-rig"`.
- `m.json` and `m.toml` set single keys in a file an app also writes, and the app keeps every other key. A TOML file keeps its comments and lines; a JSON file that changes is written again with two-space indentation and its keys in their order. When apply says it keeps a key, an app or the owner set it to another value: show the owner `aqt-rig diff <file>` and leave it. A key the file already held before aqt-rig is replaced by a yes to the question `aqt-rig apply` asks in a terminal, which keeps the old value to give back; only a key an app changed after aqt-rig wrote it needs `--overwrite`, and only when the owner asks.
- A repo made by `aqt-rig new` sets up the coding agents with `agents(m, { instructions, agents, mcp })` from `common/agents/rig.ts`, a plain module over the calls above. It links the Markdown file `instructions` as the own instructions of each agent in `agents` (`claude`, `codex`, `opencode`), and does nothing for an agent left out. `mcp` takes servers by name, each a `url` (`https://...`, `http://127.0.0.1...` or `http://localhost...`) and an optional `token`, a `secret.NAME`. Each server is one key in each selected agent's config file: `mcpServers.<name>` in `~/.claude.json`, `mcp_servers.<name>` in `~/.codex/config.toml`, `mcp.servers.<name>` in `~/.config/opencode/opencode.json`. The token goes only into `~/.config/mcp-tokens/token-<name>`, which Claude and Codex read through a helper command and OpenCode through `{file:...}`. To add a server with a token, declare the token in `.env.schema` and ask the owner to set its value. Codex on Windows cannot read a token, so `agents()` fails the build when a Windows profile passes one with `codex` in `agents`. The example's Windows profile shares `coding`, which holds Codex, so give that profile its own call: `agents(m, { ...coding, agents: ["claude"], mcp })`, or `mcp` without the token.
- `agents()` also takes `gateway: { anthropic, openai, key }`, which sends each agent's model requests through a model gateway such as LiteLLM. It writes only the gateway's address and the key the owner put into the repo's secrets, and never copies, stores or moves an agent's subscription login. `anthropic` is the gateway's root for the Anthropic API, written without `/v1` and without a slash at the end, since rig.ts cannot change a value of the machine and OpenCode would get `//v1`; `openai` is its OpenAI address, ending in `/v1`. Each is a literal (`https://...`, `http://127.0.0.1...` or `http://localhost...`) or a `vars.NAME`, and an agent is pointed at the gateway only when the address for its API is given. Claude gets `env.ANTHROPIC_BASE_URL` and `env.ANTHROPIC_AUTH_TOKEN` in `~/.claude/settings.json`. Codex gets `model_provider = "gateway"` and `[model_providers.gateway]` in `~/.codex/config.toml`, with `experimental_bearer_token`. OpenCode gets `providers.anthropic.settings` and `providers.openai.settings` (`baseURL` and `apiKey`) in `~/.config/opencode/opencode.json`. Each sends the key as a bearer token, except OpenCode's anthropic provider, which sends it as `x-api-key`. The key goes into those files, so it works on every OS, and `diff` never shows those files' values. aqt-rig's own records in the state folder hold it too, in files of mode 600, since giving a value back needs it; it is nowhere else. Without `key`, each agent keeps its own login and only the address changes; Codex then gets `requires_openai_auth = true`. To share a gateway with every machine, declare its addresses in `.env.schema` as values marked `@sensitive=false`, with the address as the value, such as `LLM_GATEWAY_URL=https://llm.example.com`, and commit the schema; declare the key there without a value, and ask the owner to run `aqt-rig secret set LLM_GATEWAY_KEY` once and commit and push `secrets.sops.json`. A new machine runs `aqt-rig secret key` and gives the key it prints to the owner, who runs `aqt-rig secret allow <key>` on a machine that can already decrypt and pushes; the new machine's next sync or apply then fills in the key.
- `m.ini`, `m.gitconfig` and `m.text` write a whole file, which aqt-rig owns. An INI file holds keys and `[section]`s of keys; a git config file holds sections of variables, such as `{ user: { email: vars.GIT_EMAIL } }`, and `{ gpg: { ssh: { allowedSignersFile: "..." } } }` for `[gpg "ssh"]`. Several calls on one target merge into one object. A hand-written `~/.gitconfig` is linked from the repo and includes the small file `m.gitconfig` writes. When apply keeps such a file, someone edited it: show the owner `aqt-rig diff <file>` and leave it.
- Every command that needs the plan runs `rig.ts` itself, so an edit needs no build before `apply`. `.rig/aqt-rig.ts` holds the types; `aqt-rig validate` writes it, so in a fresh clone run `aqt-rig validate` before `tsc`. After you change a `.ts` file, run `aqt-rig validate` and `mise exec -- tsc --noEmit` in the repository (its `mise.toml` pins `node` and `"npm:typescript"`, and mise installs them on first use), and commit only the TypeScript. When `status` says the plan could not be built, fix what the reason names in the TypeScript, or ask the owner. To find which line of `rig.ts` made a file or a link, run `aqt-rig why <path>`; it changes nothing. When a push fails with `aqt-rig: refused the push of ...`, the `rig.ts` of the pushed commit does not build, or what it builds has the problems the message lists: fix them, commit the fix, and push again; never push with `--no-verify`.
- `rig.yaml` holds only `hooks`, `sync`, `upgrade` and `skills.source`; `validate` names any other key there and where it goes in `rig.ts`. A file's content reads the names `.env.schema` declares as `vars.NAME`, or `secret.NAME` for a sensitive one, inside `` fmt`...` `` for text, and facts of the machine such as `m.user` and `m.home`. A value is sensitive unless the schema marks it `@sensitive=false`. A secret goes only into a file's content, never into a command, a step's `env`, a check, a path or a condition. A command's text holds no value of the machine: name a public one in the step's `env`, as `env: { EMAIL: vars.GIT_EMAIL }`, and read `"$EMAIL"` in `shell` or `$env:EMAIL` in `pwsh`.
- After you edit `rig.yaml` or a `.ts` file, run `aqt-rig validate`. It runs `rig.ts` as it is and writes only the types in `.rig/aqt-rig.ts`. Which agent gets which skill is the `skills` block in `rig.ts`; a leftover `common/agents/skill-profiles.json` is a problem to move into it. It runs nothing and prints every problem as `file:line: message`, with `did you mean` for a close misspelling; a problem between two calls names both lines. Fix each one and run it again until it exits 0. `--json` prints the same problems as a list of `file`, `line` and `message`. `aqt-rig profiles` lists the profiles and the default for each OS.
- `.env.local` holds this machine's own values and stays out of git. Never print it. A value every machine shares lives encrypted in `secrets.sops.json`. Never read, print or write their values, and never run `varlock load` without `--agent`, since its summary shows the start of sensitive values. To add a value, declare it in `.env.schema`; for a shared one, ask the owner to run `aqt-rig secret set <name>`, and for a machine's own, to run `aqt-rig apply` in a terminal. Run `aqt-rig secret check` after changing `rig.ts` or the schema. When sync stops as `conflict` on `secrets.sops.json`, keep one side with `git checkout --ours` or `--theirs` and ask the owner to set the other side's values again.
- Run `aqt-rig upgrade` only when the owner asks. `aqt-rig upgrade --dry-run` is always safe. Only the timer's sync upgrades; an `aqt-rig sync` you run does not. `aqt-rig sync --dry-run` says whether an upgrade is due.

## Exit codes

0 done (also `offline`), 1 failed, 2 wrong usage, 3 sync stopped and needs the owner (`conflict`, `blocked`).
