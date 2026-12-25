# Add Argus to a private Rig config

Run the Rig commands below from the root of your private config repo, where `rig.yaml` lives. Run `aqt-rig --repo . module add argus` once. Rig copies the TypeScript module and its worker pins into `lib/argus/`. Put the choices for your machines in `modules/argus.ts`.

```ts
import type { Machine } from "aqt-rig";
import { argus } from "../lib/argus/index.ts";

export function worker(m: Machine) {
  argus(m, { url: "https://hub.example.org" });
}
```

Import `worker` in `rig.ts` and call `worker(m)` only in the profiles you want to monitor. Run `aqt-rig --repo . validate` and `aqt-rig --repo . apply --dry-run`. Commit `lib/argus/`, `lib/modules.json` and your profile changes. Follow [enrollment](../README.md#with-rig) on each participating machine. If Rig already reports to this Hub, use `aqt-rig --repo . apply`. Check the first heartbeat in Machines.

The worker starts with telemetry only. [The example](modules/argus.ts) adds the config repo, agent file hashes and local job definitions. Review the [permissions of a job](../README.md#submit-work-from-an-agent) before enabling any. The Hub can propose a PR for `modules/argus.ts`. Keep `lib/argus/` unchanged so `aqt-rig --repo . module update argus` can refresh it.

## What runs on a machine

- From 0.12.0, Rig owns the whole file `~/.config/argus/rig-worker.json`. The worker resolves `../aqt-rig/report.token` beside that file. Override `tokenFile` to run without Rig reports. Keep the token itself out of Git. The policy and its step environment hold public data only.
- A release build downloads the pinned worker for the current OS and architecture under `~/.local/share/argus/workers/<sha256>/`. The service step checks the digest again before running it. Its `service install` copies itself to `~/.local/share/argus/argus-worker`, with `.exe` on Windows, and the service runs that copy. Source builds without release pins expect `argus-worker` on PATH. Set `release: "path"` to choose this explicitly.
- The worker runs as your account. Linux uses systemd user services. A headless host needs a running user manager, with lingering enabled if it should run while logged out. macOS uses a LaunchAgent. Windows runs a scheduled task at sign-in. These are separate from Rig's sync timer.
- A successful policy replacement removes omitted jobs and projects. The worker reloads the file between heartbeats. A local edit can prevent replacement. Check the offers on the machine and in the Hub. Choose **Withdraw** in Machines to stop dispatch while a machine is offline or waiting for a fix.
- The default downloaded worker is Go. Check it with `~/.local/share/argus/argus-worker --config ~/.config/argus/rig-worker.json service status`. Use `check` in place of `service status` to check the config and token.

## Managed activation with the Rust worker

Put the Rust `argus-worker` from the verified Rig archive on the tool path for both manual and scheduled runs. On a participating profile use the same options as before and select it explicitly.

```ts
argus(m, { url: "https://hub.example.org", release: "path", managed: true });
```

You can also pass a `WorkerRelease` with URLs and checksums for individual Rust executables. The bundled pins name Go executables. For a managed installation, add `--managed` before `check` or `service status` in the command above.

Rig suspends new jobs before changing or removing the managed policy, even when sync defers uninstall. The service publishes a new activation only after checking the policy and the installed binary. An unresolved replacement or an outside edit can leave it suspended. Review the file, correct the declaration or the edit and run `aqt-rig apply` again. A plain worker refuses a policy with an activation marker. Keep that marker in place. Jobs already started can finish, and jobs run with the worker account's permissions.

## Upgrading an older module

Older copies write individual keys in `~/.config/argus/worker.json`. Removing a job there can leave it runnable. Withdraw the project in Machines and drain the worker. Stop the old service with the installed worker and its original config path. On each machine, upgrade Rig before updating the copy in the shared repo. Set the repo's minimum to 0.12.0, run `aqt-rig --repo . module update argus`, review the diff, validate, and preview the apply. Run a manual apply and check the new service and its offers before approving jobs again. The old file can remain on disk. A manually started worker that uses it still has its own policy.

## Updates and removal

Run `aqt-rig --repo . module update argus` with a newer Rig release. Review and commit the changed pins. Each release embeds its version in the worker, so updating the bundled pins replaces the worker even if its source is unchanged.

To update the worker independently, save the release's `argus-release.ts` in `modules/`. Inspect the URLs and hashes before committing the file. Import `{ release }` from `"./argus-release.ts"` in your wrapper and pass `release` to `argus(m, { url, release })`. The next apply downloads a separate file.

An upgrade does not wait for jobs. The apply copies the new worker over the installed one and leaves a running service alone. On Linux and macOS the running worker sees that its file changed. It stops claiming jobs, finishes the ones it has and exits, and systemd or launchd starts the new file a few seconds later. A release that changes the unit or the LaunchAgent itself restarts the service instead, which cancels running jobs. Windows cannot replace a running executable, so there an upgrade stops the scheduled task, which cancels running jobs, and starts it again with the new file. A failed install fails the step, and the next apply tries again. A failed first install removes the registration it created. On Windows the task can stay stopped until then.

To remove the worker, remove the profile call and run `aqt-rig --repo . apply` on the machine. Unattended sync can give back the config first. It leaves service removal pending as `undo-waiting`. A manual apply runs the installed worker to unregister the service, so removal works even after a failed upgrade or a deleted download. A failed uninstall stays pending for the next manual apply. The installed worker, the cached downloads and the report token stay in place. Revoke the machine in **Settings** only when you also want its reports to stop.

## Other services

[The sample profiles](rig.ts) use [fleet.ts](modules/fleet.ts) to combine the worker with [Turnstash](modules/turnstash.ts) and an optional [gateway](modules/gateway.ts). Copy only the modules you call and their imports.

### Connect Turnstash

Install Turnstash on each machine whose coding sessions you want to collect. Review which providers and transcript directories the collector will read before scheduling sync. For a new enrollment, create a machine in Turnstash Settings and use its generated `turnstash connect` command locally. Existing installations keep their current connection. Check `turnstash status` before enabling `turnstash(m, { everyMinutes: 15 })`.

The module checks the runner, timer and interval. If the check fails, it requires a connected CLI before calling `turnstash schedule install`. Opting in lets the module replace a different schedule. Removing the step lets Rig undo a schedule it installed. The connection and archive stay in place. If you move Bun or change provider paths, reinstall the schedule with Turnstash to refresh its saved environment.

On the server, supply a separate Turnstash API token with **read** scope in `turnstash.tokenFile`. Copy the machine UUID from **Models › Tokens**, grouped by **Machines**, into that worker's `turnstashId`. A public per-machine variable declared in your config schema can supply the ID to `argus`. The worker never reads the Turnstash credential file. The hub uses the explicit ID to show last contact and match the machine to its collector version.

### Try one Codex session

Use the [optional gateway](../observer/README.md) on the same host, or set a trusted HTTPS Responses URL ending in `/v1` and choose a model listed in **Models › Router**. The [Codex profile](https://developers.openai.com/codex/config-advanced/) uses a separate file for Codex CLI 0.134.0 and later. Supply `RIG_HUB_ROUTER_KEY` through your local secret manager for this session. Use the gateway's client key. The upstream provider key stays in the gateway.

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
