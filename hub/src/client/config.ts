import { readFileSync } from "node:fs";
import { homedir } from "node:os";
import { dirname, resolve } from "node:path";
import { Effect, Option, Schema } from "effect";

export const errorText = (error: unknown) => (error instanceof Error ? error.message : String(error));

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
const schema = Schema.Struct({ url: origin, tokenFile: folder });

export type ClientConfig = typeof schema.Type;
const parse = Schema.decodeUnknownSync(schema, { onExcessProperty: "error" });

export function readConfig(file: string): ClientConfig {
  const root = dirname(resolve(file));
  const path = (value: string) =>
    value.startsWith("~/") ? resolve(homedir(), value.slice(2)) : resolve(root, value);
  const config = parse(JSON.parse(readFileSync(file, "utf8")));
  return { ...config, tokenFile: path(config.tokenFile) };
}

export class HubError extends Schema.TaggedError<HubError>()("Hub.RequestFailed", {
  message: Schema.String,
  status: Schema.optionalKey(Schema.Number),
}) {}

/** Makes a GET without `body`, or a POST that sends it as JSON. */
export type Client = (path: string, body?: unknown) => Promise<Response>;

export function client(config: ClientConfig): Client {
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
