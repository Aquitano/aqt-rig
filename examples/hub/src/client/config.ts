import { readFileSync } from "node:fs";
import { homedir } from "node:os";
import { dirname, resolve } from "node:path";
import { Effect, Option, Schedule, Schema } from "effect";
import { name } from "../contract/index.ts";

export const errorText = (error: unknown) => (error instanceof Error ? error.message : String(error));

const maxOffers = 256;
const folder = Schema.NonEmptyString;
const origin = Schema.String.check(
  Schema.makeFilter((value: string) => {
    const url = URL.canParse(value) ? new URL(value) : null;
    return (
      (url !== null &&
        !url.username &&
        !url.password &&
        !url.search &&
        !url.hash &&
        url.pathname === "/" &&
        (url.protocol === "https:" ||
          (url.protocol === "http:" && ["localhost", "127.0.0.1", "[::1]"].includes(url.hostname)))) ||
      "Use a hub origin without a path. HTTPS is required outside localhost."
    );
  }),
);
const project = Schema.Struct({
  repo: folder,
  fetch: Schema.Boolean.pipe(Schema.withDecodingDefaultKey(Effect.succeed(false))),
  jobs: Schema.Record(
    name,
    Schema.Struct({
      command: Schema.NonEmptyArray(Schema.NonEmptyString),
      timeout: Schema.Int.check(Schema.isBetween({ minimum: 1, maximum: 86_400 })).pipe(
        Schema.withDecodingDefaultKey(Effect.succeed(1200)),
      ),
    }),
  ),
});
const schema = Schema.Struct({
  url: origin,
  tokenFile: folder,
  slots: Schema.Int.check(Schema.isBetween({ minimum: 1, maximum: 64 })).pipe(
    Schema.withDecodingDefaultKey(Effect.succeed(1)),
  ),
  reserveGiB: Schema.Finite.check(Schema.isGreaterThanOrEqualTo(0)).pipe(
    Schema.withDecodingDefaultKey(Effect.succeed(10)),
  ),
  onBattery: Schema.Boolean.pipe(Schema.withDecodingDefaultKey(Effect.succeed(false))),
  volume: Schema.optionalKey(folder),
  configRepo: Schema.optionalKey(folder),
  turnstashId: Schema.optionalKey(Schema.String.check(Schema.isUUID())),
  agents: Schema.Record(name, Schema.Struct({ instructions: folder, skills: folder })).pipe(
    Schema.withDecodingDefaultKey(Effect.succeed({})),
  ),
  projects: Schema.Record(name, project)
    .check(
      Schema.makeFilter(
        (projects) =>
          Object.values(projects).reduce((count, { jobs }) => count + Object.keys(jobs).length, 0) <= maxOffers ||
          `A worker offers at most ${maxOffers} jobs`,
      ),
    )
    .pipe(Schema.withDecodingDefaultKey(Effect.succeed({}))),
});

export type WorkerConfig = typeof schema.Type;
export type Project = typeof project.Type;
export const workerConfig = { parse: Schema.decodeUnknownSync(schema, { onExcessProperty: "error" }) };

export function readConfig(file: string): WorkerConfig {
  const root = dirname(resolve(file));
  const path = (value: string) =>
    value.startsWith("~/") ? resolve(homedir(), value.slice(2)) : resolve(root, value);
  const config = workerConfig.parse(JSON.parse(readFileSync(file, "utf8")));
  return {
    ...config,
    tokenFile: path(config.tokenFile),
    ...(config.volume && { volume: path(config.volume) }),
    ...(config.configRepo && { configRepo: path(config.configRepo) }),
    projects: Object.fromEntries(
      Object.entries(config.projects).map(([id, project]) => [id, { ...project, repo: path(project.repo) }]),
    ),
    agents: Object.fromEntries(
      Object.entries(config.agents).map(([id, agent]) => [
        id,
        { instructions: path(agent.instructions), skills: path(agent.skills) },
      ]),
    ),
  };
}

export class HubError extends Schema.TaggedError<HubError>()("Hub.RequestFailed", {
  message: Schema.String,
  status: Schema.optionalKey(Schema.Number),
}) {}

/** Makes a GET without `body`, or a POST that sends it as JSON. */
export type Client = (path: string, body?: unknown) => Promise<Response>;

export function client(config: Pick<WorkerConfig, "url" | "tokenFile">): Client {
  const token = readFileSync(config.tokenFile, "utf8").split("\n")[0].trim();
  if (!token) {
    throw new Error("The client token file is empty");
  }
  return (path, body) =>
    fetch(new URL(path, config.url), {
      headers: { Authorization: `Bearer ${token}`, "Content-Type": "application/json" },
      redirect: "error",
      signal: AbortSignal.timeout(10_000),
      ...(body !== undefined && { method: "POST", body: JSON.stringify(body) }),
    });
}

const failure = Schema.decodeUnknownOption(Schema.Struct({ error: Schema.String }));
const unreachable = (cause: unknown) => new HubError({ message: errorText(cause) });

/** Sends one request and decodes its reply, null for a 204, with `reply`. */
export const request = Effect.fnUntraced(function* <A>(
  api: Client,
  path: string,
  reply: Schema.Decoder<A>,
  body?: unknown,
) {
  const response = yield* Effect.tryPromise({ try: () => api(path, body), catch: unreachable });
  if (!response.ok) {
    const reason = yield* Effect.tryPromise(() => response.json()).pipe(
      Effect.map((body) => Option.map(failure(body), ({ error }) => error)),
      Effect.orElseSucceed(Option.none),
    );
    return yield* new HubError({
      message: `${path}: ${response.status} ${Option.getOrElse(reason, () => response.statusText)}`,
      status: response.status,
    });
  }
  const value =
    response.status === 204 ? null : yield* Effect.tryPromise({ try: () => response.json(), catch: unreachable });
  return yield* Schema.decodeUnknownEffect(reply)(value);
});

const transient = (error: unknown) =>
  error instanceof HubError && (error.status === undefined || error.status === 429 || error.status >= 500);

/** For requests the hub accepts more than once: a lost reply and a lost request look the same to the sender. */
export const redeliver = (times: number) => ({
  schedule: Schedule.exponential("250 millis"),
  times,
  while: transient,
});
