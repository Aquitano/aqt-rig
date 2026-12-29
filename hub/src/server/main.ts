import { readFileSync } from "node:fs";
import { createAdaptorServer } from "@hono/node-server";
import { Console, Effect, Layer, Option, Redacted, Schema } from "effect";
import { minute } from "../contract/index.ts";
import { github } from "./github.ts";
import { createApp } from "./http.ts";
import {
  assets,
  attempt,
  environment,
  Environment,
  every,
  fileStore,
  HubStore,
  listen,
  runMain,
  serverOptions,
  StartupError,
} from "./runtime.ts";
import { settings, sources } from "./sources.ts";

const hub = Effect.gen(function* () {
  const { port, settingsFile, proxySecret } = yield* Environment;
  const store = yield* HubStore;
  const options = yield* Option.match(settingsFile, {
    onNone: () => Effect.succeed("{}"),
    onSome: (file) => attempt("Read HUB_SETTINGS", () => readFileSync(file, "utf8")),
  }).pipe(
    Effect.flatMap(Schema.decodeUnknownEffect(Schema.fromJsonString(settings))),
    Effect.mapError((error) => new StartupError({ message: `HUB_SETTINGS: ${error.message}` })),
  );
  const config = options.github && (yield* github(store, options.github));
  const { feeds, read, refresh, refreshRouter, refreshArchive, measurements, loadTimeline } = sources(store, options);
  const { html, cli } = yield* assets;
  const shutdown = new AbortController();
  const app = createApp({
    store,
    html,
    cli,
    proxySecret: Option.getOrUndefined(Option.map(proxySecret, Redacted.value)),
    config,
    turnstashUrl: options.turnstash?.url,
    shutdown: shutdown.signal,
    feeds,
    read,
    measurements,
    loadTimeline,
  });
  const proxied = Option.isSome(proxySecret);
  const hostname = proxied ? "0.0.0.0" : "127.0.0.1";
  const address = yield* listen(createAdaptorServer({ fetch: app.fetch, serverOptions }), { hostname, port });
  // Added after listen, so it runs before the server waits for open requests to end.
  yield* Effect.addFinalizer(() => Effect.sync(() => shutdown.abort()));
  yield* Console.log(
    `Argus listening on ${hostname}:${address.port}${proxied ? " behind the access proxy" : " (local only)"}`,
  );
  yield* Effect.forkScoped(
    Effect.gen(function* () {
      yield* refresh;
      // Compose starts the hub before the gateway sharing its network.
      if (options.router?.observerTokenFile && feeds.router?.error) {
        yield* Effect.delay(refreshRouter, 1500);
      }
    }).pipe(Effect.catchCause((cause) => Effect.logError(cause))),
  );
  yield* every(30_000, refreshRouter);
  yield* every(30_000, refreshArchive);
  yield* every(minute, Effect.sync(store.sweep));
});

runMain(Layer.launch(Layer.effectDiscard(hub).pipe(Layer.provide(fileStore), Layer.provide(environment))));
