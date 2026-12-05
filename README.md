<p align="center">
  <img src="docs/assets/banner.svg" alt="aqt-rig. Machines as code. Dotfiles, tools and agent skills for Linux, macOS and Windows. A ginger cat sleeps in the corner." width="100%">
</p>

<p align="center">
  <a href="https://github.com/Aquitano/aqt-rig/actions/workflows/check.yml"><img src="https://img.shields.io/github/actions/workflow/status/Aquitano/aqt-rig/check.yml?branch=main&style=flat-square&label=check" alt="Check on Linux, macOS and Windows"></a>
  <a href="https://github.com/Aquitano/aqt-rig/releases/latest"><img src="https://img.shields.io/github/v/release/Aquitano/aqt-rig?style=flat-square" alt="Latest release"></a>
  <a href="LICENSE"><img src="https://img.shields.io/github/license/Aquitano/aqt-rig?style=flat-square" alt="License"></a>
  <a href="go.mod"><img src="https://img.shields.io/github/go-mod/go-version/Aquitano/aqt-rig?style=flat-square" alt="Go version"></a>
</p>

<p align="center">
  <a href="docs/spec.md">Spec</a> ·
  <a href="examples/config-repo">Example config</a> ·
  <a href="skills/aqt-rig/SKILL.md">Agent skill</a>
</p>

---

Start a config repository from the [example](examples/config-repo), push it to a private remote, and set the machine up:

```sh
aqt-rig new ~/.dotfiles
cd ~/.dotfiles
git add -A && git commit -m "Start from the aqt-rig example"
git remote add origin <git-url> && git push -u origin main
aqt-rig init
```

Inside the repo's folder, or any folder below it, every command works on that repo. `--repo` or `AQT_RIG_REPO` names another. On a single machine the remote can wait: without one, the repo is local only, and sync commits own skills and applies without fetching or pushing. Every other machine clones it with `init`. `init` clones the repo, runs install steps, renders templates, links dotfiles and agent skills, and registers an hourly timer.

<p align="center">
  <img src="docs/assets/commands.svg" alt="The main aqt-rig commands: new starts a config repo from the example, init clones the repo and sets the machine up, apply installs tools, renders templates and links dotfiles and skills, sync pulls, pushes your skills and applies every hour, status shows what the machine is missing or stuck on, diff compares generated files with their templates, upgrade updates mise and Homebrew tools within their pins, and secret keeps shared secrets encrypted and typed." width="100%">
</p>

---

- **Write the config in TypeScript, with types.** `rig.ts` declares profiles from modules you define once and reuse: links, generated files and install steps, with paths relative to each module's file. `aqt-rig build` runs it in a JavaScript engine built into aqt-rig, so no machine needs Node to build or apply, and writes the result to `.rig/rig.lock.yaml`, which every other command reads. The lock file stays out of git: each machine's sync builds its own, so two machines' config edits merge as plain TypeScript. An optional pre-push hook refuses a push whose `rig.ts` does not build or builds a config with problems. The types reject unknown keys, OS names, template values the schema does not declare, and link or template sources that are not files of the module's folder, up to three levels below it, fewer in a large folder; `validate` checks the rest.
- **Set up every machine from one git repository.** Each profile picks an OS and an ordered list of modules. `aqt-rig` runs bash install steps, renders templates with values from a [Varlock](https://varlock.dev) schema, links dotfiles into your home folder, and links skills into `~/.claude/skills`, `~/.agents/skills`, or any other agent folder the `skills` block declares.
- **Edit a skill once and get it on every machine.** Every hour, `aqt-rig sync` commits own skills untouched for 10 minutes, fetches remote changes, pushes when only own skills changed, and applies updates.
- **Keep app edits to generated JSON files.** Desktop apps rewrite their own settings files. `aqt-rig apply` merges JSON key by key against the last rendered base so template updates keep what the app changed.
- **Never wake up to a broken git tree.** `aqt-rig sync` tests merges in memory with `git merge-tree --write-tree`, never stashes, and never resolves conflicts for you. When two machines edit the same skill, sync leaves the tree alone, records the files, and exits 3.
- **Upgrade tools on a schedule instead of by memory.** Once a week by default, the scheduled sync runs `mise upgrade --yes` and `brew upgrade --formula` within their declared version bounds. Pin a full version in mise or run `brew pin` to hold a tool.

```sh
go install github.com/Aquitano/aqt-rig/cmd/aqt-rig@latest
```

Installing from source requires Go 1.27 or later. Release archives for Linux, macOS, and Windows on amd64 and arm64 will also install with `mise use -g --pin github:Aquitano/aqt-rig@latest`.

## Commands

| Command | What it does |
|---|---|
| `aqt-rig new [<dir>]` | Asks a few questions, each with a flag and a default, writes the example config repo into an empty folder, builds its lock file, and runs `git init`. |
| `aqt-rig build` | Runs `rig.ts`, writes `.rig/rig.lock.yaml`, and lists the problems `validate` finds without Varlock. |
| `aqt-rig init [<git-url>]` | Clones the repo if missing, offers to download Varlock, sops and Node and to connect 1Password when needed, applies the profile, and turns the timer on. |
| `aqt-rig tools [--install-tools ask\|auto\|never]` | Downloads the Varlock, sops and Node the repo needs into the state folder, and applies nothing. |
| `aqt-rig apply [--dry-run]` | Runs install steps, links files and skills, runs after-link steps, then renders templates. |
| `aqt-rig sync [--dry-run]` | Commits quiet own skills, pulls remote changes, pushes own skills, and applies. |
| `aqt-rig status [--json \| --brief]` | Prints local state without fetching. |
| `aqt-rig diff [<file>] [--exit-code]` | Compares generated files with their templates. Files with sensitive values show no diff. |
| `aqt-rig upgrade [--dry-run]` | Upgrades mise tools and Homebrew formulae within the versions their files allow. |
| `aqt-rig timer on\|off` | Registers or removes the `aqt-rig-sync` job on systemd, launchd, or Task Scheduler. |
| `aqt-rig validate [--json]` | Lists every problem in the config as `file:line: message`, and runs nothing. |
| `aqt-rig secret key\|allow\|set\|check` | Keeps shared secrets encrypted in the repo with SOPS, typed by a Varlock schema. |
| `aqt-rig secret connect` | Connects this checkout to its configured 1Password vault, or replaces its service-account token. |

For 1Password, choose it in `aqt-rig new` and give an existing field's `op://` reference to test the connection. Create a read-only service account for the intended vault, then paste its token at the hidden `init` prompt on each machine. Keep only the references in Git. For automation, `init --install-tools=auto` downloads the pinned Varlock without prompting; pass the token through the scheduled job's credential environment as `OP_SERVICE_ACCOUNT_TOKEN`. See [the secrets spec](docs/spec.md#aqt-rig-secret).

Add `aqt-rig status --brief` to your shell profile. It prints nothing while the machine is healthy and prints one line when a sync stops, an apply fails, or a problem lasts three sync intervals.

## Setup with a coding agent

Paste this prompt into Claude Code, Codex, or another coding agent:

```text
Read skills/aqt-rig/SKILL.md from github.com/Aquitano/aqt-rig and run
`aqt-rig status --json`. If this machine is not set up yet, read
docs/spec.md and examples/config-repo, then help me build a config
repository and run `aqt-rig apply --dry-run` before changing anything.
If a sync stopped, follow the skill to inspect the reason and resolve any
conflict without rebasing or force-pushing.
```

## Learn more

- [Spec](docs/spec.md) holds every rule: `rig.ts` and `rig.yaml`, templates, the scheduler, sync states, and exit codes.
- [Example config](examples/config-repo) is a starter repository in TypeScript with Linux, macOS, and Windows profiles, a template, and two skills.
- [Agent skill](skills/aqt-rig/SKILL.md) teaches a coding agent to read `aqt-rig status --json` and handle each sync state.

## License

Licensed under [Apache-2.0](LICENSE).
