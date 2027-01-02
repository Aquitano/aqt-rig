# Whole machines

`hosts.ts` in the config repo declares what a Linux machine has below the home folder: packages, files of the system, services, accounts. The machine follows that file itself. Every hour it takes in the newest commit, compares everything and changes what differs. It needs Ubuntu or Debian with systemd. The shipped modules are tested on Ubuntu 26.04.

`rig.ts` still sets up home folders. The two do not read each other, and a machine can use either one alone.

## Declare a machine

```sh
aqt-rig module add system
```

```ts
// hosts.ts
import { host, hosts } from "aqt-rig";
import { account, browsers, docker, firewall, packages, ssh, swap } from "./lib/system/index.ts";
import { hello } from "./modules/hello.ts";

export default hosts({
  // The hostname of the machine, and the account its services run as
  builder: host({ user: "me" },
    packages("git", "zsh"),
    account({ shell: "/usr/bin/zsh" }),
    swap("8G"),
    ssh,
    firewall({ allow: ["22/tcp"] }),
    docker({ rootless: true }),
    browsers,
    hello,
  ),
});
```

`aqt-rig host list` shows what that declares, on any OS and without touching a machine. `validate` and the pre-push hook build `hosts.ts` too. Add it to `include` in `tsconfig.json` for types.

Modules run in order, so an account with zsh comes after the package zsh. When something fails, nothing after it changes, in later modules either, until a next run gets past it.

## Set a machine up

On the machine, root needs git access to the repo, such as a read-only deploy key. Then:

```sh
sudo "$(which aqt-rig)" host setup git@github.com:me/dotfiles.git
sudo aqt-rig host plan
sudo aqt-rig host apply
sudo aqt-rig host apply ssh firewall docker # what the line before left waiting
```

The first command runs your own aqt-rig as root. On a machine whose account is not an administrator, download the release as root instead, since that account could have replaced its copy.

`setup` installs aqt-rig as `/usr/local/bin/aqt-rig` and turns on an hourly check, `aqt-rig-host.timer`. On a new machine it changes nothing else, and neither does the check until you ran `host apply` once.

| Command | What it does |
|---|---|
| `aqt-rig host list` | Shows the machines of `hosts.ts` and which changes wait |
| `aqt-rig host status` | Shows the commit the machine follows, what waits and what failed. `aqt-rig status` shows it too |
| `sudo aqt-rig host plan` | Compares and shows each difference, and changes nothing |
| `sudo aqt-rig host apply` | Applies what need not wait, names what does and then exits with 3 |
| `sudo aqt-rig host apply <module>...` | Applies these modules, with what waits in them |
| `sudo aqt-rig host sync` | Does now what the hourly check does |

### Take in only signed commits

Everyone who can push to the repo can change these machines as root. Where that is too much, such as with coding agents that push, name the keys you trust:

```sh
sudo aqt-rig host setup --signers allowed_signers
```

The file is the same as for [`signers` in `machine.yaml`](spec.md#signed-config), which does this for the home folder. It is copied to `/etc/aqt-rig/allowed_signers`, and deleting that copy turns the check off. The machine then takes in a commit when one of these keys signed it, along with everything below it. `git commit --allow-empty -S` on top releases what is unsigned. When `aqt-rig sync` or your agents sign with your usual key, trust another one that only you can use.

## What applies by itself

Every module is made with `auto` or `hold`. The machine applies changes of an `auto` module by itself. A change of a `hold` module waits, `status` names it, and `sudo aqt-rig host apply <module>` applies it. Use `hold` for what can lock you out, stop running programs or hand out rights. There is no default, so a module always says which one it is.

A file that was on the machine before aqt-rig is never replaced unasked. In an `auto` module too, its change and the rest of that module wait for `host apply <module>`. `host plan` shows the difference, and aqt-rig keeps the old content. A file that already holds what you declare counts as agreed, so later changes to it follow the module.

In `hosts.ts` you can decide otherwise for one machine:

```ts
auto(docker({ rootless: true })),
hold(rustCache({ size: "15G", memory: "6G" })),
```

| Module of `lib/system` | | |
|---|---|---|
| `packages("jq", ...)` | auto | Packages of the distribution |
| `account({ shell, uid, groups })` | auto | The account, whose services start at boot |
| `securityUpdates` | auto | Installs security updates daily |
| `swap("8G")` | auto | A swap file |
| `browsers` | auto | What a headless Chromium needs to run with its sandbox. Every program may then create user namespaces |
| `rustCache({ size, memory, slice })` | auto | One sccache server for all checkouts |
| `ssh` | hold | Logins with a key only |
| `firewall({ allow, trust })` | hold | ufw that refuses everything else |
| `docker({ rootless, versions, settings })` | hold | Docker from its own repository. Published ports bind to localhost unless a container says otherwise |
| `nvidia("580-server")` | hold | The driver of one branch, used from the next boot |
| `passwordlessSudo` | hold | The account may do everything as root |

`aptRepository(s, name, { url, components, key })` adds a vendor's repository inside a module of your own.

## Write a module

A module of yours works exactly like a shipped one:

```ts
// modules/hello.ts
import { auto, shell } from "aqt-rig";

export const hello = auto("hello", (s) => {
  s.packages("jq");
  s.file("/usr/local/bin/hello", { from: "files/hello.sh", values: { port: 8080 }, mode: "755", check: "bash -n %s" });
  s.service("hello.service", { user: true, text: "[Service]\nExecStart=/usr/local/bin/hello\n\n[Install]\nWantedBy=default.target\n" });
});
```

| Call | What it does |
|---|---|
| `s.packages("jq", { zip: "3.0-15" })` | Installs packages, the second at exactly that version |
| `s.file(path, { text or from, values, mode, check, then })` | Writes a whole file. `from` is a file of the repo, in which `{{port}}` becomes the value `port`. `check` tests the new file, `%s`, before it replaces the old one. `then` runs after a change |
| `s.service(unit, { text or from, user, start })` | Keeps a unit enabled and running, and restarts it when its content changes. With `start: false` it only installs the unit |
| `s.dropIn(unit, name, { text or from, user, restart })` | Adds settings to a unit that something else installs |
| `s.sysctl(name, { ... })` | Writes and loads kernel settings |
| `s.step(name, { check, run, undo, user })` | Anything else: runs `run` while `check` fails |

A path under `~/` and `user: true` act as the machine's user, with that user's rights alone. Everything else is root's. The home folder is `/home/<user>`.

Everyone who reads the repo reads `hosts.ts`, and a plan prints the files it declares. Keep secrets out of it.

## What it keeps to

- **With `--signers`, signed commits only.** They must descend from the commit the machine follows. The signature of GitHub on a merge does not count. A signature names no branch: a signed commit that someone merges from another branch counts too, so sign only what every machine may run.
- **A config that does not build changes nothing.** The machine stays on the commit it follows and says why. When a single file fails its `check`, the old one stays, and so does everything after it. What came before it in that commit is applied.
- **An interrupted run is made up for.** The next run compares everything again. Before a file changes, aqt-rig notes that its `then` is due, so a restart that an interruption swallowed still happens.
- **A line you remove is taken back:** a service stops, a file goes or gets its earlier content back, and a step runs its `undo`. A file that someone changed since stays. Packages, accounts and a step without `undo` stay too.
- **Root runs no program a user can replace.** `host setup` copies aqt-rig to `/usr/local/bin`. An upgrade of your own copy leaves that one alone, and when the pin in `rig.yaml` asks for a newer one, the machine holds still until you run `host setup` with the new release again.

`systemctl disable --now aqt-rig-host.timer` stops the hourly check. `journalctl -u aqt-rig-host` shows what it did.
