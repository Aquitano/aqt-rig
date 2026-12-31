# The `turnstash` module

`turnstash()` sends the coding sessions of a machine to your [TurnStash](https://github.com/Aquitano/aqt/tree/main/apps/turnstash) server every 15 minutes, on Linux, macOS and Windows. You run the server yourself.

```sh
aqt-rig module add turnstash
aqt-rig env add TURNSTASH_READ_TOKEN
```

```ts
turnstash(m, { readToken: env.TURNSTASH_READ_TOKEN });
```

It downloads the pinned TurnStash executable and puts it at `~/.local/bin/turnstash`. That folder must be on your `PATH`. If you put a `turnstash` there yourself, the apply stops and asks you to move it away. The module uses TurnStash's default config folder, so with `TURNSTASH_CONFIG_DIR`, `XDG_CONFIG_HOME` or a moved `APPDATA` the CLI does not find the read token, and says where it looked.

## Connect a machine

A machine that TurnStash already knows keeps its connection. Until a new one is connected, `aqt-rig status` says that the last apply failed for `turnstash-sync`. Once per machine:

1. In TurnStash, open **Settings > Machines > Enrol machine**. It shows a command with the machine's token.
2. Run `turnstash connect` on the machine and paste that command when it asks. Pasted there, the token stays out of the shell history and the process list.
3. Run `aqt-rig apply`, or wait for the next sync. Either starts the schedule.

## Let coding agents search

`readToken` is an API token with the **read** scope from **Settings > Tokens**. With it, `turnstash` can search the sessions of all machines, and Claude, Codex and OpenCode get the skill that tells them when to look. Without it, the machine only sends its sessions.

The skill uses the CLI, since the tools of an MCP server cost tokens in every session. To use the server anyway, run `claude mcp add --scope user turnstash -- turnstash mcp`, or `codex mcp add turnstash -- turnstash mcp`.

## When the schedule stops

Every apply runs `turnstash schedule status`, and installs the schedule again when it is off or has another interval. A sync applies only when something changed, so `aqt-rig status` does not show a schedule that you turned off since the last apply. TurnStash shows when it last heard from each machine.

On a Linux server nobody is logged in to, run `loginctl enable-linger`.

## Update and remove

`lib/turnstash/release.ts` pins the version, and `aqt-rig module update turnstash` brings a newer one.

Remove the call and the next `aqt-rig apply` removes the schedule, the executable, the read token and the skill. The connection and the sessions on the server stay.
