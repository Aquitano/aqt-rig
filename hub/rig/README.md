# Add a service to your private Rig config

A Rig module is a TypeScript function that takes a `Machine`. The private config repository owns the function and chooses which profiles call it. Adding one needs no change to the `aqt-rig` executable or the default config that other people receive.

## Select the profiles

1. Copy the files you want from [modules](modules/) into the `modules` folder of your config repo. [fleet.ts](modules/fleet.ts) combines all three services, so copy its imports too if you use it.
2. Adapt the addresses, local checkouts, slots and job names. Start with one machine. Import the function in the existing `rig.ts` and call it in the chosen profile. [rig.ts](rig.ts) here shows possible profiles for Linux, macOS and Windows. Keep your normal defaults and existing agent setup.
3. Run `aqt-rig validate` and `aqt-rig apply --dry-run` in the config checkout. Inspect the proposed files and commands. Run `aqt-rig apply` when the preview matches what you intend to change.
4. Once these files exist on your config repo's default branch, open **Agents**, **Configs** and select `modules/fleet.ts`. A proposed change goes through a Git diff and an explicit PR approval. Merge in GitHub and check the rollout on each machine. Restart an already running worker after its JSON changes.

## Choose only what you need

| Function | What it manages | What stays local |
| --- | --- | --- |
| [forge](modules/forge.ts) | Worker JSON with slots, disk reserve, agent paths and named tasks. Omitting `projects` gives a new machine collection only. | The worker credential, local Git checkouts and the worker process. |
| [turnstash](modules/turnstash.ts) | A recurring sync through Turnstash's own scheduler on an enrolled machine. | The Turnstash CLI, identity, token, provider choices and archive state. |
| [gateway](modules/gateway.ts) | A dedicated `~/.codex/rig-hub.config.toml` for the proxy. | Your usual config, existing logins and the client key supplied to that session. |

### Connect Forge and Turnstash

Save the [worker token](../README.md#enroll-a-worker) as `~/.config/rig-hub/worker.token` and keep it out of Git. Rig writes `~/.config/rig-hub/worker.json`. Run the downloaded CLI with that config.

```sh
node rig-hub.cjs --config ~/.config/rig-hub/worker.json worker
```

Install Turnstash on each machine whose coding sessions you want to collect. Review which providers and transcript directories the collector will read before scheduling sync. For a new enrollment, create a machine in Turnstash Settings and use its generated `turnstash connect` command locally. Existing installations keep their current connection. Check `turnstash status` before enabling `turnstash(m, { everyMinutes: 15 })`.

The module checks the runner, timer and interval. If the check fails, it requires a connected CLI before calling `turnstash schedule install`. Opting in lets the module replace a different schedule. Removing the step lets Rig undo a schedule it installed. The connection and archive stay in place. If you move Bun or change provider paths, reinstall the schedule with Turnstash to refresh its saved environment.

On the server, supply a separate Turnstash API token with **read** scope in `turnstash.tokenFile`. Copy the machine UUID from **Tokens**, **Machines** into that worker's `turnstashId`. A public per-machine variable declared in your config schema can supply the ID to `forge`. The worker never reads the Turnstash credential file. The hub uses the explicit ID to show last contact and match the machine to its collector version.

### Try one Codex session

Use the [optional gateway](../observer/README.md) on the same host, or set a trusted HTTPS Responses URL ending in `/v1` and choose a model listed in Router. The [Codex profile](https://developers.openai.com/codex/config-advanced/) uses a separate file for Codex CLI 0.134.0 and later. Supply `RIG_HUB_ROUTER_KEY` through your local secret manager for this session. Use the gateway's client key. The upstream provider key stays in the gateway.

```sh
codex --profile rig-hub
```

The regular `codex` command keeps the default provider. Choose the pilot explicitly each time you want to use it.

### Add another tool

For example, to give a local tool a different concurrency limit on a laptop, put this function in `modules/queue.ts`. Import it from `rig.ts` and call `queue(m)` in the profiles that use it.

```ts
import type { Machine } from "aqt-rig";

export function queue(m: Machine) {
  m.json("~/.config/queue/settings.json", { concurrency: m.os === "mac" ? 1 : 3 });
}
```

Use `m.step` for an installation that has a check, a command and an optional undo. For code that reacts after sync, apply or upgrade, Rig can run a committed `extensions/<name>/index.ts` using `readEvent()`. Keep a continuous process like the worker separate. The hub only edits explicitly listed config files, so your new module stays outside the web editor until you choose to expose it.
