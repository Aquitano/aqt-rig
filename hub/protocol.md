# Argus machine protocol

A Hub can implement reports, telemetry or job scheduling independently. Rig and the worker each make outbound HTTP requests. Neither needs an inbound port. The TypeScript schemas in [src/contract](src/contract/) describe the JSON shapes. The [native worker test](test/native.test.ts) exercises a real worker against an in-memory Hub. Set `ARGUS_WORKER` to an absolute executable path when running `node --test test/native.test.ts` with Node 26.

Use an HTTPS origin, or HTTP on loopback for local testing. Send `Authorization: Bearer <worker-token>` and `Content-Type: application/json`. The token identifies one machine. Clients reject redirects. The Hub limits a report body to 512 KiB and every other body to 8 MiB. It stops reading a body at its limit and replies 413. A failed request returns a non-success status and a JSON `error` string. Keep additions optional so existing clients and custom Hubs can ignore them.

## Rig reports

Rig posts its [status JSON](src/contract/report.schema.json) to the configured report URL. Argus uses `POST /api/worker/report`. The body must have the token's machine ID in `machine.id`. Include `X-Aqt-Rig-Event` with `init`, `apply`, `sync` or `upgrade` and `X-Aqt-Rig-Source` with `manual` or `scheduled`. Success returns 204. A rejected report has no effect on a worker's heartbeat.

## Heartbeats

Every five seconds the worker posts a [heartbeat](src/contract/worker.ts) to `/api/worker/heartbeat`. It lists `active` job UUIDs, local `offers`, `slots`, the disk `reserve` in GiB, the `onBattery` policy and a machine `sample`. The optional `workerVersion` names the build. OS values are `linux`, `mac` and `windows`. Memory and volume sizes use GiB, transfer rates use KiB/s and percentages range from 0 to 100. Unavailable sensor values are null.

If a native worker last reported `battery: true` and the next power reading fails, it keeps `battery: true` and sends `power: null` until it gets a fresh reading. This keeps the battery reservation in effect without displaying a stale percentage. A machine that has never reported a power source sends null for both fields.

An offer names a project, task, checkout HEAD, timeout in seconds and whether fetching is allowed. Commands stay in the local config. A monitoring-only worker sends empty arrays and skips claims. Inventory contains Git blob hashes of instructions and skills. Omission keeps the previous inventory. An empty array clears it. The native worker scans every minute and sends each successful scan's `inventoryDigest`, an opaque string of at most 64 characters that changes with the inventory. The reply to a heartbeat that carries a digest names the digest of the inventory the Hub now holds as `inventoryDigest`, or leaves it out when the Hub holds none or holds an inventory sent without a digest. Other replies leave it out. The worker leaves out the inventory itself when the reply to its last heartbeat with a digest named the same digest. A worker that sent the digest alone and got another digest, or none, sends the full inventory with its next heartbeat. The Hub counts the inventory as observed when it arrives or when a digest alone matches it, and either clears a stored `inventoryError`. The optional `configHead` identifies the config checkout.

The reply is `{ "cancel": [], "reserved": false, "queued": false }`. Cancel the jobs named in `cancel`. While reserved, finish current work and pause new claims. `queued` says whether a claim could return a job for one of the offers. While it is false, a worker starts no new claim, though it still repeats a pending request ID whose reply was lost. A Hub that leaves it out gets a claim after every heartbeat. The Hub marks a worker offline after 45 seconds. Each heartbeat renews the listed job leases for 90 seconds. A worker stops running jobs after 70 seconds without a successful heartbeat.

## Jobs

The [job schemas](src/contract/jobs.ts) define submissions, assignments and outcomes. Only a trusted submitter or operator can queue a job. A named command can execute code in the submitted revision or patch. A temporary Git worktree protects local edits but grants the command the worker account's privileges.

1. With an available slot and a heartbeat reply that does not say `"queued": false`, post `{ "requestId": "<uuid>" }` to `/api/worker/claim`. The reply is null or an assignment with `id`, `project`, `task`, `commit` and a base64 `patch` of at most 4 MiB decoded. Resolve the names against the local config. A lost reply must be retried with the same request ID. Retain the assignment for replay until a heartbeat names the job or output arrives. Generate a fresh request ID after a reply, including a null reply.
2. Post `{ "sequence": 1, "log": "...", "publishing": false }` to `/api/worker/<id>/output`. Sequence numbers start at one. Use the same sequence and content on retry. The Hub appends each part once and replies with `{ "cancel": false }` or `{ "cancel": true }`. Each part holds at most 65,536 UTF-16 code units. Set `publishing` for final output.
3. Post `{ "state": "succeeded", "exitCode": 0, "error": null }` to `/api/worker/<id>/finish`. Other states are `failed`, `cancelled` and `timed-out`, each with a nonzero exit code. The optional explanation in `error` can hold up to 4,096 UTF-16 code units. A matching repeat returns the same 204. A conflicting or expired assignment returns 409.

The native worker retries a missing claim reply for up to 90 seconds from the first request. Once an upgrade replaces its executable file, it keeps retrying a pending ID within that window but starts no new claim. Its heartbeats then send the number of active jobs, at least one, as `slots`, so the Hub sees a worker with jobs as full. It exits when its last job finishes. If every reply is lost, the worker never starts the job. The Hub marks the assignment lost when its lease expires.

The scheduler in [scheduling.ts](src/server/scheduling.ts) implements selection, cancellation and lease expiry. Submitters use a separate credential and the [CLI](README.md#submit-work-from-an-agent), which calls the routes under `/api/submit/`. They never need the worker token.
