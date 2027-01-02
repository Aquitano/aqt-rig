# What aqt-rig promises

This file holds the rules a reader cannot get from the code: what aqt-rig never does to your files, what it gives back, when it stops, and what other programs may rely on. A test or the code shows everything else. The [README](../README.md) lists the commands, and the [agent skill](../skills/aqt-rig/SKILL.md) explains how to use them.

aqt-rig sets up a machine from a profile in a config repo, keeps your own agent skills in step across machines, and upgrades mise tools and Homebrew formulae when the repo asks for it. It also sets up [whole Ubuntu and Debian machines](hosts.md). It does not separate secrets between groups of machines.

## Which repo a command works on

The first of these that applies: `--repo`, `$AQT_RIG_REPO`, the current folder or the nearest one above it with a `rig.yaml`, the repo `machine.yaml` remembers, `~/.dotfiles`. The walk upward skips a folder the user does not own.

A `rig.yaml` in an unpacked archive is enough to make a repo, so a repo that only the current folder named, and that `machine.yaml` does not remember, is **not chosen**. In such a repo aqt-rig starts no program the repo names: no Varlock, no step check, no git, no tsc. `apply`, `sync`, `timer on`, `tools`, `upgrade`, `self-upgrade` and `module add` refuse it with exit code 3. `--repo` or `$AQT_RIG_REPO` chooses it, and so does `init` while `machine.yaml` names no repo.

git always works on that repo, also when a hook or `git rebase --exec` set `GIT_DIR` for another one.

## Which profile a machine takes

The first of these that applies: `init --profile`, the entry for the machine's `id` in `machines.yaml`, the profile `machine.yaml` remembers, the profile of its hostname under `hosts`, the `default` for the OS.

An assigned or remembered profile the repo does not declare is an error. So is a `machine.yaml` that does not parse or is empty. aqt-rig never falls back to the next source then, because applying another profile would undo what the right one set up.

## The config

`rig.ts` builds a plan: per profile, the calls in the order the code made them. Every machine on one commit must build the same plan. So `rig.ts` runs in an engine built into aqt-rig that has no clock, no random numbers, no environment, no network, and access only to the TypeScript, JavaScript and [data files](typed-data.md) it imports inside the repo. Imported TOML, YAML and JSON count as build inputs for sync and the pre-push check, but a push that only adds or edits skills passes without a build. Treat them as public config. Plans and diagnostics can show their contents. These are guards against accidents, not a security boundary.

- `m.os` is the only fact of the machine `rig.ts` can branch on. `m.arch`, `m.home`, `env.NAME` and the like are references that `apply` fills in. `m.when` and `m.match` decide on them at apply.
- Every target is under `~/`. A target may not replace aqt-rig's own files, and may not lie inside a folder the profile links, since it would be written into the repo.
- A problem in the config names its file and line. `validate` lists all of them, and a pre-push hook refuses a push whose config does not build. The hook never replaces a hook of yours.
- A module of aqt-rig's library is used only as a copy in the repo's `lib/`. A release never changes a copy, and `module update` never touches one you edited.

## Writing and giving back

aqt-rig owns what the profile declares and nothing else. A key of a JSON or TOML file is one thing it can own, and so is a whole text, INI or git config file, or a link.

For each of them it keeps a record with two values: `before`, what was there before aqt-rig first changed it, and `base`, what aqt-rig last wrote. The record is saved before the write, so a run that is cut off loses nothing. Writes go through a temporary file that is renamed into place.

| What is there | What apply does |
|---|---|
| Nothing, or what aqt-rig wrote | Writes the new value |
| Something you had before | Keeps it and reports it as **in the way**. One question at a terminal offers to replace everything in the way |
| An app changed an **enforced** key | Puts it back |
| An app changed a **local** key, or you edited a whole file | Keeps the change and reports it |
| A dead link, or a link into the config repo, where a link or file should go | Replaces it without asking, except for a skill link it did not record (see Skills) |
| A key the profile does not declare | Never writes, removes or reports it |

- In `m.json` and `m.toml` a scalar is enforced and a list is local, unless `enforce()`, `local()` or `sync()` says otherwise. The nearest wrapper wins.
- If an app sets a key before aqt-rig first enforces it, the app's value stays until you agree to replace it. This also applies if the first automatic write was interrupted before Rig recorded its success. A key already enforced or explicitly adopted stays enforced.
- A value that a yes replaces becomes `before`. A real file or folder that a link replaces moves to `<path>.pre-aqt-rig`. The first write into a file you already had copies it there too. A yes removes a link in the way without touching what it points to.
- `apply --overwrite <file>` also takes the profile's value where an app's change was kept. Nothing keeps that change.
- An app's object where the profile wants a single value stays, also with a yes or `--overwrite`. You clear it by hand.
- Only an answer at a terminal, `--overwrite` or `init --replace-in-the-way` replaces what is in the way. Sync and the timer never do.
- A file whose name is longer than 195 bytes, or 195 UTF-16 code units on Windows, is not written and the run says so. The limit is lower where the file system takes only shorter names. The name it is moved aside under would get too long to bring an app's save back.

When a line goes from `rig.ts`, its `m.when` stops holding, or the machine takes another profile:

- A whole file and a link give back what was there before, as long as they still hold what aqt-rig wrote. Otherwise your change stays.
- A JSON or TOML key keeps its current value, and aqt-rig stops managing it. It removes such a key only when it created it and a key the profile still declares needs its place.

The wrapper of a JSON or TOML key decides what becomes of an app's change to it:

| Wrapper | An app changes the key on one machine |
|---|---|
| `enforce()` | apply puts the profile's value back |
| `local()` | the change stays on that machine |
| `sync()` | sync commits the change to `preferences/`, and every machine takes it |

- `sync()` takes a boolean, or a string and the strings it may be, as `sync("dark", ["dark", "light"])`. It takes no object, list or value of the machine. Sync shares nothing else of the file.
- Sync shares a change only after every config commit of this machine is pushed, and with `--no-push` it shares none. `status` and `sync --json` name each held key and why.
- When the repo's value changed too, the app's value stays on that machine, and sync reports the key as a conflict. No output shows the value. `apply --overwrite <file>` takes the repo's.

A call that needs a value the machine does not have **waits**. Nothing of that file is written or given back, and the run does not fail.

Records hold real values, secrets included. They live in the state folder with mode 600, and no command, report or JSON document shows them.

## Steps

A step runs when its check fails. It runs again on the next apply when it failed.

- An `undo` runs once the step is no longer declared, and only on a machine where aqt-rig itself ran the step. Without an `undo`, what the step installed stays.
- Sync and the timer run no undo, since an uninstall cannot be given back. It waits for the next `apply` or `init`, which runs it also from a script or an agent.
- `download()` installs only a file with the pinned SHA-256 and never replaces one that is already there. Use another path for each version.
- Unattended, a check gets 2 minutes and a step 30. Then its whole process tree is stopped.
- `m.tool()` is a step without an undo. The first of its package managers that the machine has installs the tool while its command is missing, and the step fails when the command is still missing then. It neither compares versions nor removes the tool.
- Steps run on this machine even with `--home`, which changes only `HOME`.

## Skills

A skill is a folder with a `SKILL.md` directly in the folder that `m.skills` or `agents()` names, or in a group there: a folder without a `SKILL.md`. Nothing deeper is a skill, and nothing in a skill is searched for more. A skill is linked under its own name, so the agents see no group, and while two skills have one name, ignoring case, apply links no skill. A pattern in `only` or `exclude` matches a skill's name or its folder, so `pstack/*` names every skill of the group `pstack`. All calls of a profile name the same folder.

aqt-rig removes, replaces or moves only the skill links it recorded. A skill you added by hand, a folder an app downloads into and a link another tool made stay. One exception: a link it did not record that points at `<from>/<name>` or `<from>/<group>/<name>`, where `<from>` is the folder of shared skills and `<name>` is the link's own name, is replaced without asking and recorded once that skill moved into, out of or between groups. An agent's skills folder that is itself a link gets nothing linked into it.

## Sync

The timer runs `aqt-rig sync` every `sync.every`, an hour in the example. One run:

1. Stops as `blocked` when the checkout is not on `sync.branch`, has no upstream although it has a remote, has a detached HEAD, or is in the middle of a merge, rebase, cherry-pick or revert.
2. Commits own skills and the files a link marks with `sync: true`, each in a commit of its own. It waits until a file has not changed for 10 minutes. It never commits a skill that `common/agents/upstream-skills.json` lists as copied, anything that is staged, or a folder with a `.git` of its own.
3. Fetches. Without a connection the run ends as `offline`, which is no failure.
4. Moves the checkout forward, or merges when both sides have commits. It tests the merge outside the working tree first. On a conflict, or when git would overwrite a local file, nothing changes and the run stops.
5. Pushes, but only when every outgoing commit touches nothing except own skills and marked files. Your other commits wait for your own push.
6. Runs `apply` when the commit changed, or the last apply failed, held back or waits for values. Otherwise it only puts enforced keys back.
7. Shares what apps changed at keys that `sync()` wraps, in one commit that it pushes before the checkout moves to it.

Sync never rebases, never force-pushes, never stashes and never resolves a conflict. git never waits for a password there, except that a sync you start yourself at a terminal signs a share commit as git config says, and the signing program may ask for its passphrase there. A repo without a remote only commits and applies.

Rig keeps up to 30 whole-checkout runs in local history. `rollback <run-id>` applies an exact earlier revision on this machine with today's values. Links into the checkout show the restored branch's contents. Rollback names links whose contents differ.

Rollback runs no install step, undo or package manager. It refuses a known change to an install step. If Rig cannot read the current config, it warns that it cannot compare steps. Rollback also refuses an incompatible pin, a running upgrade or extension, Git replacement objects, or a saved sync job that differs from what this binary would register or cannot be verified. Stop other scheduled copies of older releases first.

Rollback never changes `~/.config/argus/worker.json` or `~/.config/argus/rig-worker.json`. It refuses if the target declares a different policy, would change the policy on disk or would expose a different one through a link. If the current config is unreadable, Rig must verify that neither the target nor the machine has a policy. Check workers with a custom `--config` path separately.

Before changing files, rollback saves a private hold with no config values or secrets. Rig and the final Go release (0.11.1) treat an unreadable or newer marker as a hold. `sync` stops before fetch or apply. It and `apply`, `init`, `upgrade`, `timer on`, `tools`, `env add`, `pin` without `--dry-run`, `skill install`, `new --skill global`, `module add` and `module update` refuse with exit code 3. A manual `apply --dry-run` still works. No extension runs or job moves. Rig still sends configured reports and leaves the saved report unchanged. `timer off` works and manual `self-upgrade` can install a newer release to meet the branch pin.

`status` shows the hold. After an interrupted checkout, `resume` names any edited files that differ between the two commits and keeps the hold until you resolve them. It then restores and reapplies the branch. It clears the hold once no phase stopped and no file or link failed. Waiting values, paths in the way and deferred undo steps stay visible as partial outcomes. A failed install step exits 1 and the next apply retries it.

Each run keeps the plan it applied in the private state folder for as long as `history` lists it: text of the config repo and names of values, and no value of the machine.

An unattended apply **holds back** while `rig.yaml`, `rig.ts`, a file it loads, `machines.yaml` or `.env.schema` differs from the last commit as Git stored it, whatever `git replace` shows, so a draft never reaches the machine on its own. It then only links the skills the last apply linked.

### The pinned release

`rig: "0.9.0"` in `rig.yaml` names the one release that may apply the repo, and `rig: ">=0.9.0"` the lowest. On any other release `init`, `apply`, `resume` and `diff` apply nothing and exit 3. `sync` still commits own skills, but pushes, takes in and applies nothing, and exits 3 too. It reads the pin of the incoming commit before it takes the commit in. A dev build applies anyway and warns.

`aqt-rig self-upgrade` installs the latest release, or the one you name, through mise. It exits 3 and changes nothing for a release the pin does not allow, for an older one unless the pin names exactly it, and when mise did not install the running aqt-rig. mise makes the new release the global one only after its binary says it is that release.

No release installs itself, except on a machine whose own `machine.yaml` says so:

```yaml
# ~/.config/aqt-rig/machine.yaml
self_upgrade: on
```

The timer's sync, and no other, then installs the release the pin asks for when it is newer than the running one: the exact one, or the minimum of `>=`, never the latest. Then the new release runs that sync again.

- The setting is not in the repo, so no commit can turn it on.
- A release from before this setting refuses a `machine.yaml` that holds it. Add it once the timer runs a release that knows it, and remove it before you go back.
- When mise already runs a newer release that the pin allows, the sync goes on with that one and changes nothing in mise.
- The pin comes from the commit sync is about to take in, after the signature check below, or from the commit the checkout is on. A pin that is only in the working tree installs nothing.
- When the install fails, the machine stays held back on the old release, `status` says why, and the timer's sync tries that release again a day later.

### Signed config

Everyone who can push to the repo can run programs on every machine. `signers` in a machine's `machine.yaml` names an SSH allowed signers file, and sync then takes in config only when a key in that file signed it:

```yaml
# ~/.config/aqt-rig/machine.yaml
signers: ~/.config/aqt-rig/allowed_signers
```

- Config is every file outside the skill folders, a file directly in a group included. A change to it comes in only as the tree of a signed commit. Otherwise sync stops as `blocked` with the code `update-refused`.
- A signed commit counts only when it descends from a commit the checkout has, since the key may sign in other repositories too. A merge that brings in the history of another repository, even for a skill, needs a signed commit that contains it. Once the checkout has that history, later signed commits of that repository count here too.
- A signature names no branch. Anyone who can push can move `sync.branch` forward to a commit you signed on another branch, and sync takes it in. Sign only config that every machine may run.
- It fails closed: a signers file that cannot be read, git before 2.34 or a missing `ssh-keygen` stops the sync. A pin that stops there installs no release.
- `rollback` goes only to the commit the checkout is on or one in its history, and only when a key that is in the file today made a valid SSH signature on that commit itself. A signed commit after it does not count. An unsigned commit that only changes a skill is refused too, although sync takes it in. It refuses when it cannot check, or when a grafts file changes what git shows.
- The setting is not in the repo, so no commit can turn it off.
- A value that `sync()` shares is config. Sync signs its commit when git config sets `commit.gpgSign`, with the key and format git config names, and leaves it unsigned when it is unset or false. A signature that fails holds the value, and it is never committed unsigned instead. The timer signs only with SSH through git's own `ssh-keygen` on Linux and macOS, with neither `gpg.ssh.program` nor `gpg.ssh.defaultKeyCommand` set, and gives it no terminal, askpass or SSH agent, so only a key file without a passphrase signs. Otherwise, or when that signature fails, it holds the value as `sign-by-hand`, and a sync you start at a terminal signs it with the agent or a passphrase as usual. A machine with `signers` takes it only when a key in its file made an SSH signature. An unsigned commit, an OpenPGP signature or another SSH key stops that machine as `blocked` until you sign a commit that holds the value.
- Files in a skill folder are not checked, so the config must not link, import or run one. A skill is also text that an agent follows. `init` trusts the first clone. `git pull` by hand is not checked.

To turn it on, sign your commits with an SSH key (`git config --global gpg.format ssh`, `user.signingkey` and `commit.gpgsign true`), write one line per trusted key into the file, such as `me@example.com ssh-ed25519 AAAA...`, and copy it to each machine outside the repo.

## Whole machines

`aqt-rig host` makes an Ubuntu or Debian machine match its entry under `hosts` in `rig.ts`, as root. [hosts.md](hosts.md) explains it.

- Root changes a machine only when its hostname is under `hosts` and someone ran `host setup` and `host apply` there. `apply` and sync of a home folder never run a system module.
- A profile or host for Ubuntu or Debian changes nothing on a machine whose `/etc/os-release` names another distribution.

- The machine takes in the newest commit of its branch, so everyone who can push there is root on it. Once `/etc/aqt-rig/allowed_signers` exists, which `host setup --signers` writes, it takes in only a commit that a key in there signed with SSH and that descends from the one it follows. A file that cannot be read stops it.
- An unattended run changes nothing until someone ran `host apply` once. After that it applies the modules made with `auto`. Modules made with `hold` wait for `host apply <module>`, and so does a file that would replace one aqt-rig did not write, with the rest of its module. `host apply` without a module applies neither.
- After a failure, a run changes nothing more.
- A commit whose `rig.ts` does not build, does not declare the machine, or needs another release changes nothing. The machine goes on with the commit it follows.
- Before aqt-rig changes a file it records that, with what was there before. A run that is cut off anywhere is finished by the next one, the restart after a changed file included.
- It takes back only what it made: a file that still holds what it wrote, a service, a step with an `undo`. It never removes a package or an account.
- Files under `~/` and steps with `user: true` are handled with the rights of the user alone. Root writes no file in a folder that others can write to.
- `/var/lib/aqt-rig/host.json`, which everyone on the machine can read and `status --json` shows as `host`, names changes and holds no content of a file. `host.problems[].code` is an open set.

## Values

[Varlock](https://varlock.dev) reads every value. `.env.schema` in the repo declares them, and `.env.local`, which git ignores, holds this machine's own. Where shared secrets come from is up to the schema: a Varlock plugin, or a command that `exec()` runs.

- Varlock decides what is sensitive: every value, unless the schema marks it `@sensitive=false` or its header says `@defaultSensitive=false`.
- A sensitive value goes only into the content of a file. A step's `env` and a condition refuse it, because a command's environment shows in the process list.
- No output shows a sensitive value, and `diff` hides a file that holds one. It also hides git config files and `.npmrc`, since git and npm write credentials there themselves.
- aqt-rig never shows what Varlock prints on standard error, since that may quote a value. For a sensitive value it says only that it is invalid, or that its source gave none, as while a password manager is locked.
- `apply` asks at a terminal for a missing value and appends the answer to `.env.local`, only while git ignores that file. It never changes a line that is there.
- Varlock runs with its telemetry off.

For 1Password, these lines at the top of `.env.schema` are the whole setup:

```sh
# @plugin(@varlock/1password-plugin@2.0.7)
# @initOp(token=$OP_TOKEN, allowAppAuth=true)
# @setValuesBulk(opLoadEnvironment(<environment id>))
# ---

# @optional @sensitive @internal @type=opServiceAccountToken
OP_TOKEN=
```

The third line loads a 1Password Environment, so each secret in it needs only `aqt-rig env add NAME`. It takes `op` 2.41 or later. While 1Password is locked, Varlock loads no value at all. To read single items instead, leave that line out and write `NAME=op("op://<vault>/<item>/<field>")`.

A machine with nobody there to unlock 1Password needs a service account token under the name `OP_TOKEN`, in the environment of the scheduled job or encrypted in `.env.local`. These lines do not read `OP_SERVICE_ACCOUNT_TOKEN`. aqt-rig passes either token only to Varlock, never to a step, an extension or git.

## Downloaded tools

`init` and `tools` download Varlock, TypeScript and Node when the repo needs them and the machine lacks them: after a question at a terminal, or with `--install-tools auto`. `env add` downloads Varlock. Each download is HTTPS only, has a SHA-256 pinned in aqt-rig, and goes into the state folder.

## Upgrades and the timer

The timer is one job that runs `sync`: a systemd user timer, a launchd agent or a scheduled task. It keeps running the binary that turned it on. An `apply`, a `sync` or a `resume` you start yourself moves the job to its own binary, and says so, when the job differs from what `timer on` would schedule only in its binary, the job's binary is an older release or is gone, and the repo's pin allows the running one. `self-upgrade` moves it to the release it installed by the same rules, also from a newer release when the pin names exactly the one it installed, and so does the timer's sync when it installed one, except on macOS, where launchd would stop that sync. There the job hands each run over to the new release until you start a sync or an apply. Otherwise the timer's own sync, a dev build and a dry run never move it, and a job that is off or that you changed stays as it is. Otherwise `status` says `outdated`, and `aqt-rig timer on` schedules it again.

The timer's sync upgrades only what `upgrade.managers` in `rig.yaml` names, `mise` or `brew-formulae`, and nothing without that key. A sync you run yourself never upgrades. `aqt-rig upgrade` upgrades both when the key is missing. Every upgrade stays within the versions your files pin. `aqt-rig` never turns on lingering on Linux and says when it is off.

## Extensions

An extension is a program in `extensions/<name>/index.ts` that runs with Node after a `sync`, `apply` or `upgrade` of the checkout `machine.yaml` remembers:

```ts
import { readEvent } from "../../.rig/aqt-rig.ts";

const { event, status } = await readEvent();
if (event === "sync" && status.sync.state === "conflict") console.log("a sync needs you");
```

- It can observe a run and never change one: its exit code only shows in `status`.
- It runs from the committed version, never from the working tree, and also after a run that failed or was blocked.
- It has 2 minutes. None runs after a dry run, after a run that found another one at work, on a release the pin does not allow, or while the installed copy cannot be checked against the commit or repaired from it.
- `extensions: off` in `machine.yaml` turns them off on that machine.

## Report

With `report.url` in `machine.yaml`, the machine sends its status there after every `init`, `sync`, `apply` and `upgrade` of the checkout `machine.yaml` remembers, whatever the result was. A dry run sends none, and neither does a run that found another one at work.

- It is a `POST` of exactly what `status --json` prints, with the token of `~/.config/aqt-rig/report.token` as `Authorization: Bearer`, and the headers `X-Aqt-Rig-Event` (the command) and `X-Aqt-Rig-Source` (`scheduled` or `manual`). When the status cannot be collected, the body has only `schema_version`, `machine` and `error`.
- The URL is HTTPS, or HTTP to the machine itself.
- It has 10 seconds, no retry and no redirect. A failed report never changes the exit code.
- [report.schema.json](report.schema.json) describes both bodies. Every release ships it.

## JSON output

With `--json` a command prints exactly one JSON document, asks nothing, and keeps its exit code. `status`, `validate` and `why` print their own documents. Every other command prints an envelope, and so do these three on wrong usage or an error that stops them early:

```json
{
  "schema_version": 1,
  "command": "apply",
  "exit_code": 0,
  "lines": [{ "level": "warn", "label": "file", "text": "~/.app.json: kept a local setting" }],
  "result": { "dry_run": true, "profile": "devbox", "complete": true, "incomplete": [], "items": [], "waiting": null }
}
```

The skill's [status.md](../skills/aqt-rig/status.md) describes the results and [codes.md](../skills/aqt-rig/codes.md) lists every code.

- A new key or line never changes `schema_version`. Removing a key, changing its meaning or adding a value to a closed set raises it, here and in `status --json`, and the release notes say so.
- Open sets, which may grow without that: `items[].reason`, `keys[].reason`, `keys[].outcome`, `incomplete` and `error_code`. Read an outcome you do not know as `failed`, and act on `action` when you do not know the reason.
- `text`, `message` and `hint` are for people and may change. `level`, `label` and codes are for programs.
- `complete: false` means that aqt-rig could not decide everything, so an empty list of items is not a clean result.
- No document holds a sensitive value, or what a record says was there before.

## Modules

The Argus module owns `~/.config/argus/rig-worker.json` as a whole. A successful replacement drops jobs omitted from the declaration. Before replacing or removing a managed policy, Rig suspends new jobs. Only a managed worker can activate it. A standalone worker refuses a policy with an activation marker, even a damaged one.

Each module of the library has a page of its own: [agents](modules/agents.md), [argus](../hub/rig/README.md), [cliproxy](modules/cliproxy.md), [git](modules/git.md), [system](hosts.md) and [t3code](modules/t3code.md).

## Releases

A tag `vMAJOR.MINOR.PATCH` on `main` releases aqt-rig, and `argus-vMAJOR.MINOR.PATCH` releases Argus alone. A release that breaks a repo, the JSON output or the report has `docs/releases/<tag>.md` with the steps to upgrade.

## Exit codes

| Code | Meaning |
|---|---|
| 0 | Done. Also `offline`, and `status` whenever it can read |
| 1 | Something failed, or `validate` found a problem |
| 2 | Wrong usage |
| 3 | Stopped safely for a conflict or a block in `sync`, a rollback that holds the machine, a release the pin does not allow, a `self-upgrade` to an older release or of an aqt-rig mise did not install, a repo that was not chosen, or a module copy or import only a person can change. Also a difference with `--exit-code`, a skipped TypeScript check with `validate --require-types` when no problems were found, or, with `apply --require-values` when nothing failed, a file or step that waits for values or a Varlock that gave none |
