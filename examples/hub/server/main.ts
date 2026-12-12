import { readFileSync, mkdirSync } from "node:fs";
import { join } from "node:path";
import { serve } from "@hono/node-server";
import { createApp } from "./http.ts";
import { openStore } from "./store.ts";
import { github } from "./github.ts";
import { settings, sources } from "./sources.ts";

const data = process.env.HUB_DATA || "data";
mkdirSync(data, { mode: 0o700, recursive: true });
const store = openStore(join(data, "hub.sqlite"));
const html = readFileSync(new URL("../dist/index.html", import.meta.url), "utf8");
const secretFile = process.env.HUB_PROXY_SECRET_FILE;
const proxySecret = secretFile && readFileSync(secretFile, "utf8").trim();
if (secretFile && !proxySecret) throw new Error("HUB_PROXY_SECRET_FILE is empty");
const options = settings.parse(
  process.env.HUB_SETTINGS ? JSON.parse(readFileSync(process.env.HUB_SETTINGS, "utf8")) : {},
);
const config = options.github && github(store, options.github);
const { feeds, refresh, refreshCatalog, measurements, loadTimeline } = sources(store, options);
void refresh().then(() => {
  // Compose starts the hub before the gateway sharing its network.
  if (options.router?.observerTokenFile && feeds.router?.error) setTimeout(refreshCatalog, 1500).unref();
});
setInterval(refresh, 30_000).unref();
const cli = readFileSync(new URL("../dist/rig-hub.cjs", import.meta.url), "utf8");
const app = createApp({ store, html, cli, proxySecret, config, feeds, measurements, loadTimeline });
const hostname = proxySecret ? "0.0.0.0" : "127.0.0.1";
serve({ fetch: app.fetch, hostname, port: Number(process.env.PORT ?? 8787) }, (info) => {
  console.log(
    `Rig Hub listening on ${hostname}:${info.port}${proxySecret ? " behind the access proxy" : " (local only)"}`,
  );
});
