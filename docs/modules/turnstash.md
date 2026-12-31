# The `turnstash` module

`turnstash()` sends the coding sessions of a machine to your [TurnStash](https://github.com/Aquitano/aqt/tree/main/apps/turnstash) server every 15 minutes, on Linux, macOS and Windows. You run the server yourself.

```sh
aqt-rig module add turnstash
aqt-rig env add TURNSTASH_READ_TOKEN
```

```ts
turnstash(m, { readToken: env.TURNSTASH_READ_TOKEN });
```

It installs the pinned TurnStash CLI as `turnstash` in `~/.local/bin`, which must be on your `PATH`, and Bun when the machine has none.

## Connect a machine

A machine that TurnStash already knows keeps its connection. Until a new one is connected, `aqt-rig status` says that the last apply failed for `turnstash-sync`. Once per machine:

1. In TurnStash, open **Settings > Machines > Enrol machine**. It shows a command with the machine's token.
2. Run `turnstash connect` on the machine and paste that command when it asks. Pasted there, the token stays out of the shell history and the process list.
3. Run `aqt-rig apply`, or wait for the next sync. Either starts the schedule.

The connection has to be in TurnStash's default folder, so the module does not work with `TURNSTASH_CONFIG_DIR` or `XDG_CONFIG_HOME`.

## Let coding agents search

`readToken` is an API token with the **read** scope from **Settings > Tokens**. With it, `turnstash` can search the sessions of all machines, and Claude, Codex and OpenCode get the skill that tells them when to look. Without it, the machine only sends its sessions.

The skill uses the CLI, since the tools of an MCP server cost tokens in every session. To use the server anyway, run `claude mcp add --scope user turnstash -- turnstash mcp`, or `codex mcp add turnstash -- turnstash mcp`. On Windows, write `cmd /c turnstash mcp` after the `--`.

## When the schedule stops

Every apply checks that the schedule is there and turned on, and installs it again when it is not. A sync applies only when something changed, so `aqt-rig status` does not show a schedule that you turned off since the last apply. TurnStash shows when it last heard from each machine.

On a Linux server nobody is logged in to, run `loginctl enable-linger`.

## Update and remove

`lib/turnstash/release.ts` pins the version, and `aqt-rig module update turnstash` brings a newer one.

Remove the call and the next `aqt-rig apply` removes the schedule, the CLI, the read token and the skill. The connection, the sessions on the server and Bun stay.
