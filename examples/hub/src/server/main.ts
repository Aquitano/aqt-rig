import { readFileSync } from "node:fs";
import { createAdaptorServer } from "@hono/node-server";
import { Console, Effect, Layer, Option, Redacted, Schema } from "effect";
import { github } from "./github.ts";
import { createApp } from "./http.ts";
import {
  assets,
  attempt,
  attemptPromise,
  environment,
  Environment,
  every,
  fileStore,
  HubStore,
  listen,
  runMain,
} from "./runtime.ts";
import { settings, sources } from "./sources.ts";

const hub = Effect.gen(function* () {
  const { port, settingsFile, proxySecret } = yield* Environment;
  const store = yield* HubStore;
  const options = yield* Option.match(settingsFile, {
    onNone: () => Effect.succeed({}),
    onSome: (file) => attempt("Read HUB_SETTINGS", (): unknown => JSON.parse(readFileSync(file, "utf8"))),
  }).pipe(Effect.flatMap(Schema.decodeUnknownEffect(settings)));
  const config = options.github && github(store, options.github);
  const { feeds, refresh, refreshCatalog, measurements, loadTimeline } = sources(store, options);
  const { html, cli } = yield* assets;
  const app = createApp({
    store,
    html,
    cli,
    proxySecret: Option.getOrUndefined(Option.map(proxySecret, Redacted.value)),
    config,
    feeds,
    measurements,
    loadTimeline,
  });
  const proxied = Option.isSome(proxySecret);
  const hostname = proxied ? "0.0.0.0" : "127.0.0.1";
  const address = yield* listen(createAdaptorServer({ fetch: app.fetch }), { hostname, port });
  yield* Console.log(
    `Rig Hub listening on ${hostname}:${address.port}${proxied ? " behind the access proxy" : " (local only)"}`,
  );
  yield* Effect.forkScoped(
    Effect.gen(function* () {
      yield* attemptPromise("Refresh the feeds", refresh);
      // Compose starts the hub before the gateway sharing its network.
      if (options.router?.observerTokenFile && feeds.router?.error)
        yield* attemptPromise("Refresh the router catalog", refreshCatalog).pipe(Effect.delay(1500));
    }).pipe(
      Effect.tapError((error) => Effect.logError(error.message)),
      Effect.ignore,
    ),
  );
  yield* every(30_000, "Refresh the feeds", refresh);
});

runMain(Layer.launch(Layer.effectDiscard(hub).pipe(Layer.provide(fileStore), Layer.provide(environment))));
