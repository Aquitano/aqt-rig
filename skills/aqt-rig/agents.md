# Coding agents and library modules

## The `agents()` module

A repo made by `aqt-rig new` sets up the coding agents in `modules/agents.ts` with `agents(m, { instructions, for, skills, mcp, gateway, subagents })` from `lib/agents/`, the repo's own copy of a module aqt-rig ships. Read `lib/agents/` for every option and for the files and keys each agent gets; `adapters/` there holds one file per agent.

- `for` names the agents, as `{ claude: {}, codex: { skills: { exclude: ["claude-*"] } } }`. Nothing is set up for an agent left out.
- `skills` is required. `skills: { from: "common/agents/skills" }` names the folder of the repo whose folders with a `SKILL.md` are the shared skills, and sync commits the skills there. A folder there without a `SKILL.md` is a group, and its folders with one are skills too, linked under their own names: `common/agents/skills/pstack/p3-mode` is linked as `~/.claude/skills/p3-mode`. Two skills with one name are a problem `validate` reports, and apply links no skill until one is renamed. `skills: false` links none. Some skills are the repo's own, and some are copies from another repository (see `sync.md`). `exclude` and `requires` beside `from`, and `skills` on one agent, choose among them and add none. A pattern in `only` or `exclude` matches a skill's name or its folder, so `exclude: ["pstack/*"]` leaves out a whole group; a key of `requires` is a skill's name. An editor suggests the folders for `from` and the names of their skills, also takes a folder that holds no skill yet, which needs a `.gitkeep` for git to keep it, and `validate` reports a name that is no skill there and a `from` that is no folder.
- Every `agents()` call of a profile names the same `from`, or `false`, since a machine takes its shared skills from one folder.
- Claude uses `~/.claude/skills`. Codex and OpenCode share `~/.agents/skills`. If both request links, give them the same filters and command requirements. After `aqt-rig module update agents` on an older copy, the module needs aqt-rig 0.9.0. When `validate` reports that `rig:` in `rig.yaml` allows an older release, ask the owner to raise the pin (see `sync.md`). Then preview the move with `aqt-rig apply --dry-run`. Only links Rig recorded in `~/.config/opencode/skills` are eligible for removal.
- On an agent, `skills: false` skips its request for links. It can still read skills another agent requested. `mcp: false` writes no MCP server, and leaves the ones an earlier run wrote until someone deletes them, and `settings` sets keys of its own settings file. An editor suggests Claude's and Codex's keys from their apps' schemas.
- To add an MCP server with a token, declare the token with `aqt-rig env add NAME` and ask the owner to set its value (see `values.md`). Codex on Windows cannot read a token, so a Windows profile that gives Codex a server with one fails the build: set `codex: { mcp: false }` there, or leave out the token.

## The model gateway

`gateway: { anthropic, openai, key }` sends each agent's model requests through a model gateway such as LiteLLM. It writes only the gateway's address and the key the owner gives as a secret value. It never copies, stores or moves an agent's subscription login.

- `anthropic` is the gateway's root for the Anthropic API, written without `/v1` and without a slash at the end, since rig.ts cannot change a value of the machine and OpenCode would get `//v1`. `openai` is its OpenAI address, ending in `/v1`.
- Each is a literal (`https://...`, `http://127.0.0.1...` or `http://localhost...`) or an `env.NAME`. An agent is pointed at the gateway only when the address for its API is given.
- Claude gets `env.ANTHROPIC_BASE_URL` and `env.ANTHROPIC_AUTH_TOKEN` in `~/.claude/settings.json`. Codex gets `model_provider = "gateway"` and `[model_providers.gateway]` with `experimental_bearer_token` in `~/.codex/config.toml`. OpenCode gets `providers.anthropic.settings` and `providers.openai.settings` (`baseURL` and `apiKey`) in `~/.config/opencode/opencode.json`. OpenCode 1 does not know those keys: set `for: { opencode: { format: "v1" } }`, which writes `provider.<name>.options` instead. OpenCode 1 refuses a file with a `providers` key, also an empty one, and an apply never removes the key that an earlier one wrote. Ask the owner to move what they want to keep to `provider` and to remove `providers`. Each sends the key as a bearer token, except OpenCode's anthropic provider, which sends it as `x-api-key`.
- The key goes into those files, so it works on every OS, and `diff` never shows their values. aqt-rig's own records in the state folder hold it too, in files of mode 600, since giving a value back needs it. It is nowhere else.
- Removing `gateway`, or `gateway: false` on one agent, writes no gateway keys from then on and leaves those an earlier run wrote, the key included. Ask the owner whether to delete them from the agent's file.
- Without `key`, each agent keeps its own login and only the address changes; Codex then gets `requires_openai_auth = true`.

`gateway: { url, key }` is short for a gateway that serves both APIs at one address, as CLIProxyAPI does.

To share a gateway with every machine, declare its addresses in `.env.schema` as values marked `@sensitive=false`, with the address as the value, such as `LLM_GATEWAY_URL=https://llm.example.com`, and commit the schema. Declare the key there too, and ask the owner to make `.env.schema` read it from where their shared secrets live, such as a Varlock plugin. A machine whose Varlock can read it gets the key at its next sync or apply.

### Running CLIProxyAPI on a machine of the repo

`aqt-rig module add cliproxy` copies `cliproxy(m, { key, managementKey })` into `lib/cliproxy/`. Call it in the profile of the one Linux machine that runs the proxy, with the `key` the `gateway` of `agents()` has. It listens on `127.0.0.1:8317`, so ask the owner for the TLS address in front of it, such as one of `tailscale serve`, and use that as the gateway's `url`. If a proxy runs already, leave this module out.

The owner signs in on that machine, in `~/.local/share/cliproxyapi`, with `./cli-proxy-api --config config.yaml --claude-login` or `--codex-device-login`. Before that, tell them that Anthropic's terms allow a plan's login for its own applications only. Never sign in for them, and never read or copy `~/.cli-proxy-api`, which holds their logins.

## T3 Code

`aqt-rig module add t3code` copies `t3code(m, { agents, limits })` into `lib/t3code/`. It sets which of Claude, Codex and OpenCode T3 Code offers, and connects a CLIProxyAPI's usage limits. The owner installs T3 Code.

## TurnStash

`aqt-rig module add turnstash` copies `turnstash(m, { readToken })` into `lib/turnstash/`. It installs the TurnStash CLI and sends the machine's coding sessions to the owner's server every 15 minutes. `readToken` also links the skill that lets agents search them.

When `apply.failed` lists `turnstash-sync`, run `aqt-rig apply` and read what the step says. If the machine is not connected, ask the owner to open Settings > Machines > Enrol machine in TurnStash, run `turnstash connect` at a terminal and paste the command it shows. That command holds a token, so never ask for it or run it for them.

## Library modules

A library module, such as `agents`, is used only as the repo's own copy in `lib/<module>/`, which `lib/modules.json` records. Edit the copy in place; it is the repo's code.

- `aqt-rig module list` names each module this aqt-rig ships with the function a profile calls and what it does, and in a config repo how the repo's copy stands. It changes nothing and works without a repo.
- `aqt-rig module outdated` prints each copy's state: `current`, `behind`, `edited`, `edited-and-behind` or `unknown` (see `codes.md`). It changes nothing.
- `aqt-rig module update [<module>...]` updates a copy nobody edited to the module this aqt-rig ships, and prints per profile each call the update added, changed, removed or moved, without running anything. Run it only with the owner's agreement, and show them that plan before you commit it. For an edited copy it changes nothing, prints a diff and exits 3, since only a person can merge the two.
- `aqt-rig module add <module>` copies a module into `lib/<module>`, points the imports at the copy and records it in `lib/modules.json`. It commits nothing.

When `validate` says a file imports `"aqt-rig/agents"`, which only earlier versions served, the repo has no copy yet. With the owner's agreement, run `aqt-rig module add agents`, then `aqt-rig validate` again. When add lists places it left as they were and exits 3, show the owner each `file:line`.
