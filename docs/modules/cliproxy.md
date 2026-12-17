# The `cliproxy` module

`cliproxy()` runs [CLIProxyAPI](https://github.com/router-for-me/CLIProxyAPI) on one Linux machine as a service of your user. `agents()` on every machine can use it as the gateway. If you have a proxy already, you need only the `gateway` line.

```sh
aqt-rig module add cliproxy
aqt-rig env add MODELS_KEY
```

```ts
const proxy = { url: "https://models.example.ts.net", key: env.MODELS_KEY } as const;

const coding = (m: Machine) => agents(m, { instructions, skills, for: { claude: {}, codex: {} }, gateway: proxy });
const server = (m: Linux) => cliproxy(m, { key: proxy.key });
```

`key` is what the agents send. `managementKey` turns on the management API. Neither may hold a single quote.

## Sign in

Sign in on the server, once per account:

```sh
cd ~/.local/share/cliproxyapi
./cli-proxy-api --config config.yaml --codex-device-login
./cli-proxy-api --config config.yaml --claude-login
```

Codex shows a page and a code to type into it. Claude sends the browser to `http://localhost:54545`, which is the machine the browser runs on. When that is not the server, the page does not load. Copy its whole address and paste it where the proxy asks for the callback URL, after about 15 seconds.

The logins are in `~/.cli-proxy-api`, so those from before the module count too. aqt-rig never reads or removes them.

[Anthropic's terms](https://code.claude.com/docs/en/legal-and-compliance) allow a plan's login for its own applications and may be enforced without notice, so a Claude plan behind a proxy can cost you the account.

## Reach it from other machines

The proxy speaks plain HTTP on `127.0.0.1:8317`. Put something with TLS in front and use its address as the `url`. With Tailscale that is `tailscale serve --bg 8317`. Whatever passes requests on from the same machine also reaches the management API, which then has only its key to protect it.

On a server nobody is logged in to, run `loginctl enable-linger`, so the service runs without a login.

## Update and remove

`lib/cliproxy/release.ts` pins the version, and `aqt-rig module update cliproxy` brings a newer one. The service restarts when the release, the config or the unit changed.

Remove the call and the next `aqt-rig apply` stops the service and removes the program. The downloaded archives and your logins stay.
