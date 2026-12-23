---
name: rig-hub
description: Offload named tests, type checks, or builds to an Argus worker when the user requests remote compute or the project authorizes it. Inspect available jobs, submit a Git snapshot, and follow the result.
---

# Argus

Use the installed `rig-hub` command or `node <path-to>/rig-hub.cjs`. The client reads `RIG_HUB_CONFIG` or `~/.config/rig-hub/client.json`. It needs a submitter token. A worker token cannot list or queue jobs. Leave token files out of output.

Run `rig-hub offers --json`. Match the project, job name, and required platform to the user's task. Only the worker defines the command. A worker refreshes its offers once a minute, so an offer can be stale or reserved. A project shows up only after the operator approves it for that worker in the dashboard. A worker is named by its machine ID. Use `--pin <machine-id>` for a specific worker when needed. A job that no worker takes within a day ends as cancelled.

Check `git status --short` and `git diff HEAD` before submission. The worker receives the exact commit and all tracked edits, including staged files. Only include untracked files needed for this job with `--include <repo-relative-file>`. If the patch includes secrets or changes that must stay local, keep the job local. Sending a job transfers the patch to another machine and stores its output on the hub.

```sh
rig-hub run <project> <task> --dry-run --json
rig-hub run <project> <task> --json
rig-hub watch <job-id> --json
```

For a committed Rig rollout, use `rig-hub upgrade --all --dry-run --json` first. It selects ready workers from their current named offers, pins each job to that worker's revision and runs `self-upgrade`, `sync` and `upgrade` in that order. Use `--pin <machine-id>` for a canary, `--sync` to apply a config or Argus module commit, and `--no-wait` only when you will follow the returned job IDs yourself. Run `aqt-rig module outdated` and `aqt-rig module update` once in the central config repository before the rollout. Do not run module updates independently on workers.

Keep the job ID. `run` sends the job once. If it fails with a network error and prints no job ID, the hub may still have queued the job. Ask the user to check Forge before you submit again. After a disconnect, use `rig-hub status <job-id> --json` before submitting again. For a job the user wants stopped, run `rig-hub cancel <job-id>` and check its final state. A lost job may have started on the worker.

Report the worker, revision, final state and exit code. A queued job has no result. Output covers only the submitted snapshot. The worker discards its temporary worktree when it finishes.
