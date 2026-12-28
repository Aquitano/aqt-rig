# Argus

Argus is the optional dashboard for aqt-rig. It shows rig reports, machine readings and jobs. The hub runs as one Node process with a SQLite database. Each Linux, macOS or Windows worker makes outbound requests to that process. The hub never needs a login on a worker.

The standalone `argus-worker-<os>_<arch>` downloads contain the Rust worker. It uses the existing [HTTP protocol](protocol.md). The Node CLI, `rig-hub.cjs`, queues, follows and cancels jobs.

## Try it locally

Use Node 26, Git and Bun 1.4.5. Run these commands from the folder containing this README. Copy the entire `hub/` directory into your own repository or unpack `argus-source.tar.gz` from a release. It includes the report schema, TypeScript definitions and Docker build context. CI checks that the files in `src/contract/` match Rig's report schema and TypeScript definitions.

The trial runs the Rust worker. Build `target/release/argus-worker` from the repository root with `mise exec -- cargo build --release --locked -p argus-worker`, or download the release asset for your machine as described in [Without Rig](#without-rig). Set `ARGUS_WORKER` to its path, or put it on your PATH as `argus-worker`.

```sh
bun install --frozen-lockfile --ignore-scripts
bun run build
ARGUS_WORKER=<path> node dist/trial.mjs
```

If the bundles already exist, only the last command is needed. The trial binds a random loopback port and prints its URL. It uses a temporary repository, an in-memory database and one real local worker. Keep the terminal open.

1. Open the printed Forge URL. Once Forge shows **1 job offered**, choose **Send job** and **Queue job**. The clean commit prints `From the commit`.
2. Run the exact CLI command printed by the trial in a second terminal. The test should print `From the uncommitted patch`. Open the new job in Forge to compare the revision, patch size, log and exit code.
3. Stop the trial with Ctrl+C. This removes its temporary files. Use the persistent service below for real client tokens.

In this folder, `bun run lint` runs Oxlint with the `@nkzw/oxlint-config` preset. `bun run check` runs the type check, lint, build, size report and tests.

## Try CLIProxyAPI without an account

From `hub` in the checkout, run the following command with Docker Compose.

```sh
docker compose -f compose.pilot.yaml up --build
```

Open [Router on the local pilot](http://127.0.0.1:8788/#/models/router). The first build downloads the pinned CLIProxyAPI 8.1.23 release and checks its SHA-256. The Linux image supports amd64 and arm64. The pilot runs a real proxy with the Argus observer and a simulated provider inside one container. Only the dashboard port is published to the host, on loopback. It uses no existing login or provider key.

Expect three calls. A Responses request and a streamed Chat Completions request succeed. A third request deliberately returns HTTP 400. Choose **Failed** to inspect it. Choose **Run pilot again** to repeat the sequence. The chart fills as calls arrive. The times measure this local test provider. Stop with Ctrl+C. The pilot keeps its data in memory and its temporary config in a RAM-backed folder.

For a real account, follow [the observer guide](observer/README.md) and [the opt-in Rig modules](rig/README.md). The regular hub image contains neither the proxy nor a model provider.

## Start a persistent hub

Run `node dist/server.mjs` from this folder. Open [the local hub](http://127.0.0.1:8787). The default operator interface trusts local access and binds to IPv4 loopback. Use it on a machine where you trust the other local users. The dashboard sends `X-Rig-Hub: operator` with every API request, and the hub refuses an operator API request without it, so another web page open in the same browser cannot call the API. Set `HUB_DATA` to choose the database directory (default `./data`), `PORT` to change the port and `HUB_SETTINGS` to point to a JSON settings file.

Without `HUB_PROXY_SECRET_FILE`, never put the hub behind a reverse proxy. A proxy on the same machine reaches the hub from loopback, so everyone who can reach the proxy would get the operator interface. The hub refuses an operator request that carries `Forwarded`, `Via`, `X-Real-IP` or any `X-Forwarded-` header, or an `Origin` or `Referer` from another host. This catches common proxies but not every one: a proxy that adds none of these headers still gets through. For access from other machines, follow [the access proxy setup](#docker-behind-your-existing-access-proxy).

The view starts empty.

### Docker behind your existing access proxy

One server runs the Hub. Download `argus-compose.yaml` and `argus-checksums.txt` from the same [release](https://github.com/Aquitano/aqt-rig/releases) into a new directory. You need Docker Compose on that server. The Compose file pulls `ghcr.io/aquitano/argus` for Linux on amd64 or arm64, tagged with the exact release tag, for example `v0.7.0` or `argus-v0.7.1`.

Before announcing the first release, the maintainer must [make the `argus` package public](https://docs.github.com/en/packages/learn-github-packages/configuring-a-packages-access-control-and-visibility). GitHub creates new packages as private. On a clean host without registry credentials, run `docker compose -f argus-compose.yaml pull` against the published file and confirm the pull succeeds.

For a fresh Linux installation, create the settings in that directory.

```sh
sha256sum --check --ignore-missing argus-checksums.txt && mv argus-compose.yaml compose.yaml
umask 077
mkdir settings
openssl rand -hex 32 > settings/proxy.secret
printf '{}\n' > settings/settings.json
```

The container runs as UID 1000. If your account has another UID, grant UID 1000 read access to both files and search access to the settings directory before starting the Hub. On a fresh install as root with standard Docker UID mapping, run `chown 1000:1000 settings settings/proxy.secret settings/settings.json`.

```sh
docker compose -f compose.yaml up -d --wait
curl -fsS http://127.0.0.1:8787/healthz
```

Expect `ok`. Compose binds only to `127.0.0.1:8787`, mounts settings read-only and stores SQLite in the `hub-data` volume. Add integrations from [the settings example](settings.example.json) as needed. To build locally instead, use the source checkout's `hub/compose.yaml` with the same settings and run `docker compose up -d --build --wait` there.

Before upgrading, back up SQLite. Download the new Compose file and its checksums into an empty directory and verify them as above. Stop if verification fails. Keep the existing project directory, project name, settings and proxy secret. Changing the project name selects a different database volume.

For an unmodified setup, replace the existing `compose.yaml` with the verified file. If you have local changes, compare both files and keep your overrides. When switching from a source build, replace the service's `build:` section with the release's `image:` line.

Run `docker compose up -d --wait` in the original project directory, then check `/healthz`.

Route a dedicated HTTPS origin to the hub. Configure your access proxy with the value from `settings/proxy.secret`. Strip any incoming `X-Rig-Hub-Proxy` before adding your own header. Keep the backend port private.

| Request | Proxy policy |
| --- | --- |
| Browser pages, downloads and operator API calls | Authenticate the operator and inject `X-Rig-Hub-Proxy` with the shared secret. Preserve the browser's `X-Rig-Hub` header. |
| `POST /api/worker/*` | Forward the worker's `Authorization: Bearer …` unchanged. No interactive sign-in or redirects. |
| `/api/submit/*` | Forward the submitter's `Authorization: Bearer …` unchanged. No interactive sign-in or redirects. |
| `POST /api/router/observe` | Only when the observer is enabled, forward its dedicated bearer token unchanged. Keep all other Router endpoints behind operator access. |
| `GET /healthz` | Returns only `ok`. |

Setting `HUB_PROXY_SECRET_FILE` makes the service listen on all container interfaces and require the proxy header on operator routes. Keep the database on one service instance. It stores reports, file paths, job output and queued patches. Protect the volume and its backups accordingly. A power cut can lose the last readings and the newest output of a running job, never a finished job, a token, an approval or a submission. It can also lose the lease renewals of a running job. If the lease the hub kept has run out by the time it is back, the next heartbeat ends that job as **lost**.

## Enroll a worker

Open **Settings** and choose **Connect machine**, or choose **Connect machine** under **Machines**. Pick **Machine** and enter the **Machine ID**. It must equal the machine's Rig ID, which is `machine.id` in `aqt-rig status --json`. An ID has 1 to 64 letters, digits, dots, underscores or hyphens. The hub shows this ID as the machine's name. It never renames a machine and never matches by hostname. Save `worker.token` in a private folder on that machine. The hub shows the token once and stores its hash.

### With Rig

With Rig 0.12.0 or later, run `aqt-rig --repo . module add argus` from the root of your private config repo (the directory with `rig.yaml`). Import `argus` from `"./lib/argus/index.ts"` in `rig.ts` and call `argus(m, { url: "https://hub.example.org" })` inside the profiles that should send telemetry. Commit the module and profile. [The module guide](rig/README.md) covers jobs, managed activation, migration from an older copy and removal.

On the machine, add the following flags to your normal setup command. Keep your usual Git URL, profile and timer options. Replace the ID and address with the ones from Connect.

```sh
aqt-rig init --id macbook-pro --report-url https://hub.example.org/api/worker/report --report-token-file worker.token
```

Rig stores the token before it applies the profile. The worker uses that same file. Node and Bun are unnecessary on a worker unless a named job needs them.

### Without Rig

Choose **Manual** and download `worker.json` beside `worker.token`. For a remote machine, set `url` to a reachable HTTPS origin. Download the matching `argus-worker-<os>_<arch>` release asset, check it against `argus-checksums.txt`, and put it on your PATH as `argus-worker` (with `.exe` on Windows). On Linux and macOS give the file execute permission.

```sh
argus-worker --config worker.json check
argus-worker --config worker.json run
```

To run at login, stop the foreground process and use `argus-worker --config worker.json service install`. It copies the executable to `~/.local/share/argus/argus-worker`, with `.exe` on Windows, and registers that copy as the user service `argus-worker`: a systemd user unit on Linux, a LaunchAgent on macOS and a scheduled task on Windows. Keep the config at a stable path. To upgrade, run `service install` from the new executable. Use `service status` or `service uninstall` with the same config path. Uninstall leaves the installed copy in place. A user account runs one worker service, and a machine ID belongs to one worker.

### Icon and color

Each machine gets a badge, which is one of 10 icons in one of 10 colors. The hub derives the pair from a hash of the ID, so the same ID always gets the same badge. There are 100 pairs, so two machines can share one. With 12 machines the odds of a shared pair are about even.

The badge appears next to **Machine ID** as soon as the ID is valid. Open **Icon and color** to choose another pair before you create the token. Later, open the machine and choose **Change icon and color**. **Reset to Auto** returns to the derived pair. The hub stores a chosen pair with the machine, so every browser shows it. The ID stays the same. A submitter has no badge.

### What a worker sends

A worker token authorizes three kinds of data. They arrive separately, and a machine can send any subset.

| Data | Sender | Timing |
| --- | --- | --- |
| Heartbeat | Worker | Every five seconds. It carries the readings, the slot count, the IDs of running jobs and the advertised jobs. The hub shows a worker as offline 45 seconds after the last one. |
| Advertised jobs | Worker | The worker scans each checkout's HEAD once a minute. It sends the list inside the heartbeat. It skips a project whose HEAD it cannot read and logs the reason. |
| Rig report | `aqt-rig` | After init, sync, apply and upgrade, once the machine has the report flags below. The worker process plays no part in it. |

A submitter token belongs to a CLI or an agent and not to a machine. It can list advertised jobs and queue, read and cancel jobs. It cannot send heartbeats or reports, and a worker token cannot queue jobs. The hub accepts a worker token only under `/api/worker/` and a submitter token only under `/api/submit/`.

### Worker settings

A fresh worker sends telemetry only. The worker reloads its JSON. For a managed worker, edit the module call and apply it. [The worker example](worker.example.json) shows Cargo tests, a compilation check, a build and three agent profiles. Remove unused entries. Each command is an argument array. To queue a job behind other work on the machine, put the queue program first, for example `["q", "cargo", "test", "--workspace", "--locked"]`. Use native executables on Windows or put the interpreter first. Relative paths resolve from the worker JSON. `~/` means the current user's home. Use `argus-worker --config worker.json check` to catch an unknown setting or a missing token before starting. One worker advertises at most 256 jobs across all projects.

| Setting | Meaning |
| --- | --- |
| `url` | The root origin the machine can reach. Use HTTPS beyond localhost. |
| `tokenFile` | The private worker token file. A relative path starts beside the JSON. |
| `slots`, `reserveGiB` | Maximum parallel jobs and minimum free space. Defaults are one job and 10 GiB. |
| `volume` | A folder on the filesystem whose free space `reserveGiB` protects. Defaults to the home folder. The worker keeps its job folders in `.argus-jobs` inside it, so the worker account must be able to write there. The worker checks that it can create a folder there when it starts, when its JSON changes and once a minute. While the folder is missing or the worker cannot write there, the worker logs the error, offers no job and claims none. When it can still measure the volume, its heartbeat withdraws the offers it sent before, also while it runs no job. |
| `onBattery` | Set to `true` to accept jobs while on battery. The default pauses new work when battery use is detected. |
| `configRepo` | Optional local config checkout. The worker reports its Git HEAD for rollout tracking. |
| `turnstashId` | Optional Turnstash machine UUID from **Models › Tokens**, grouped by **Machines**. The worker reports this ID so Machines can show when Turnstash last heard from it. |
| `agents` | Instruction files and skill directories to compare by Git blob hash. The worker sends names and hashes only. |
| `projects` | A local Git checkout and named commands per project. `fetch: true` allows a missing commit to be fetched from that checkout's `origin`. Fetching defaults to off. |

Each heartbeat reports CPU, memory, one volume, network and host disk rates, and available GPU, fan, battery and temperature readings. On Debian and Ubuntu it also says when an installed update waits for a reboot. Unsupported readings show a dash. Each machine has a single revocable worker token. Reserve it in Machines to let current jobs drain. Revoke a lost token in **Settings** before issuing a replacement. Revoking takes effect at once, also for a request that is still arriving. It cancels the queued jobs pinned to that worker.

### Approve a worker's projects

The hub gives a worker jobs only for the projects the operator approved for that worker. Holding one worker token is not enough to take another project's jobs and their patches. When a worker first offers a project, Machines shows it in the worker's details as waiting for approval, with its job names. Choose **Approve** to let the worker take that project's jobs, or **Withdraw** to stop new ones. Withdrawing cancels the queued jobs of that project pinned to the worker. A job the worker already started and acknowledged finishes. A job it claimed but had not yet acknowledged, which still holds its patch, becomes **lost** with the error that the project is not approved: the hub does not send it or its patch again, and if the worker did start it, its next heartbeat stops it. Check such a job before resubmitting. A hub upgraded from before approvals ends such a job the same way when its worker asks for it again. Until you approve it, a submitter does not see the offer and cannot queue a job for it. Approval covers a whole project, every job in it included. Revoking a worker drops its approvals, and enrolling the same ID again starts with none.

To send reports alone, use the same [init flags](#with-rig) and omit the module. Re-enrolling the same worker ID preserves its report history. Pass the new token file to `init` again. Update the file used by any manually configured worker too.

### When a worker is online but its Rig report is missing

A heartbeat tells Argus the worker is running. Rig reports are optional and arrive separately. Open **Machines** and select the worker to see its last heartbeat, its last accepted report and any later rejection.

- **No report yet.** If you enabled reports, check the URL, the worker token and the last Rig command's output. Argus cannot attribute a request that never reached it or failed authentication.
- **Report rejected.** Compare `machine.id` in `aqt-rig status --json` with the worker ID. For a schema mismatch, check `aqt-rig --version`. If Rig sends a newer schema, update Argus. If Argus now reads a previously rejected schema, check for a fresh report after the next normal `sync` or `apply`.
- **Rig 0.5.0 sends schema 7.** This Argus build reads schema 8. Follow the [Rig 0.6.0 upgrade steps](https://github.com/Aquitano/aqt-rig/blob/main/docs/releases/v0.6.0.md#upgrading-from-050). A timer stores the binary path, which can change during an upgrade. Only on machines with scheduled sync, run `aqt-rig timer off` before upgrading and `aqt-rig timer on` with the new binary afterward.
- **Collection failed.** Argus accepted the report, but Rig could not collect the machine's status. Run `aqt-rig status --json` on that machine to investigate.
- **Reports only.** The machine sends Rig reports and has never run a worker. Argus shows no heartbeat for it and leaves it out of the online count.
- **Overdue.** Argus warns after three sync intervals, or after three days for a machine that sends reports only, since a PC or laptop is off at night and over a weekend. It does so when the timer is on or outdated. If the timer state is unknown, Argus checks whether the latest report came from a scheduled run. With the timer off, the last accepted report keeps its age and never goes overdue.

Neither `status` nor a dry run sends a report. The next accepted report from a normal `init`, `apply`, `sync` or `upgrade` clears the rejection. Argus keeps the latest rejection separate from the 96 accepted events per machine. See the [report schema](src/contract/report.schema.json) and [sender behavior](https://github.com/Aquitano/aqt-rig/blob/main/docs/spec.md#report).

## Submit work from an agent

Use a separate **CLI** token, made with **New token** under **Settings › CLI**. Save its JSON and token in a private folder. The CLI accepts `--config` and `RIG_HUB_CONFIG` and defaults to `~/.config/rig-hub/client.json`. The same page has the CLI and the [agent skill](skills/rig-hub/SKILL.md). Install it as `rig-hub/SKILL.md` in a skill directory your agent reads.

```sh
node rig-hub.cjs -c submitter.json offers --json
node rig-hub.cjs -c submitter.json run aqt-rig test --repo /path/to/aqt-rig --dry-run --json
node rig-hub.cjs -c submitter.json run aqt-rig test --repo /path/to/aqt-rig --wait --json
node rig-hub.cjs -c submitter.json status <job-id> --json
node rig-hub.cjs -c submitter.json watch <job-id> --json
node rig-hub.cjs -c submitter.json cancel <job-id> --json
```

**Only grant submitter access to trusted agents.** A named job can execute code in its input, including a submitted patch. Each job runs in a temporary clone of the project, so its checkout changes, Git config and refs stay out of the repository. The command still runs with the worker account's OS permissions. When a job ends, however it ends, the worker ends every process its command started, through the process group on Linux and macOS and a job object on Windows. On Linux and macOS a process that leaves its process group, for example with `setsid`, keeps running, since only a sandbox could stop that. Use a dedicated low-privilege account or disposable machine for builds. Exclude secrets from the checkout, tracked changes and command output.

- The web form submits a clean advertised commit. The CLI includes the working tree's net tracked changes against HEAD, including staged and binary edits. Use `--include path/to/new-file` for specific non-ignored untracked files. Resolve conflicts first. The patch limit is 4 MiB.
- Each worker needs the exact commit locally or fetchable from its origin. An unpushed commit available only on the submitter cannot run elsewhere. Install the project toolchain on the worker. The worker makes the clone with `git clone --shared --no-checkout` and an empty template folder, then checks the commit out detached without recursing into submodules. The clone borrows the repository's objects, so a commit the repository holds without a branch or tag still checks out, and it starts without ignored directories such as `node_modules`. Git keeps such a commit for two weeks by default, longer than any job runs, so avoid `git gc --prune=now` in the repository while a job runs on one. The clone has no hooks and does not read the repository's own `.git/config`. Its `origin` has the URL of the repository's `origin`, with a relative path made absolute against the repository, so a fetch or a relative submodule URL in the job reaches the project and a push cannot reach the worker's checkout. Its `origin/*` refs are those of the repository, as its last fetch left them, and not its local branches, so a comparison with `origin/main` in the job sees what the repository last fetched. The worker copies them without a fetch. When the repository has no `origin`, the clone has no remote. The worker sets `core.hooksPath` to an empty folder for its clone, checkout and patch steps, so no Git hook runs for them, `post-checkout` included. A hook that the job's own command triggers runs as usual. Git still applies filters from the worker account's global Git configuration, such as Git LFS. Make any dependency preparation, and anything a `post-checkout` hook would have done, part of the named job, for example `["sh", "-c", "npm ci && npm test"]`.
- Forge matches project and job name among the projects approved for each worker. It prefers the requested revision, then spreads jobs by occupied slot fraction and CPU load. Use `--pin ID` to wait for a particular worker. A job that no worker takes within a day ends as **cancelled**, and the hub drops its patch. Full, reserved, low-disk or offline workers stop receiving jobs. A worker is offline after 45 seconds. A job whose worker stops renewing its 90-second lease becomes **lost**. Check it before resubmitting.
- Omit `--wait` to get the job ID immediately. Without `--json`, `watch` and `--wait` stream output. With `--json` they print a single result and return the job's exit code on completion. An exit code above 255 becomes its low byte, or 1 when that byte is 0, so a failed job never returns 0. Cancellations, lost jobs and timeouts return a nonzero code.
- Every client request times out after 10 seconds. While `watch` or `--wait` follows a job, the CLI repeats a poll that fails with a network error, 429 or 5xx for up to a minute. The CLI sends a submission once. If `run` fails with a network error, the hub may still have queued the job, so check Forge before running it again. The hub rejects a submission that contains an unknown key.
- A worker with a free slot holds a claim open until shortly before its next heartbeat, and claims again as soon as a job ends, so a job submitted to it starts at once. A job that arrives in the last 1.5 seconds before a heartbeat, after the hold ended, waits for that heartbeat. A worker repeats a claim that got no reply, or a 429 or 5xx, twice with the same request ID. If both fail, it keeps the ID and sends it again after each heartbeat, for up to 90 seconds from the first request. The hub answers a repeated ID with the same job, or with nothing if that job was cancelled or ended in the meantime. A worker never starts one job ID twice. It sends output in numbered parts every 400 milliseconds, and the hub ignores a part it already has. It repeats the last part and the result up to four times, waiting 250 milliseconds and then twice as long each time. If the end of the log still does not arrive, the job's error says the output is incomplete.
- A worker that gets no heartbeat through for 70 seconds stops its jobs.
- Each job runs under `.argus-jobs/<id>` on the configured `volume`, so the disk reserve measures the filesystem that holds the checkouts. `<id>` comes from the path of the worker config. The folders have mode 0700 on Unix. The worker removes the clone and build products when the job ends, including read-only files, and logs any failure.
- When a worker starts or changes volumes, it cleans up old job folders for the same config. It keeps folders marked `.aqt-rig-active` and logs their paths. A job can outlive a worker that was killed. Check for running processes and inspect those folders before removing them or resubmitting the job.
- The hub retains up to 524,288 UTF-16 code units of output per job and drops the oldest parts first. It checks once a minute for finished jobs older than 14 days and removes them.
- The fleet reply the dashboard polls carries every job a worker holds, the 30 newest queued jobs, the 30 most recently finished and the number of queued jobs per project. Forge loads older jobs from `GET /api/jobs` in pages of 30 when you choose **Show more jobs**. The request takes `section`, `project` and the `cursor` of the previous page. `GET /api/jobs/:id` and `GET /api/submit/jobs/:id` take `after`, the `logEnd` of an earlier reply for the same job, and then send only the output that ends after it. Each reply names `logStart` and `logEnd`, offsets in UTF-16 code units of the job's whole output. A `logStart` past `after` means the hub trimmed output the reader never got. The dashboard and `rig-hub` read output this way.

## Connect the data sources

Each section in [settings.example.json](settings.example.json) is optional. **Settings › Integrations** shows which ones the hub links and the section to add for each missing one. Paths are read on the service host. Docker mounts `./settings` at `/run/hub`. Restart the service after changing settings. Use a separate one-line token file for each integration.

| View | Source and behavior |
| --- | --- |
| Models › Router | The hub checks CLIProxyAPI's `/v1/models` every 30 seconds. Set `panel` for a management link. The [optional observer](observer/README.md) adds call outcomes, streaming and request latency, cache reads and provider and model breakdowns. Catalog checks alone cannot tell whether inference succeeds. |
| Models › Tokens | Turnstash's `/api/stats` supplies 24-hour usage, projects, models, machine summaries, API estimates and subscription costs in their original currencies. `/api/stats/daily` supplies daily totals. Use an API token with the read scope from Turnstash Settings. Set `timeZone` to an IANA name for the daily chart. It defaults to UTC. |
| Models › Traces | The latest 50 Turnstash conversations supply project, branch, machines and usage. Opening a session requests `/api/conversations/:id/timeline` in pages of 50 events. The hub keeps timestamps, model changes, tool names, results and cost. It discards titles and never requests transcript bodies. Open the original session in Turnstash for its text. A Turnstash server without that endpoint still supplies Tokens and the session list. See [Session timelines](#session-timelines). |
| Machines › Agents | A GitHub config repo supplies the comparison baseline and review branches. Grant the integration repository access to read and write contents and pull requests. The operator must explicitly approve the diff before the service creates a branch and PR. |

An observed call links to a recent Turnstash session only when the agent family and session UUID match. A match can appear on the next refresh after Turnstash syncs. Some clients omit this ID. Unmatched calls stay visible in Router. Router counts individual model executions, including retries. Tokens and Traces always use Turnstash for usage and costs, so the hub never adds those counts together.

### Session timelines

The hub asks Turnstash for one path per opened session, `/api/conversations/:id/timeline`, and never requests conversation detail, excerpts, commands or messages in its place. Its reply to the browser depends on what Turnstash answers.

| Turnstash answers | Hub replies | Traces shows |
| --- | --- | --- |
| A page of events | 200 | The events, 50 per page. |
| 404 or 405 | 404 | A notice that the timeline was not returned. The session may be gone, or this Turnstash version may lack event timelines. The session summary and the Turnstash link stay. The hub does not repeat the request. |
| 409 on a later page | 409 | The session recorded new events, so the timeline starts again at page 1. |
| 408, 429, 5xx, no reply within 8 seconds or an unexpected body | 502 | A notice to refresh or open the session in Turnstash. The hub repeats the request once after 408, 429, 5xx or a failed connection. |

The hub also replies 404, without a request to Turnstash, for a session that is not in its latest list of 50. A Turnstash server that has the stats and conversation list endpoints but not the timeline endpoint therefore works for Tokens and for the session list in Traces, and every opened session shows the 404 notice.

Machines › Agents edits existing regular files in the config repo. Supported paths include `common/agents/AGENTS.md`, `common/agents/skills/<name>/SKILL.md`, `common/agents/agent/*.md`, `modules/agents.ts`, `machines.yaml`, the four [optional fleet modules](rig/README.md) and the agent settings listed in [the GitHub adapter](src/server/github.ts). Drafts live in the tab. When the base revision changes, download your patch and review the new baseline before proposing the edit again.

Merge through GitHub. While Machines › Agents is open, it refreshes the baseline and the last ten hub PRs every minute. A machine counts as **Applied** after a successful rig apply at the merge or a descendant. **Checked out** means only the checkout includes the revision. **Pending** means the observed revision is earlier or divergent. **Unknown** means there is no usable report or ancestry check. Use the inventory for file-level evidence. A profile can exclude a skill even when its machine has applied the merge.

## Upgrade notes

- **Lists, links and keys.** The address now carries the open list of jobs, filters, sort orders and tabs, so a copied link shows the same list. Every table sorts by its column heads. The list of all jobs, once called the job queue, sorts and filters the newest 300 jobs. The Machines tables can show only machines that need attention. A job that failed in the last day stays under **Needs attention** until its commit passes or somebody dismisses it in that browser. **Ignore** does the same for a project that waits for approval, and a project you withdraw counts as ignored. The machine keeps it listed under Forge. The dashboard reads the newest 300 finished jobs for that, so on a busy fleet an older failure drops out sooner. Each problem of a machine names the next step. **Copy for agent** copies a failed job or a machine's problems as text for a coding agent.
- **Actions from the keyboard.** **Ctrl K** also finds problems, pauses and resumes machines, approves and withdraws projects, and sends, cancels or repeats jobs. Approving, withdrawing, cancelling and sending a job no machine takes now ask for a second **Enter**. **G** and a letter goes to a view, **J** and **K** walk through a list, also while an entry is open. On a selected row, **P** pauses or resumes the machine, **R** runs a finished job again and **E** dismisses a failed one. Pausing, approving, withdrawing and dismissing offer **Undo** for half a minute, and so does sending a job, which it cancels. **?** lists all keys and explains the names Argus uses. **Esc** in a filter leaves the field and keeps the filter. **Back** closes the search or a form before it leaves the page.
- **Smaller changes.** Tokens shows the cost of your plans next to the usage at API prices, and that amount per day. **Discard token** now also revokes the token. Forge's map of machines and projects stays open while nothing runs. Models opens on Tokens, and Router comes last.
- **Sidebar and search.** On a screen wider than 1000 px, a sidebar lists every view, so Telemetry, Rig, Disk, Agents, Router, Tokens and Traces are one click away. Narrower screens keep the five pages with their views as tabs. **Ctrl K**, or **⌘ K** on a Mac, finds a machine, project, recent job, view or action. The browser tab shows how many problems are failing, failed jobs included. Overview starts with the fleet's and Forge's figures, and the disk traffic chart moved from Overview to Disk. All addresses stay as they are.
- **Settings pages.** Settings has four pages: **Machine access** at `#/settings`, **CLI** at `#/settings/cli`, **Integrations** at `#/settings/integrations` and **Appearance** at `#/settings/appearance`. The theme button left the header. Appearance picks light, dark or the system's theme, and **Ctrl K** switches between light and dark.
- **Five pages.** The dashboard has Overview, Machines, Forge, Models and Settings. Machines switches between Telemetry, Rig, Disk and Agents columns. Models holds Router, Tokens and Traces and shows in the navigation once the hub links one of their services. Forge's **Last hour** view shows the active (running or publishing) and queued jobs and each worker's busy slots over the last hour. Each machine's report history in its details folds an ok sync or apply that has the same result as the report before it. The old addresses `#/activity`, `#/storage`, `#/maintenance`, `#/router`, `#/tokens`, `#/traces` and `#/agents` lead to the view that took over, with their search parameters.
- **Project approval.** A hub with this change gives a worker jobs only for the projects approved for it. On its first start on an older database, it approves nothing: every enrolled worker's offers wait in Machines until the operator approves them, and the worker takes no job meanwhile. Before upgrading, drain the queue or expect queued jobs to wait. After the upgrade, open each worker in Machines and choose **Approve** for each project you trust it with, once its next heartbeat shows the offers. Approvals already stored stay as they are. A custom worker or submitter needs no change.
- **Queue limit.** A hub with this change ends a job that no worker took within a day of its submission as **cancelled** and drops its patch. Its first pass after the upgrade does that to every job queued longer, including jobs waiting for a project approval. Check Forge for such jobs before upgrading.
- **CPU and memory graphs.** The hub now keeps an hour of CPU and memory use for each machine. The graphs on Overview start empty after the upgrade and fill over the next hour. If you go back to an older hub, reload any open dashboard tab, because the newer page cannot read the older reply.
- **Disk nearly full and reboot needed.** The hub raises the finding `disk-nearly-full` when less than 10% of a machine's volume is free, and `reboot-required` when a worker reports a pending reboot. A worker from before this change never reports one. A dashboard tab left open across the upgrade cannot read these findings and shows the hub as unreachable until you reload it.
- **Slimmer fleet reply.** `GET /api/fleet` no longer carries each machine's report history, newest report or inventory. It carries a summary of the newest report and the findings the hub raises for each machine. A machine's report and history come from `GET /api/hosts/:id`, and the inventories with each machine's skill folders from `GET /api/agents`. A script that reads `/api/fleet` with the operator header needs these routes now. A dashboard tab left open across the upgrade cannot read the new reply and shows the hub as unreachable until you reload it. The machine charts start empty and fill again over the next hour.

## Source layout

| Path | Contents |
| --- | --- |
| `src/contract` | The Effect schemas for everything that crosses the network: heartbeats, jobs, fleet data, config changes, Router and Turnstash data. Client, server and web import their types from here. |
| `src/domain` | Functions without I/O: machine rows, badges, job and slot counts, inventory comparison, call matching. |
| `src/client` | The `rig-hub.cjs` CLI for submitters and the Git snapshot it sends. |
| `src/server` | The Hono service, the SQLite store, job scheduling and the GitHub, Turnstash and CLIProxyAPI adapters. `trial.ts` and `pilot.ts` are the two local demos. |
| `src/web` | The dashboard. `features/` has one folder per page group, `hub/` has the API client and shared state, `routes/` has the page shell, and `ui/` has shared components. |
| `scripts/size.ts` | The size report for the four bundles. |
| `test` | Node tests. They import the TypeScript sources directly, so a relative import of a value needs its `.ts` extension. |

Client, server and web validate input with the Effect schemas in `src/contract`. Use Effect for new code that waits, retries, times out or holds something that must be released, such as a request, a child process or a timer. Keep calculations as plain functions in `src/domain`. The store uses the synchronous `node:sqlite` API, so its queries stay plain calls. In the dashboard, `hub/client.ts` runs each request as an Effect and pages read the results through TanStack Query.

The dashboard uses TanStack Router with hash history. A page address looks like `/#/forge?project=aqt-rig`. It names what is open and every filter, sort order and tab that differs from the first one, through `useFilter`. TanStack Query polls the hub and caches the replies.

Tailwind utilities carry the `tw:` prefix, as in `tw:flex`. Rules in the feature CSS files sit in a lower cascade layer, so a `tw:` utility on the same element wins.

Vite inlines all scripts, styles and fonts into `dist/index.html`. The service serves that one file. The cost is that the browser downloads the whole dashboard on every visit, because the hub sends `Cache-Control: no-store` and there are no separate assets to cache. `bun run size` therefore fails when `index.html` exceeds 278 KiB gzipped. It runs as part of `bun run check`, after the build. CI runs that check. The Docker build skips it.

The header and favicon share the Layers icon from AQT Pixelserife 08, in the dashboard's blue and gold. [brand.tsx](src/web/ui/brand.tsx) draws it for the sidebar and the header of a narrow screen, where it follows the chosen theme, and [layers.svg](src/web/ui/layers.svg) is the favicon.
