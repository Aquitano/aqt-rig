<picture>
  <source media="(prefers-color-scheme: dark) and (max-width: 600px)" srcset="docs/assets/banner-compact-dark.svg">
  <source media="(max-width: 600px)" srcset="docs/assets/banner-compact-light.svg">
  <source media="(prefers-color-scheme: dark)" srcset="docs/assets/banner-dark.svg">
  <img src="docs/assets/banner.svg" alt="aqt-rig. machines as code. dotfiles, tools and agent skills for Linux, macOS and Windows." width="100%">
</picture>

<p align="center">
  <a href="https://github.com/Aquitano/aqt-rig/actions/workflows/check.yml"><img src="https://img.shields.io/github/actions/workflow/status/Aquitano/aqt-rig/check.yml?branch=main&style=flat-square&label=check" alt="Check on Linux, macOS and Windows"></a>
  <a href="https://github.com/Aquitano/aqt-rig/releases/latest"><img src="https://img.shields.io/github/v/release/Aquitano/aqt-rig?style=flat-square" alt="Latest release"></a>
  <a href="LICENSE"><img src="https://img.shields.io/github/license/Aquitano/aqt-rig?style=flat-square" alt="License"></a>
</p>

<p align="center">
  <a href="#commands">Commands</a> ·
  <a href="docs/spec.md">Spec</a> ·
  <a href="examples/config-repo">Example</a> ·
  <a href="hub">Argus</a> ·
  <a href="skills/aqt-rig/SKILL.md">Skill</a>
</p>

`aqt-rig` sets up all your machines from one Git repo. The hourly [sync](skills/aqt-rig/sync.md) pulls config changes and can send your local skill edits back to the repo.

## Install

To install a prebuilt release on Linux, macOS or Windows (amd64 or arm64), use mise.

```sh
mise use -g --pin github:Aquitano/aqt-rig@latest
```

From 0.12.0 the standard download contains the Rust CLI. It reads your existing TypeScript config,
Git checkout and ownership records. If you already use Rig, follow the [upgrade steps](docs/releases/v0.12.0.md)
before changing the timer or the Argus worker.

## Set up your first machine

Start with the [example config](examples/config-repo). The `plan` command below previews the Linux profile (`lin`). Use `mac` for macOS or `win` for Windows.

For a single machine, skip the `git remote` line. To sync across machines, replace `<git-url>` with the URL of an empty private repository.

```sh
aqt-rig new ~/.dotfiles
cd ~/.dotfiles
aqt-rig validate
aqt-rig plan lin
git add -A && git commit -m "Start from the aqt-rig example"
git remote add origin <git-url> && git push -u origin main
aqt-rig init
```

Run commands from the config repository or one of its subdirectories. Use `--repo` or `AQT_RIG_REPO` to select another repository. Until `init` or `--repo` [chooses a repo](docs/spec.md#which-repo-a-command-works-on), aqt-rig starts no program that repo names, such as Varlock or a step check, so a stray `rig.yaml` cannot take over.

Without a remote, sync commits your own skills and applies the config locally.

On each additional Linux or macOS machine, three lines do everything, starting without mise:

```sh
curl https://mise.run | sh
~/.local/bin/mise use -g --pin github:Aquitano/aqt-rig@latest
~/.local/bin/mise exec -- aqt-rig init <git-url>
```

[Activate mise](https://mise.jdx.dev/getting-started.html) in your shell to run `aqt-rig` by its name. On Windows:

```powershell
winget install jdx.mise
```

Then open a new terminal, which finds `mise`:

```powershell
mise use -g --pin github:Aquitano/aqt-rig@latest
mise exec -- aqt-rig init <git-url>
```

`init` clones the repo, runs install steps, writes generated files, links dotfiles and agent skills, and turns on an hourly timer. A file or link you already have where the profile puts one is in the way. `init` asks about it at a terminal and keeps it otherwise, and a setup script passes `--replace-in-the-way`.

For help migrating existing dotfiles, use the [setup prompt for a coding agent](#setup-with-a-coding-agent).

## What goes in the config

- **Write the config in TypeScript.** A module is a function that takes a machine. In `rig.ts`, `profile("linux", base, codingAgents)` calls both functions on the same machine, in order. The editor knows which files you can link, which variables you declared and which calls your OS supports. The built-in engine runs the config without Node. `aqt-rig validate` checks the types with a pinned compiler when you have a `tsconfig.json` and the compiler is installed.
- **Set up every machine from one git repository.** Each profile picks an OS and an ordered list of modules. `aqt-rig` runs install steps, sets keys in JSON and TOML files, writes INI, git config and text files whole, with values from a [Varlock](https://varlock.dev) schema, links dotfiles into your home folder, and links skills into `~/.claude/skills`, `~/.agents/skills`, or any other folder a profile declares with `m.skills`.
- **Set up your coding agents in one call.** `agents(m, { instructions, for: { claude: {}, codex: {} }, skills: { from }, mcp, gateway })` links each agent's instructions and skills and writes its MCP servers, gateway and settings into its own files. Skills can sit in group folders, and `exclude: ["pstack/*"]` leaves a whole group out, for every agent or for one. The repo holds the module as its own copy in `lib/agents/`, which a release never changes. `aqt-rig module update` updates a copy you have not edited to the module your release ships.
- **Send every agent through one model proxy.** `gateway: { url, key }` points all your agents at a proxy such as CLIProxyAPI, and the [`cliproxy` module](docs/modules/cliproxy.md) runs one on a Linux machine. See [Your coding stack in one file](#your-coding-stack-in-one-file).
- **Edit a skill once and get it on every machine.** Every hour, `aqt-rig sync` commits own skills untouched for 10 minutes, fetches remote changes, pushes when only own skills changed, and applies updates.
- **Set the keys you care about, and let apps keep the rest.** Apps rewrite their own settings files. `m.json` and `m.toml` set single keys, and `aqt-rig apply` decides each key on its own: it writes a key the file does not hold, puts back a value an app changed, keeps the change for a list or a key you wrap in `local()`, shares it with every machine for a key you wrap in `sync()`, and never touches the app's other keys. A TOML file keeps its comments and layout, and a JSON file that changes is written again with two-space indentation. `aqt-rig diff` shows key by key what apply would write and what it keeps. `m.ini`, `m.gitconfig` and `m.text` write the whole file, and keep one you already had until you agree to replace it.
- **Change a linked file on one machine and get it on the others.** `m.link("~/.config/starship.toml", "base/starship.toml", { sync: true })` makes sync commit an edit of the linked file once it has been quiet for 10 minutes, and push it. When two machines change the same lines, sync stops at the conflict and overwrites nothing.
- **Set up whole Linux machines.** `hosts.ts` declares packages, services, Docker, SSH and the firewall of a server with modules that aqt-rig ships and your own. The machine follows the commits you signed by itself, and risky changes wait for you. See [whole machines](docs/hosts.md).
- **Delete a line to undo it.** aqt-rig remembers what each file and link held before it first wrote there. When you remove a line from `rig.ts`, its `m.when` stops holding, or the machine takes another profile, the next apply or sync gives that back: the old text returns, a file it created goes, and a real file a link replaced moves back. A file an app changed since aqt-rig wrote it stays, and a key of a JSON or TOML file keeps its value. At a terminal, `apply` and `init` ask once before they replace a key or file you already had, and copy that file to `<file>.pre-aqt-rig` first. See [Writing and giving back](docs/spec.md#writing-and-giving-back).
- **Never wake up to a broken git tree.** `aqt-rig sync` tests merges in memory with `git merge-tree --write-tree`, never stashes, and never resolves conflicts for you. When two machines edit the same skill, sync leaves the tree alone, records the files, and exits 3.
- **Run one aqt-rig release on every machine.** `rig: "0.11.0"` in `rig.yaml` names the release that applies the repo, and `rig: ">=0.11.0"` the lowest one. A machine on a release the pin does not allow holds sync and apply, keeps its skill commits local, and says which release to install. `aqt-rig self-upgrade 0.11.0` installs that release, and without a version the latest one, as long as the pin allows it. A machine with `self_upgrade: on` in its `machine.yaml` installs a newer pinned release from the timer. `aqt-rig pin` writes the key, and `aqt-rig new` pins the release that ran it.
- **Upgrade tools on a schedule instead of by memory.** With `upgrade: { managers: [mise, brew-formulae] }` in `rig.yaml`, the scheduled sync runs `mise upgrade --yes` and `brew upgrade --formula` once a week within their declared version bounds. Without it the timer upgrades nothing, and `aqt-rig new` asks which you want. Pin a full version in mise or run `brew pin` to hold a tool.

## Try a change across machines

The [starter profiles](examples/config-repo/rig.ts) share their modules. The [timeout table](examples/config-repo/base/timeouts.toml) gives Windows a longer shell timeout. The [base module](examples/config-repo/modules/base.ts) imports it directly. TypeScript checks that every OS has a number, and aqt-rig reads the same TOML when it runs the profile. Try the [small example](docs/typed-data.md) or see [editor setup](docs/typed-data.md#set-up-your-editor).

```ts
import { profile, rig } from "aqt-rig";
import { base } from "./modules/base.ts";
import { codingAgents } from "./modules/agents.ts";

export default rig({
  profiles: {
    lin: profile("linux", base, codingAgents),
    mac: profile("mac", base, codingAgents),
    win: profile("windows", base, codingAgents),
  },
  default: { linux: "lin", mac: "mac", windows: "win" },
});
```

Run `aqt-rig plan win --from lin` on any OS. It shows the timeout change and the Windows Git setting. It leaves `env.GIT_EMAIL` as a reference and skips every step, including its check. Use `aqt-rig apply --dry-run` to see what would change on the current machine.

To vary settings within one profile, pass modules to `m.match(m.arch, { amd64: x64Tools, arm64: armTools })`. It also accepts a public string enum from `.env.schema`. Add an option and TypeScript tells you which cases are missing.

For a separate work email, run `aqt-rig module add git` and `aqt-rig env add WORK_EMAIL --public`. In `modules/base.ts`, import `gitIdentities` from `"../lib/git/index.ts"` and `env` from `"aqt-rig"`. Call it after the default Git settings.

```ts
gitIdentities(m, { work: { under: "~/work", email: env.WORK_EMAIL } });
```

After `apply`, Git uses the work email for repositories under `~/work`. Other repositories keep the default. See [the `git` module](docs/modules/git.md) for nested folders and signing keys.

## Commands

| Command | What it does |
|---|---|
| `aqt-rig new [<dir>]` | Asks a few questions, each with a flag and a default, writes the example config repo into an empty folder, builds its plan, and runs `git init`. |
| `aqt-rig init [<git-url>]` | Clones the repo if missing, offers to download Varlock, TypeScript and Node when needed, applies the profile, and turns the timer on. |
| `aqt-rig tools [--install-tools ask\|auto\|never]` | Downloads the Varlock, TypeScript and Node the repo needs into the state folder, and applies nothing. |
| `aqt-rig apply [--dry-run] [--require-values]` | Makes each link, file and step in the order `rig.ts` declares them, then links skills. Add `--require-values` in a script to exit with 3 when a file or step waits for values or Varlock gave none. |
| `aqt-rig why <path>` | Says which line of `rig.ts` declared a path, and where each value in it comes from. |
| `aqt-rig sync [--dry-run]` | Commits quiet own skills and linked files marked `sync: true`, pulls remote changes, pushes them, and applies. |
| `aqt-rig host list\|setup\|plan\|apply\|sync\|status` | Sets up a [whole Linux machine](docs/hosts.md) from `hosts.ts` and has it follow your signed commits. |
| `aqt-rig history` | Lists up to 30 whole-checkout runs recorded on this machine. |
| `aqt-rig rollback <run-id> [--dry-run]` | Previews or applies an earlier recorded revision locally. A real rollback saves a hold, so `sync` and `apply` wait for `resume`. |
| `aqt-rig resume` | Reapplies the current branch and clears a local rollback hold. |
| `aqt-rig revision <profile>` | Prints the name of what a profile declares at this commit, which `history --json` has for each run. Add `--json` for all of it. |
| `aqt-rig status` | Prints local state without fetching. |
| `aqt-rig diff [<file>] [--exit-code]` | Compares generated files with what the profile wants. Git and npm file contents stay hidden by default. `--show-content` shows one named file unless aqt-rig marked it sensitive. |
| `aqt-rig upgrade [--dry-run]` | Upgrades the mise tools and Homebrew formulae `upgrade.managers` names, or both when `rig.yaml` leaves the key out, within the versions their files allow. |
| `aqt-rig self-upgrade [<version>] [--dry-run]` | Installs the latest aqt-rig release, or the one you name, through mise and moves the timer to it. It refuses a release the pin does not allow, and prints the steps when mise did not install this aqt-rig. |
| `aqt-rig timer on\|off` | Registers or removes the `aqt-rig-sync` job on systemd, launchd, or Task Scheduler. |
| `aqt-rig validate` | Lists problems with their file and line, writes the editor types and checks the project with TypeScript. |
| `aqt-rig env add <NAME> [--public]` | Declares one variable. It is sensitive unless you pass `--public`. Enter its value when `apply` asks at a terminal. |
| `aqt-rig profiles` | Lists the profiles `rig.ts` declares and the default for each OS. |
| `aqt-rig plan <profile> [--from <profile>]` | Lists the calls and their source lines or compares two profiles. Add `--exit-code` to a comparison to exit with 3 when the calls differ. |
| `aqt-rig pin [--min] [<version>] [--dry-run]` | Writes the aqt-rig release every machine applies the repo with into `rig.yaml`, or with `--min` the lowest one, after checking that GitHub has that release. A machine on a release the pin does not allow holds its sync and apply until it has one that it allows. |
| `aqt-rig module list` | Says what each module of aqt-rig's library does and, in a config repo, how the repo's copy of it stands. |
| `aqt-rig module add <module>` | Copies a module of aqt-rig's library, such as `agents`, `argus` or `git`, into `lib/` of the repo, points the repo's imports at the copy, and records it in `lib/modules.json`. A repo uses a module only through such a copy. |
| `aqt-rig module update [<module>...]` | Updates a copy the repo has not edited to the module this release ships and prints how each profile's plan changes, running no step. An edited copy gets a diff and stays as it is. |
| `aqt-rig module outdated` | Says for each copied module whether it is current, behind, edited, edited and behind, or unknown to this release. |
| `aqt-rig skill install [--global \| --local]` | Writes the embedded aqt-rig agent skill globally (`~/.claude/skills` and `~/.agents/skills`) or into the config repo's shared skills folder. |
| `aqt-rig skill print [<file>]` | Writes the embedded aqt-rig agent skill, or one of its reference files, to standard output. |
| `aqt-rig completion <bash\|zsh\|fish\|powershell>` | Prints the script that lets a shell complete aqt-rig with Tab. `--help` shows the line to add for each shell. |

Every command takes `--json` and then prints one JSON document for programs: `status`, `validate` and `why` their own, every other command its lines, its exit code and, where it has one, its result. See [JSON output](docs/spec.md#json-output).

aqt-rig reads every value through [Varlock](https://varlock.dev). `.env.schema` declares each value, and each machine keeps its own values in `.env.local`, which git ignores. Secrets come from wherever `.env.schema` tells Varlock to read them: one of Varlock's plugins, such as 1Password, or a command such as `sops` through `exec()`. You run `sops`, `age-keygen` or `op` yourself. 1Password takes [three lines](docs/spec.md#values) at the top of `.env.schema`, and the timer's runs need a service-account token they can read without a person. See [Values](docs/spec.md#values).

## Your coding stack in one file

```sh
aqt-rig module add cliproxy
aqt-rig module add t3code
aqt-rig env add MODELS_KEY
```

```ts
// rig.ts
import { env, profile, rig, type Linux, type Machine } from "aqt-rig";
import { agents } from "./lib/agents/index.ts";
import { cliproxy } from "./lib/cliproxy/index.ts";
import { t3code } from "./lib/t3code/index.ts";

const proxy = { url: "https://models.example.ts.net", key: env.MODELS_KEY } as const;

const codingAgents = (m: Machine) =>
  agents(m, {
    instructions: "common/agents/AGENTS.md",
    skills: { from: "common/agents/skills" },
    for: { claude: {}, codex: {} },
    gateway: proxy,
  });

const runsProxy = (m: Linux) => cliproxy(m, { key: proxy.key });
const t3 = (m: Machine) => t3code(m, { agents: ["claude", "codex"] });

export default rig({
  profiles: {
    server: profile("linux", codingAgents, runsProxy),
    macbook: profile("mac", codingAgents, t3),
  },
  default: { linux: "server", mac: "macbook" },
});
```

Run `aqt-rig apply` at a terminal on each machine. It asks for the key, which is the same on every machine. On the server, sign the proxy in to your accounts once and put TLS in front of it, as [the `cliproxy` page](docs/modules/cliproxy.md) shows. The [`t3code` module](docs/modules/t3code.md) sets T3 Code's options. You install the agents and T3 Code yourself. If you have a proxy already, leave out `cliproxy`. A Claude plan behind a proxy can cost you the account, since [Anthropic's terms](https://code.claude.com/docs/en/legal-and-compliance) mean it for its own applications.

## Setup with a coding agent

Install the embedded agent skill globally with `aqt-rig skill install --global`, or into your config repository with `aqt-rig skill install --local` (`aqt-rig new` does the local install by default). An agent can also read the skill without installing by running `aqt-rig skill print`.

After `aqt-rig new ~/.dotfiles`, paste this prompt to let a coding agent set up the config, or migrate one from Dotbot, chezmoi, stow or shell scripts. For a repo in another folder, `new` prints the prompt with that folder:

```text
Set up my config with aqt-rig in ~/.dotfiles, and migrate the dotfiles I have. Run `aqt-rig skill print` first and follow it.
```

If a sync stops, ask it to run `aqt-rig status --json` and follow the skill, which resolves a conflict without rebasing or force-pushing.

## Upgrade

The [0.12.0 migration guide](docs/releases/v0.12.0.md) covers the switch from Go to Rust, rollback holds, and migration from the old Argus worker policy. Upgrade every scheduled copy before trying rollback.

**Upgrading from 0.10?** It has no `self-upgrade`, so [the first step is by hand](docs/releases/v0.11.0.md#upgrading-from-010). **From 0.9?** If `rig.yaml` pins `0.9.0`, [update the pin](docs/releases/v0.10.0.md#upgrading-from-09) first.

Each release that breaks a repo has a page in the [release notes](docs/releases) with what breaks and the steps to upgrade. Read the pages between your release and the new one before you install it. The [releases on GitHub](https://github.com/Aquitano/aqt-rig/releases) also list every change.

Install the new release on a machine with `aqt-rig self-upgrade`, or `aqt-rig self-upgrade <version>` for one release. It installs through mise and moves the timer to the new binary. Preview it with `--dry-run`. If mise did not install your aqt-rig, it changes nothing and prints the steps.

Every other machine holds its sync once you push a pin its release does not meet. Run `aqt-rig self-upgrade <version>` there too, or let the timer do it:

```yaml
# ~/.config/aqt-rig/machine.yaml, on each machine that should upgrade itself
self_upgrade: on
```

Add that line once `aqt-rig self-upgrade` works on the machine and `aqt-rig status` says that the timer is `on`. A release without this command refuses a `machine.yaml` that holds the key, so its sync stops. Remove the line before you go back to such a release.

The timer's sync then installs the release `rig:` names, or the minimum of `>=`, when it is newer than the running one, and goes on with it. It never follows the latest release, and keeps a newer one you chose in mise when the pin allows it. Everyone who can push to the repo can then choose which published release the machine runs, so set `signers` as well to accept a pin only from a [signed commit](docs/spec.md#signed-config).

To let a coding agent change the config repository, install the new release on one machine and paste this prompt there:

```text
Prepare my config repo for the version shown by `aqt-rig --version`.
Read `aqt-rig skill print`. Check rig.yaml and Git history for the last
version I used. If a partial upgrade or a version range makes that unclear,
ask me. Read the relevant notes in order, through the installed version, at
https://github.com/Aquitano/aqt-rig/tree/main/docs/releases.

Preserve my edits. Update the pin, modules, workflow and local skill where
the notes call for it. Ask before overwriting a customized skill. Stage each
skill update immediately so scheduled sync leaves it alone. Stage only your
own changes. Run `aqt-rig tools --install-tools auto`, then
`aqt-rig validate --require-types` and `aqt-rig apply --dry-run`.

Show me the diff, the dry run and what remains on each machine.
Do not commit, push, sync or apply changes.
```

## Learn more

- [Spec](docs/spec.md) says what aqt-rig promises: what it never overwrites, what it gives back, when sync stops, and what other programs may rely on.
- Each library module has a page: [agents](docs/modules/agents.md), [argus](hub/rig/README.md), [cliproxy](docs/modules/cliproxy.md), [git](docs/modules/git.md) and [t3code](docs/modules/t3code.md).
- [Example config](examples/config-repo) is a starter repository in TypeScript with Linux, macOS, and Windows profiles, generated files, a step, and two skills.
- [Argus](hub) is an optional dashboard. [Run the Hub with Docker Compose](hub/README.md#docker-behind-your-existing-access-proxy) on one server using the image from a release. The [Rig module](hub/rig) installs a separate worker on the profiles you choose. It downloads the pinned Rust worker and supports managed activation. Rig can also send reports on its own.
- [Agent skill](skills/aqt-rig/SKILL.md) teaches a coding agent to read `aqt-rig status --json` and act on each code, with a reference file per topic beside it.

## License

Licensed under [Apache-2.0](LICENSE).
