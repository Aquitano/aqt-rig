import { mkdirSync, readFileSync } from "node:fs";
import type { Server } from "node:http";
import { join } from "node:path";
import type { ServerType } from "@hono/node-server";
import { Config, Context, Effect, Layer, Option, Redacted, Runtime, Schema, type Duration } from "effect";
import { dist } from "./dist.ts";
import { openStore, type Store } from "./store.ts";

export class StartupError extends Schema.TaggedError<StartupError>()("Hub.StartupError", {
  message: Schema.String,
}) {}

const text = (cause: unknown) => (cause instanceof Error ? cause.message : String(cause));
export const attempt = <A>(step: string, run: () => A) =>
  Effect.try({ try: run, catch: (cause) => new StartupError({ message: `${step}: ${text(cause)}` }) });
export const attemptPromise = <A>(step: string, run: () => PromiseLike<A>) =>
  Effect.tryPromise({ try: run, catch: (cause) => new StartupError({ message: `${step}: ${text(cause)}` }) });

// Node waits 300 seconds for a whole request by default. Every Hub request is small, so a slow one is held open
// on purpose and is cut off.
export const serverOptions = { requestTimeout: 30_000, headersTimeout: 10_000 };

// Port 0 asks the system for a free port, which Config.Port refuses.
const port = Schema.Int.check(Schema.isBetween({ minimum: 0, maximum: 65_535 }));

export class Environment extends Context.Service<
  Environment,
  {
    readonly data: string;
    readonly port: number;
    readonly settingsFile: Option.Option<string>;
    readonly proxySecret: Option.Option<Redacted.Redacted<string>>;
  }
>()("@rig-hub/Environment") {}

export const environment = Layer.effect(
  Environment,
  Effect.gen(function* () {
    const secretFile = yield* Config.option(Config.NonEmptyString("HUB_PROXY_SECRET_FILE"));
    const proxySecret = yield* Effect.transposeOption(
      Option.map(secretFile, (file) =>
        attempt("Read HUB_PROXY_SECRET_FILE", () => {
          const secret = readFileSync(file, "utf8").trim();
          if (!secret) {
            throw new Error("the file is empty");
          }
          return Redacted.make(secret);
        }),
      ),
    );
    return Environment.of({
      data: yield* Config.NonEmptyString("HUB_DATA").pipe(Config.withDefault("data")),
      port: yield* Config.schema(port, "PORT").pipe(Config.withDefault(8787)),
      settingsFile: yield* Config.option(Config.NonEmptyString("HUB_SETTINGS")),
      proxySecret,
    });
  }),
);

export class HubStore extends Context.Service<HubStore, Store>()("@rig-hub/HubStore") {}

const opened = (file: string) =>
  Effect.acquireRelease(
    attempt("Open the hub database", () => openStore(file)),
    (store) => Effect.sync(() => store.db.close()),
  );
export const memoryStore = Layer.effect(HubStore, opened(":memory:"));
export const fileStore = Layer.effect(
  HubStore,
  Effect.gen(function* () {
    const { data } = yield* Environment;
    yield* attempt("Create the data directory", () => mkdirSync(data, { mode: 0o700, recursive: true }));
    return yield* opened(join(data, "hub.sqlite"));
  }),
);

export const assets = attempt("Read the built dashboard and CLI from dist", () => ({
  html: readFileSync(new URL("index.html", dist), "utf8"),
  cli: readFileSync(new URL("rig-hub.cjs", dist), "utf8"),
}));

const drain = 5000;
function close(server: Server | ServerType) {
  return Effect.callback<void>((resume) => {
    // Requests in flight get a few seconds to end before their connections are cut.
    const cut = setTimeout(() => "closeAllConnections" in server && server.closeAllConnections(), drain);
    server.close(() => {
      clearTimeout(cut);
      resume(Effect.void);
    });
  });
}

export const listen = (server: Server | ServerType, options: { hostname: string; port: number }) =>
  Effect.acquireRelease(
    Effect.callback<Server | ServerType, StartupError>((resume) => {
      server.once("error", (cause) =>
        resume(Effect.fail(new StartupError({ message: `Listen on port ${options.port}: ${text(cause)}` }))),
      );
      server.listen(options.port, options.hostname, () => resume(Effect.succeed(server)));
    }),
    close,
  ).pipe(
    Effect.flatMap((listening) => {
      const address = listening.address();
      return address && typeof address !== "string"
        ? Effect.succeed(address)
        : Effect.fail(new StartupError({ message: "Missing local server address" }));
    }),
  );

// A pass that dies is logged, and the next one still runs.
export const every = <E, R>(interval: Duration.Input, pass: Effect.Effect<void, E, R>) =>
  pass.pipe(
    Effect.catchCause((cause) => Effect.logError(cause)),
    Effect.delay(interval),
    Effect.forever,
    Effect.forkScoped,
  );

// SIGINT and SIGTERM interrupt the program, which releases its scope: the server drains, then the database closes.
export const runMain = Runtime.makeRunMain(({ fiber, teardown }) => {
  let signalled = false;
  const stop = () => {
    signalled = true;
    fiber.interruptUnsafe(fiber.id);
  };
  process.once("SIGINT", stop);
  process.once("SIGTERM", stop);
  fiber.addObserver((exit) => {
    process.off("SIGINT", stop);
    process.off("SIGTERM", stop);
    teardown(exit, (code) => process.exit(signalled ? 0 : code));
  });
});
