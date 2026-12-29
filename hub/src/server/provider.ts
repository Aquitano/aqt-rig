import { readFileSync } from "node:fs";
import { Effect, Layer, Redacted, Schedule, Schema, type Duration } from "effect";
import {
  FetchHttpClient,
  HttpClient,
  HttpClientRequest,
  HttpClientResponse,
  type HttpClientError,
} from "effect/http";

class CredentialUnavailable extends Schema.TaggedError<CredentialUnavailable>()(
  "Provider.CredentialUnavailable",
  { message: Schema.String },
) {}
class ProviderUnreachable extends Schema.TaggedError<ProviderUnreachable>()("Provider.Unreachable", {
  path: Schema.String,
  reason: Schema.Literals(["transport", "timeout"]),
  message: Schema.String,
}) {}
class ProviderRejected extends Schema.TaggedError<ProviderRejected>()("Provider.Rejected", {
  path: Schema.String,
  status: Schema.Int,
  message: Schema.String,
}) {}
class ProviderMalformed extends Schema.TaggedError<ProviderMalformed>()("Provider.Malformed", {
  path: Schema.String,
  message: Schema.String,
}) {}
export type ProviderError = CredentialUnavailable | ProviderUnreachable | ProviderRejected | ProviderMalformed;

interface Target {
  readonly base: string;
  readonly tokenFile?: string | undefined;
  readonly access?: { readonly clientIdFile: string; readonly clientSecretFile: string } | undefined;
  readonly timeout: Duration.Input;
  readonly accept?: string;
  // One more attempt for a read that fails in transit or with 408, 429 or 5xx. A write is never repeated.
  readonly retryReads?: boolean;
}

// The file is read on every request, so a rotated token works without a restart.
const credential = Effect.fnUntraced(function* (file: string) {
  const token = yield* Effect.try({
    try: () => readFileSync(file, "utf8").trim(),
    catch: () => new CredentialUnavailable({ message: "Could not read the integration token file" }),
  });
  if (!token) {
    return yield* new CredentialUnavailable({ message: "Empty integration token file" });
  }
  return Redacted.make(token);
});

// The transport error holds the request and its Authorization header, so only its kind leaves this module.
const classify = (path: string, { reason }: HttpClientError.HttpClientError): ProviderError => {
  switch (reason._tag) {
    case "StatusCodeError":
      return new ProviderRejected({
        path,
        status: reason.response.status,
        message: `HTTP ${reason.response.status} for ${path}`,
      });
    case "DecodeError":
    case "EmptyBodyError":
      return new ProviderMalformed({ path, message: `Unreadable response for ${path}` });
    case "TransportError":
    case "EncodeError":
    case "InvalidUrlError":
      return new ProviderUnreachable({ path, reason: "transport", message: `No response for ${path}` });
  }
};

// Every provider talks through fetch, so the requests carry their transport and run anywhere.
const transport = Layer.mergeAll(
  FetchHttpClient.layer,
  Layer.succeed(FetchHttpClient.RequestInit, { redirect: "error" }),
  // The reference caches its default, which would pin whichever fetch was installed at the first request.
  Layer.succeed(FetchHttpClient.Fetch, (input: RequestInfo | URL, init?: RequestInit) => globalThis.fetch(input, init)),
  // Span headers would tell every provider about this process.
  Layer.succeed(HttpClient.TracerPropagationEnabled, false),
);

export function provider(target: Target) {
  const base = target.base.replace(/\/+$/, "");

  const exchange = <S extends Schema.Constraint>(
    path: string,
    schema: S,
    request: HttpClientRequest.HttpClientRequest,
    retry: boolean,
  ) =>
    Effect.gen(function* () {
      const token = target.tokenFile === undefined ? undefined : yield* credential(target.tokenFile);
      const http = yield* HttpClient.HttpClient;
      const client = (
        retry ? HttpClient.retryTransient(http, { times: 1, schedule: Schedule.spaced("250 millis") }) : http
      ).pipe(HttpClient.filterStatusOk);
      const accepting = HttpClientRequest.accept(request, target.accept ?? "application/json");
      const authorized = token ? HttpClientRequest.bearerToken(accepting, token) : accepting;
      const response = yield* client.execute(
        target.access === undefined
          ? authorized
          : HttpClientRequest.setHeaders(authorized, {
              "CF-Access-Client-Id": Redacted.value(yield* credential(target.access.clientIdFile)),
              "CF-Access-Client-Secret": Redacted.value(yield* credential(target.access.clientSecretFile)),
            }),
      );
      return yield* HttpClientResponse.schemaBodyJson(schema)(response);
    }).pipe(
      Effect.catchTags({
        HttpClientError: (error) => Effect.fail(classify(path, error)),
        SchemaError: () => Effect.fail(new ProviderMalformed({ path, message: `Unexpected response for ${path}` })),
      }),
      Effect.timeoutOrElse({
        duration: target.timeout,
        orElse: () =>
          Effect.fail(new ProviderUnreachable({ path, reason: "timeout", message: `Timed out on ${path}` })),
      }),
      Effect.provide(transport),
    );

  return {
    get: Effect.fn("Provider.get")(function* <S extends Schema.Constraint>(
      path: string,
      schema: S,
      urlParams?: Record<string, string>,
    ) {
      return yield* exchange(
        path,
        schema,
        HttpClientRequest.get(base + path, { urlParams }),
        target.retryReads === true,
      );
    }),
    post: Effect.fn("Provider.post")(function* <S extends Schema.Constraint>(path: string, body: unknown, schema: S) {
      const request = HttpClientRequest.post(base + path).pipe(HttpClientRequest.bodyJsonUnsafe(body));
      return yield* exchange(path, schema, request, false);
    }),
  };
}
export type Provider = ReturnType<typeof provider>;
