# Fleet hub prototype

A throwaway hub that tests whether aqt-rig's report, profile assignment and extensions carry a fleet view end to end. It is one Bun process (`server.ts`) with `bun:sqlite` and server-rendered HTML. It is not the real hub: there is no auth beyond the enrollment and report tokens, no tests, and the install script is Linux only.

![Fleet view](screenshots/fleet.png)

## Run the demo

```sh
hub/demo.sh                                   # everything under /tmp/aqt-rig-hub-demo
HUB_DEMO_KEEP=1 hub/demo.sh                   # leave the hub running on http://127.0.0.1:8787 afterwards
HUB_DEMO_DIR=/some/tmp HUB_PORT=8788 hub/demo.sh
```

It needs `bun`, `git`, `jq`, `curl`, `sha256sum`, and the Go and Node versions from `mise.toml` already installed. It sets `MISE_OFFLINE=1`, so nothing downloads. It builds aqt-rig from this checkout and makes a bare upstream repo and two throwaway homes, `m1` and `m2`. Each home gets a `systemctl` stub in its `~/.local/bin` (see gap 6), and `init` always runs with `--no-timer`. Nothing touches the real home folder or the scheduler. `demo-output.txt` is the transcript of one run.

The steps:

1. Start the hub and create the config repo through it (`aqt-rig new`, first commit, push). Commit the profiles `lin`, `devbox` and `workstation` through the hub's clone.
2. Enroll `m1` as `lin` and `m2` as `devbox` with the command the hub generates. Running a used command again gets a 404.
3. Sync both. Both report `ok` with their profiles.
4. Assign `m2` to `workstation` in the hub. The hub commits `machines.yaml` and pushes. After `m2` syncs, it reports `workstation` with `profile_source: assigned`.
5. A real file at `~/.workstationrc` on `m2` shows in `apply.in_the_way`, and the file is kept.
6. `m1` on another branch reports `blocked` (`not-on-branch`).
7. `m1` with a `rig.yaml` that does not parse reports `error` (`config-invalid`). Assigning it a profile the repo does not declare reports `error` (`profile-unknown`).
8. The `changelog` extension, committed through the hub, appends a line to `~/aqt-rig-changelog.log` on both machines. 8b shows when a failing extension reaches the hub.
9. The hub clock moves forward three intervals. `m1` syncs again and `m2` shows as quiet.

## Run the hub on its own

| Variable | Meaning |
|---|---|
| `HUB_DATA` | folder for `hub.db`, the hub's clone and the home folder the hub's own aqt-rig uses |
| `HUB_UPSTREAM` | git URL of the config repo that machines clone |
| `HUB_BINARY` | the aqt-rig binary that the hub serves and runs itself |
| `HUB_HOST`, `HUB_PORT` | where it listens; default `127.0.0.1:8787` |
| `HUB_URL` | the URL machines reach it at; default `http://HUB_HOST:HUB_PORT` |
| `HUB_REPO` | the hub's clone; default `HUB_DATA/config-repo` |

```sh
HUB_DATA=/tmp/hub HUB_UPSTREAM=/tmp/upstream.git HUB_BINARY=/tmp/aqt-rig bun hub/server.ts
```

![Machine page](screenshots/machine.png)

Routes: `/` is the fleet view and `/machines/:id` a machine page. `/install.sh?token=` serves the install script and `/download/aqt-rig` the binary. The API is `POST /api/enroll`, `POST /api/report`, `GET /api/fleet`, `POST /api/tokens`, `POST /api/repo/create`, `POST /api/repo/commit` and `POST /api/dev/advance`, which moves the hub's clock.

The Dockerfile was not built. No `oven/bun` image is on the build machine, and the prototype must not pull one.

## Gaps in the core

Each gap names the demo step that showed it.

1. **`init` sends no report** (step 2). After both machines enrolled, the hub had 0 reports for them. A machine shows up only at its first sync, up to `sync.every` later, and a failed `init` never reaches the hub. The core needs `init` to report after its apply.
2. **Extension results reach the hub one run late** (step 8b). The report goes out before extensions install and run. The report after the first failing run said `extensions.failed: null`, and the failure arrived with the next run's report. `extensions.commit` lags the same way: the first report after the hub pushed `extensions/changelog` still had an empty commit. With the timer, that is an hour late. The core needs the report sent after extensions run, or a second report once they have run.
3. **The install script writes aqt-rig's own files** (step 2). Before `init`, the script writes `~/.config/aqt-rig/machine.yaml` (`id`, `report.url`) and `report.token` with mode 600 itself. Every hub's script then depends on aqt-rig's file layout and YAML format. `init` kept both fields, so this works today. The core needs `init` to take `--id`, `--report-url` and the token (from a file or standard input) and write them itself.
4. **A report shows where the machine ended up, not what the run changed** (steps 4 and 5). The sync in step 4 removed `~/.devboxrc` and left `~/.workstationrc` in the way. The report holds the end state only, so the hub's history cannot say that a link was removed. The core needs the last apply's changes in the status: links made and removed, steps run, files written.
5. **Machines from a fresh `aqt-rig new` repo wait for values** (step 2 onward). Each run says `varlock could not load .env.schema: mise has no version of varlock for this folder`, and `~/.gitconfig` waits for `GIT_EMAIL` on every machine. The fleet shows `ok` meanwhile, and only `files.differ` says `waits-for-values`. The example repo needs a profile that installs varlock, or a `--secrets none` repo that renders without it.
6. **Every report asks the real scheduler** (step 3 onward). The report body is `status --json`, which runs `systemctl --user is-active aqt-rig-sync.timer` on every run. With `--home` set to a throwaway home, that checks the real user's job, so a test machine reports the real machine's timer as its own. The demo stubs `systemctl` in each home's `~/.local/bin` and sets `AQT_RIG_TIMER_NAME`. The core should derive the job name from `--home` when it is not the user's home.
7. **A report does not say whether apply ran** (step 7a). With a `rig.yaml` that does not parse, sync reported `error` while `apply.state` still said `ok` from an earlier run. The hub has to compare `apply.at` with `sync.last_attempt_at` to tell that apply did not run. A field on the sync result would say it directly.

Not gaps, but choices for the real hub:

- The brief's `init --profile` makes the profile `remembered`. The hub becomes the source of truth only once it writes `machines.yaml`. The real hub should write `machines.yaml` at enrollment and push it before the machine runs `init`, then leave out `--profile`.
- A new profile reaches a machine at its next sync, an hour by default. Nothing lets the hub ask a machine to sync now.
- Editing `machines.yaml` needs no build, since it is outside `rig.ts` and the lock file. Editing `rig.ts` does: the hub's clone runs `aqt-rig build`, so the hub needs mise and the repo's Node.
- The hub should run `aqt-rig validate` before it pushes. Step 7b pushes a bad assignment on purpose, and the machine took it.
