# Rig Hub

Rig Hub puts rig reports, machine readings and jobs in one dashboard. One Node process owns the SQLite database. Each Linux, macOS or Windows worker makes outbound requests to that process. The hub never needs a login on a worker.

## Try it locally

Use Node 26 and Git. The source build also uses Bun 1.4.5. Run these commands from the repository root.

```sh
cd examples/hub
mise exec -- bun install --frozen-lockfile --ignore-scripts
mise exec -- bun run build
mise exec -- node dist/trial.mjs
```

If the bundles already exist, only the last command is needed. The trial binds a random loopback port and prints its URL. It uses a temporary repository, an in-memory database and one real local worker. Keep the terminal open.

1. Open the printed Forge URL. Once `local-trial` appears, choose **Send job** and **Queue job**. The clean commit prints `From the commit`.
2. Run the exact CLI command printed by the trial in a second terminal. The test should print `From the uncommitted patch`. Open the new job in Forge to compare the revision, patch size, log and exit code.
3. Choose **Sample fleet** in the hub menu for two Linux servers, two MacBooks and a Windows desktop. Try a simulated job or edit **Agents**, **Instructions** and download the reviewed patch. The sample never calls the API. You can also open `dist/index.html` directly.
4. Stop the trial with Ctrl+C. This removes its temporary files. Use the persistent service below for real client tokens.

To run the example's type check, build and tests, use `mise exec -- bun run check` in this folder. To run rig's own checks, use `mise run check` at the repository root.

## Try CLIProxyAPI without an account

From `examples/hub` in the checkout, run the following command with Docker Compose.

```sh
docker compose -f compose.pilot.yaml up --build
```

Open [Router on the local pilot](http://127.0.0.1:8788/#router). The first build downloads the pinned CLIProxyAPI 8.1.23 release and checks its SHA-256. The Linux image supports amd64 and arm64. The pilot runs a real proxy with the Rig Hub observer and a simulated provider inside one container. Only the dashboard port is published to the host, on loopback. It uses no existing login or provider key.

Expect three calls. A Responses request and a streamed Chat Completions request succeed. A third request deliberately returns HTTP 400. Choose **Failed** to inspect it. Choose **Run pilot again** to repeat the sequence. The chart fills as calls arrive. The times measure this local test provider. Stop with Ctrl+C. The pilot keeps its data in memory and its temporary config in a RAM-backed folder.

For a real account, follow [the observer guide](observer/README.md) and [the opt-in Rig modules](rig/README.md). The regular hub image contains neither the proxy nor a model provider.

## Start a persistent hub

Run `node dist/server.mjs` from this folder. Open [the local hub](http://127.0.0.1:8787). The default operator interface trusts local access and binds to IPv4 loopback. Use it on a machine where you trust the other local users. Set `HUB_DATA` to choose the database directory (default `./data`), `PORT` to change the port and `HUB_SETTINGS` to point to a JSON settings file.

The live view starts empty. The sample at `/demo` uses the same frontend with separate in-memory data. The header shows which mode is active.

### Docker behind your existing access proxy

1. Create a private `settings` directory here. Put a new random shared secret in `settings/proxy.secret`. Use the same value in the authenticated proxy's header configuration. Create `settings/settings.json` containing `{}` to start without integrations. Add sections from [the settings example](settings.example.json) as needed. Ensure the container's `node` user (UID 1000) can read these files.
2. Run `docker compose up --build` from `examples/hub`. Compose publishes only `127.0.0.1:8787` on the Docker host. It mounts the settings read-only and stores the database in the `hub-data` volume. The health endpoint is `/healthz`.
3. Route a dedicated HTTPS origin to the hub. Set the following policies in your SSO or private access proxy. Strip any incoming `X-Rig-Hub-Proxy` before adding your own header. Keep the backend port private.

| Request | Proxy policy |
| --- | --- |
| Browser pages, downloads and operator API calls | Authenticate the operator and inject `X-Rig-Hub-Proxy` with the shared secret. Preserve the browser's `X-Rig-Hub` header. |
| `POST /api/report` and `POST /api/worker/*` | Forward the worker's `Authorization: Bearer …` unchanged. No interactive sign-in or redirects. |
| `POST /api/router/observe` | Only when the observer is enabled, forward its dedicated bearer token unchanged. Keep all other Router endpoints behind operator access. |
| `/api/offers` and `/api/jobs` including job subpaths | Forward submitter bearer requests without an interactive sign-in. Send browser requests through the operator policy. |
| `GET /healthz` | Returns only `ok`. |

Setting `HUB_PROXY_SECRET_FILE` makes the service listen on all container interfaces and require the proxy header on operator routes. Keep the database on one service instance. It stores reports, file paths, job output and queued patches. Protect the volume and its backups accordingly.

## Enroll a worker

Choose **Connect machine** on Overview or **Connect client** in Maintenance. Pick **Worker** and enter a unique ID. Use the same ID as the machine's rig report. Download `worker.token`, `worker.json` and `rig-hub.cjs` together to a private folder on that machine. The hub shows the download once and stores a hash. Restrict token files to the account running the client.

```sh
node rig-hub.cjs --config worker.json worker
```

A fresh worker sends telemetry only. Edit its JSON and restart the process to add named jobs and file inventory. [The worker example](worker.example.json) shows Go tests, a compilation check, a build and three agent profiles. Remove unused entries. Each command is an argument array. Use native executables on Windows or put the interpreter first. Relative paths resolve from the client JSON. `~/` means the current user's home.

| Setting | Meaning |
| --- | --- |
| `url` | The root origin the machine can reach. Use HTTPS beyond localhost. |
| `slots`, `reserveGiB` | Maximum parallel jobs and minimum free space. Defaults are one job and 10 GiB. |
| `volume` | A path on the filesystem to measure. Defaults to the home folder. Pick the volume holding the worker's temporary worktrees for disk protection. |
| `onBattery` | Set to `true` to accept jobs while on battery. The default pauses new work when battery use is detected. |
| `configRepo` | Optional local config checkout. The collector reports its Git HEAD for rollout tracking. |
| `turnstashId` | Optional Turnstash machine UUID from **Tokens**, **Machines**. The worker reports this ID so Machines can show when Turnstash last heard from it. |
| `agents` | Instruction files and skill directories to compare by Git blob hash. The collector sends names and hashes only. |
| `projects` | A local Git checkout and named commands per project. `fetch: true` allows a missing commit to be fetched from that checkout's `origin`. Fetching defaults to off. |

The collector reports roughly every five seconds and scans jobs and agent files once a minute. It reports CPU, memory, one volume, network and host disk rates, and available GPU, fan, battery and temperature readings. Unsupported readings show N/A. Each machine has a single revocable worker token. Reserve it in Machines to let current jobs drain. Revoke a lost token in Maintenance before issuing a replacement.

For rig reports, use these flags on the machine's next normal `aqt-rig init`. The command also applies the config and normally enables its timer. Keep your usual profile, repo and timer flags.

```sh
aqt-rig init --id macbook-pro --report-url https://hub.example.org/api/report --report-token-file worker.token
```

The hub validates [the rig report schema](../../docs/report.schema.json), accepts successful reports and collection errors, and keeps 96 events per ID. An operator can inspect the latest report in Machines. See [the report contract](../../docs/spec.md#report) for the sender's behavior.

## Submit work from an agent

Use a separate **Submitter** token. Save its JSON and token in a private folder. The CLI accepts `--config` and `RIG_HUB_CONFIG` and defaults to `~/.config/rig-hub/client.json`. The hub menu offers the [agent skill](skills/rig-hub/SKILL.md) as a download. Install it as `rig-hub/SKILL.md` in a skill directory your agent reads.

```sh
node rig-hub.cjs -c submitter.json offers --json
node rig-hub.cjs -c submitter.json run aqt-rig test --repo /path/to/aqt-rig --dry-run --json
node rig-hub.cjs -c submitter.json run aqt-rig test --repo /path/to/aqt-rig --wait --json
node rig-hub.cjs -c submitter.json status <job-id> --json
node rig-hub.cjs -c submitter.json watch <job-id> --json
node rig-hub.cjs -c submitter.json cancel <job-id> --json
```

**Only grant submitter access to trusted agents.** A named job can execute code in its input, including a submitted patch. A detached worktree isolates checkout changes. The command still runs with the worker account's OS permissions. Use a dedicated low-privilege account or disposable machine for builds. Exclude secrets from the checkout, tracked changes and command output.

- The web form submits a clean advertised commit. The CLI includes the working tree's net tracked changes against HEAD, including staged and binary edits. Use `--include path/to/new-file` for specific non-ignored untracked files. Resolve conflicts first. The patch limit is 4 MiB.
- Each worker needs the exact commit locally or fetchable from its origin. An unpushed commit available only on the submitter cannot run elsewhere. Install the project toolchain on the worker. The worktree starts without ignored directories such as `node_modules`. Make any dependency preparation part of the named job. If `q` is available the worker uses it to queue the command.
- Forge matches project and job name. It prefers the requested revision, then spreads jobs by occupied slot fraction and CPU load. Use `--pin ID` to wait for a particular worker. Full, reserved, low-disk or offline workers stop receiving jobs. A worker is offline after 45 seconds. A job whose worker stops renewing its 90-second lease becomes **lost**. Check it before resubmitting.
- Omit `--wait` to get the job ID immediately. Without `--json`, `watch` and `--wait` stream output. With `--json` they print a single result and return the job's exit code on completion. Cancellations, lost jobs and timeouts return a nonzero code.
- The worker removes the worktree and any build products on completion. The hub retains up to 524,288 characters of output per job. It removes finished jobs older than 14 days when a worker finishes a job.

## Connect the data sources

Each section in [settings.example.json](settings.example.json) is optional. Paths are read on the service host. Docker mounts `./settings` at `/run/hub`. Restart the service after changing settings. Use a separate one-line token file for each integration.

| Page | Source and behavior |
| --- | --- |
| Router | The hub checks CLIProxyAPI's `/v1/models` every 30 seconds. Set `panel` for a management link. The [optional observer](observer/README.md) adds call outcomes, streaming and request latency, cache reads and provider and model breakdowns. Catalog checks alone cannot tell whether inference succeeds. |
| Tokens | Turnstash's `/api/stats` supplies 24-hour usage, projects, models, machine summaries, API estimates and subscription costs in their original currencies. `/api/stats/daily` supplies daily totals. Use an API token with the read scope from Turnstash Settings. Set `timeZone` to an IANA name for the daily chart. It defaults to UTC. |
| Traces | The latest 50 Turnstash conversations supply project, branch, machines and usage. Opening a session requests `/api/conversations/:id/timeline` in pages of 50 events. The hub keeps timestamps, model changes, tool names, results and cost. It discards titles and never requests transcript bodies. Open the original session in Turnstash for its text. |
| Agents | A GitHub config repo supplies the comparison baseline and review branches. Grant the integration repository access to read and write contents and pull requests. The operator must explicitly approve the diff before the service creates a branch and PR. |

An observed call links to a recent Turnstash session only when the agent family and session UUID match. A match can appear on the next refresh after Turnstash syncs. Some clients omit this ID. Unmatched calls stay visible in Router. Router counts individual model executions, including retries. Tokens and Traces always use Turnstash for usage and costs, so the hub never adds those counts together.

Agents edits existing regular files in the config repo. Supported paths include `common/agents/AGENTS.md`, `common/agents/skills/<name>/SKILL.md`, `common/agents/agent/*.md`, `modules/agents.ts`, `machines.yaml`, the four [optional fleet modules](rig/README.md) and the agent settings listed in [the GitHub adapter](server/github.ts). Drafts live in the tab. When the base revision changes, download your patch and review the new baseline before proposing the edit again.

Merge through GitHub. While Agents is open, it refreshes the baseline and the last ten hub PRs every minute. A machine counts as **Applied** after a successful rig apply at the merge or a descendant. **Checked out** means only the checkout includes the revision. **Pending** means the observed revision is earlier or divergent. **Unknown** means there is no usable report or ancestry check. Use the inventory for file-level evidence. A profile can exclude a skill even when its machine has applied the merge.
