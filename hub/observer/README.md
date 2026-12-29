# Observe one CLIProxyAPI gateway

Start with the [local pilot](../README.md#try-cliproxyapi-without-an-account) for a test without credentials. It runs the same native [usage plugin](https://help.router-for.me/plugin/usage-plugin) as the optional gateway. Both examples pin [CLIProxyAPI 8.1.23](https://github.com/router-for-me/CLIProxyAPI/releases/tag/v8.1.23).

## Use your own provider on the Docker host

Use this option on a machine where you trust other local users. It needs a provider you already have permission to use, with a Chat Completions endpoint and a model that supports the tools your agent needs. Requests can incur charges. The example uses an API key and a single model. It has no OAuth account store or management panel.

1. Prepare the [hub and operator proxy](../README.md#docker-behind-your-existing-access-proxy). Work in `hub`. Keep `settings` and `gateway` private. Both directories are ignored by Git. The containers run as UID 1000.
2. Create `gateway/config.yaml` from [gateway.example.yaml](../gateway.example.yaml). Replace the provider URL, upstream model ID and upstream key. Replace **both** example client keys with different random values. Keep the alias `rig-pilot`. Only the gateway mounts this config.
3. Put the catalog key alone in `settings/router.token`. Keep the client key for your agent. Generate a third random value for `settings/observer.token`. Use a single line per file. The observer credential only permits submitting measurements. CLIProxyAPI client keys can call models, including the key used to list the catalog.
4. Add this section to `settings/settings.json`, preserving other integrations.

```json
{
  "router": {
    "url": "http://127.0.0.1:8317",
    "keyFile": "/run/hub/router.token",
    "observerTokenFile": "/run/hub/observer.token"
  }
}
```

5. Start both services from the checkout.

```sh
docker compose -f compose.yaml -f compose.gateway.yaml up --build
```

The hub and gateway share a network namespace. The host publishes the hub on `127.0.0.1:8787` and the model API on `127.0.0.1:8317`. The observer uses loopback inside the containers. Keep port 8317 off public interfaces. The operator proxy still protects browser access. The hub's settings file contains only addresses and file paths.

6. Open **Models › Router**. Look for `rig-pilot` under **Models** and a recent observer heartbeat. Choose [the optional Codex profile](../rig/README.md#try-one-codex-session) on this host. After a request, compare its result and latency with the catalog checks. Use regular `codex` to return to your original provider.
7. To stop both services, run `docker compose -f compose.yaml -f compose.gateway.yaml down`. Plain `docker compose up` starts the hub alone. Remove the `router` section if you retire the gateway.

## Use an existing Linux proxy

Point the hub's `router.url` at the proxy origin or its `/v1` URL. Use HTTPS between machines. A model API key in `keyFile` lets the hub list models. With no `observerTokenFile`, Router shows **Calls not measured**. Never give the hub a gateway management key.

To enable call measurements, compile the plugin on a compatible Linux system with Rust and a C linker. Run this from `hub`.

```sh
mkdir -p data/plugins
cargo build --manifest-path observer/Cargo.toml --release --locked
cp observer/target/release/librig_hub.so data/plugins/rig-hub.so
```

Copy the shared library into the trusted plugin directory of the proxy. Use a writable temporary directory that permits loading native code. A native plugin runs in the proxy process. Use a build you trust and check compatibility before changing proxy versions.

```yaml
plugins:
  enabled: true
  dir: /opt/gateway/plugins
  configs:
    rig-hub:
      enabled: true
```

Set `RIG_HUB_URL` to the hub origin and `RIG_HUB_OBSERVER_TOKEN_FILE` to a private file on the proxy containing the same value as the hub's `router.observerTokenFile`. Forward `POST /api/router/observe` through the access proxy with its bearer header intact. Restart both services after changing the observer token.

## Connect a client

Open **Models › Router** and expand a company to copy a model ID. To show a copyable **Base URL** beside the catalog, add `clientUrl` to the existing `router` section and restart the hub.

```json
{
  "router": {
    "url": "http://127.0.0.1:8317",
    "clientUrl": "https://router.example.org/v1",
    "keyFile": "/run/hub/router.token"
  }
}
```

Use an HTTPS address ending in `/v1`, such as `https://router.example.org/gateway/v1`. For tools on the gateway host, `http://127.0.0.1:8317/v1` or `http://localhost:8317/v1` also works. A loopback URL points to the machine running the client.

The base URL stays visible even when the catalog check fails. Leave out `clientUrl` to show no address. The hub uses `url` for its own catalog checks and never copies it into the dashboard.

Give your tool the base URL, a listed model ID and its own client key. It calls CLIProxyAPI directly. For Codex, see [Try one Codex session](../rig/README.md#try-one-codex-session).

## Read the measurements

- Router groups executions by receipt minute for the last hour. It summarizes up to the latest 20,000 calls and shows up to 30 recent calls and 30 failures. Retries with distinct execution IDs count separately. Redelivering the same event leaves the totals unchanged.
- The median and P95 measure successful requests. Only successful streams that report a first-token time contribute to that median. The catalog timer measures the separate request for the model list. Provider quotas and reset windows are unavailable from these feeds.
- Call counts use the model ID in the response when available. If you request an alias, look for it in **Model calls**.
- The observer sends a heartbeat about every 20 seconds. At 65 seconds the hub flags it as stale. Delivery runs off the request path with a 512-event queue and one retry for transport or server errors. A restart can lose queued events.
- **Overview** and **Router** show how many events the observer has dropped since it started. Overflow and failed deliveries can cause drops even when calls succeed. Only recorded calls contribute to the success rate. The drop counter resets when the observer restarts and can cover more than the hour shown.
- The plugin forwards model and provider labels, an optional alias, outcome, HTTP failure status when available, timings, token counts and hashed IDs for deduplication and exact session matching. It excludes prompts, replies, upstream error text, keys and account details. The hub prunes records older than an hour on refresh and startup. Turnstash remains the source for usage history.
